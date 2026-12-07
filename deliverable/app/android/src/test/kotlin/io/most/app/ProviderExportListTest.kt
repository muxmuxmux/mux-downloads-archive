package io.most.app

import io.most.shared.AccountExportGuide
import io.most.shared.MostJson
import io.most.shared.PageControl
import io.most.shared.PageSnapshot
import kotlinx.serialization.json.JsonPrimitive
import org.junit.Assert.*
import org.junit.Test

class ProviderExportListTest {
    private val li = AccountExportGuide.LinkedIn
    private val fb = AccountExportGuide.Facebook
    private val download = PageControl(1, "button", "Download archive")
    private val replacement = PageControl(2, "button", "Request new archive")
    private fun linkedin(disabled: Boolean = false) = PageSnapshot(
        controls = listOf(download.copy(disabled = disabled), replacement), url = li.url,
        text = "Download my data\nYour request that was made at November 27, 2026 at 10:37 PM is now available for download. " +
            "By clicking the button below you will begin downloading the following items:\nConnections\nMessages\nInvitations\nDownload archive\nRequest new archive",
    )
    private fun card(date: String, id: Int, section: String = "Available downloads") = ProviderExportCardSnapshot(
        "Alice Example (Facebook)\nAvailable information\nExport to Device · Once · JSON\nRequested on $date\nDownload",
        section, listOf(id),
    )
    private fun metaDocument() = ProviderExportDocument(1,
        PageSnapshot(controls = listOf(PageControl(1, "button", "Download"), PageControl(2, "button", "Download"), PageControl(3, "button", "Create export")),
            text = "Export your information\nAvailable downloads\n" + card("11/27/26", 1).text + "\n" + card("11/28/26", 2).text,
            url = fb.url), listOf(card("11/27/26", 1), card("11/28/26", 2)))

    @Test fun readyAndReplacementAreIndependentEvenAfterDownloadIsDisabled() {
        val ready = scanProviderExports(li, "Alice Example", linkedin())
        assertEquals(ProviderExportState.Ready, ready.state)
        assertEquals("November 27, 2026 at 10:37 PM", ready.entries.single().providerDate)
        assertEquals(download, ready.entries.single().control)
        assertEquals(replacement, ready.requestControl)
        assertTrue(ready.requestAllowed)
        val failed = scanProviderExports(li, "Alice Example", linkedin(disabled = true))
        assertEquals(ProviderExportState.Unavailable, failed.state)
        assertNull(failed.entries.single().control)
        assertEquals(replacement, failed.requestControl)
        assertEquals(ready.entries.single().key, failed.entries.single().key)
        assertEquals(ready.entries.single().key, failed.requestKey)
        assertEquals(replacement, linkedInReplacementRequest(linkedin(disabled = true)))
    }

    @Test fun providerDatesAreNotLocalExpiryAndMalformedDatesDoNotBecomeEmpty() {
        val old = linkedin().copy(text = linkedin().text.replace("November 27, 2026", "January 1, 2020"))
        assertEquals(ProviderExportState.Ready, scanProviderExports(li, "Alice Example", old).state)
        val malformed = linkedin().copy(text = linkedin().text.replace("November 27, 2026 at 10:37 PM", "some unknown time"))
        val result = scanProviderExports(li, "Alice Example", malformed)
        assertEquals(ProviderExportState.Unknown, result.state)
        assertFalse(result.requestAllowed)
        assertNull(linkedInReplacementRequest(malformed))
        for (heading in listOf("Download your data", "Export your data")) {
            assertEquals(ProviderExportState.Ready, scanProviderExports(li, "Alice Example", linkedin().copy(text = linkedin().text.replace("Download my data", heading))).state)
        }
    }

    @Test fun duplicateControlsAndChangedAccountFailClosed() {
        val duplicate = linkedin().copy(controls = linkedin().controls + download.copy(i = 7))
        assertEquals(ProviderExportState.Ambiguous, scanProviderExports(li, "Alice Example", duplicate).state)
        val changed = linkedin().copy(account = "Account: Bob Example")
        assertEquals(ProviderExportState.Unknown, scanProviderExports(li, "Alice Example", changed).state)
        assertFalse(scanProviderExports(li, "Alice Example", changed).requestAllowed)
        assertEquals(ProviderExportState.Unknown,
            scanProviderExports(li, "Alice Example", linkedin().copy(url = "https://www.linkedin.com.invalid/mypreferences/m/download-my-data/")).state)
    }

    @Test fun multipleCardsRetainExactSourceAndScopedImportEvidence() {
        val document = metaDocument()
        val result = scanProviderExports(fb, "Alice Example", document)
        assertEquals(ProviderExportState.Ready, result.state)
        assertEquals(listOf("2026-11-27", "2026-11-28"), result.entries.map { it.providerDate })
        assertEquals(2, result.entries.map { it.key }.distinct().size)
        assertEquals(listOf(1, 2), result.entries.map { it.control!!.i })
        assertTrue(result.entries.all { it.sourcePage == document.page })
        assertEquals(listOf("2026-11-27", "2026-11-28"), result.entries.map {
            metaReadyArchive(fb, "Alice Example", it.scopedPage)!!.requested
        })
        assertTrue(result.requestAllowed)
        assertEquals(3, result.requestControl!!.i)
        assertEquals(ProviderExportState.Ambiguous, scanProviderExports(fb, "Alice Example", document.page).state)
    }

    @Test fun undatedReadyRowsRemainUndatedAndIdenticalRowsAreAmbiguous() {
        val document = metaDocument()
        val one = document.cards.first().copy(text = document.cards.first().text.replace("Requested on 11/27/26\n", ""))
        val single = document.copy(page = document.page.copy(controls = document.page.controls.filter { it.i != 2 }, text = "Export your information\nAvailable downloads\n" + one.text), cards = listOf(one))
        val row = scanProviderExports(fb, "Alice Example", single).entries.single()
        assertNull(row.providerDate)
        assertEquals(ProviderExportState.Ready, row.state)
        val duplicates = document.copy(page = document.page.copy(text = "Export your information\nAvailable downloads\n" + one.text + "\n" + one.text), cards = listOf(one, one.copy(controlIndices = listOf(2))))
        assertEquals(ProviderExportState.Ambiguous, scanProviderExports(fb, "Alice Example", duplicates).state)
    }

    @Test fun requestedAndUnavailableAreCorroboratedWithoutInventingDates() {
        val pending = card("11/27/26", 1, "Requested").copy(
            text = card("11/27/26", 1).text.substringBefore("\nDownload"), statusText = "Your information is being prepared for export.", controlIndices = emptyList())
        val document = metaDocument().copy(page = metaDocument().page.copy(controls = listOf(PageControl(3, "button", "Create export")),
            text = "Export your information\nRequested\nYour information is being prepared for export.\n" + pending.text),
            cards = listOf(pending.copy(controlIndices = emptyList())))
        val result = scanProviderExports(fb, "Alice Example", document)
        assertEquals(ProviderExportState.Processing, result.state)
        assertEquals("2026-11-27", result.entries.single().providerDate)
        val expired = pending.copy(section = "Past activity", statusText = "", text = pending.text + "\nExpired", controlIndices = emptyList())
        assertEquals(ProviderExportState.Unavailable, scanProviderExports(fb, "Alice Example", document.copy(page = document.page.copy(text = "Export your information\nPast activity\n" + expired.text), cards = listOf(expired))).state)
        assertEquals(ProviderExportState.Unknown, scanProviderExports(fb, "Alice Example", document.copy(cards = listOf(pending.copy(statusText = "")))).state)
    }

    @Test fun onlyExplicitKnownEmptyStatesBecomeNoExports() {
        val request = PageControl(2, "button", "Request archive")
        val form = PageSnapshot(controls = listOf(PageControl(1, "radio", "Download larger data archive", checked = true), request),
            text = "Export your data\nRequest archive", url = li.url)
        assertEquals(ProviderExportState.NoExports, scanProviderExports(li, "Alice Example", form).state)
        val empty = PageSnapshot(controls = listOf(PageControl(1, "button", "Create export")),
            text = "Export your information\nNo exports", url = fb.url)
        assertEquals(ProviderExportState.NoExports, scanProviderExports(fb, "Alice Example", empty).state)
        assertEquals(ProviderExportState.Unknown, scanProviderExports(fb, "Alice Example", empty.copy(text = "Export your information")).state)
        assertEquals(ProviderExportState.Unknown, decodeProviderExportListing("broken", fb, "Alice Example").state)
        assertEquals(ProviderExportState.Unknown, scanProviderExports(fb, "Alice Example", metaDocument().copy(version = 2)).state)
    }

    @Test fun unsupportedOrUnscopedRowsCannotEnableActions() {
        val document = metaDocument()
        for (text in listOf(document.cards[0].text.replace("Alice Example", "Bob Example"),
            document.cards[0].text.replace("JSON", "HTML"), document.cards[0].text.replace("11/27/26", "2/30/26"))) {
            val result = scanProviderExports(fb, "Alice Example", document.copy(page = document.page.copy(text = "Export your information\nAvailable downloads\n" + text + "\n" + document.cards[1].text), cards = listOf(document.cards[0].copy(text = text), document.cards[1])))
            assertEquals(ProviderExportState.Unknown, result.state)
            assertFalse(result.requestAllowed)
            assertTrue(result.entries.all { it.control == null })
        }
        assertEquals(ProviderExportState.Unknown, scanProviderExports(fb, "Alice Example", document.copy(cards = document.cards.take(1))).state)
        assertEquals(ProviderExportState.Ambiguous, scanProviderExports(fb, "Alice Example", document.copy(cards = listOf(document.cards[0], document.cards[1].copy(controlIndices = listOf(1))))).state)
    }

    @Test fun trustedGestureDecodesOnlyTheExactReadyCardAndUnknownPayloadsAreRejected() {
        val document = metaDocument()
        val encoded = MostJson.encodeToString(ProviderExportDocument.serializer(), document)
        assertEquals(2, decodeProviderExportGesture("""{"document":$encoded,"selected_control":2}""", fb, "Alice Example")!!.control!!.i)
        assertNull(decodeProviderExportGesture("""{"document":$encoded,"selected_control":3}""", fb, "Alice Example"))
        assertNull(decodeProviderExportGesture("{}", fb, "Alice Example"))
        assertEquals(2, decodeProviderExportListing(JsonPrimitive(encoded).toString(), fb, "Alice Example").entries.size)
        val entry = scanProviderExports(fb, "Alice Example", document).entries[1]
        val select = ProviderExportList.selectScript(fb, "Alice Example", entry)
        assertFalse(select.contains("doc.page.text!=="))
        assertTrue(select.contains("options.length!==1"))
        assertTrue(select.contains("signature(doc,"))
        assertFalse(entry.documentSignature.isEmpty())
        assertTrue(select.contains("semantic(card,"))
        val gesture = ProviderExportList.manualGestureScript(fb, "Alice Example", "synthetic-token")
        assertTrue(gesture.contains("selected_control:index"))
        assertTrue(gesture.contains("==='allow'"))
        assertTrue(gesture.contains("event.preventDefault();event.stopImmediatePropagation();"))
        assertTrue(gesture.contains("headings(document).includes('Download your files')"))
    }

    @Test fun linkedInPendingAndMultipleDatedCardsRemainDistinct() {
        val pending = PageSnapshot(controls = listOf(PageControl(7, "button", "Request pending", disabled = true)),
            text = "Export your data\nRequest pending", url = li.url)
        val waiting = scanProviderExports(li, "Alice Example", pending)
        assertEquals(ProviderExportState.Processing, waiting.state)
        assertNull(waiting.entries.single().providerDate)
        assertNull(waiting.entries.single().control)
        assertFalse(waiting.requestAllowed)
        val first = linkedin().text.substringAfter("Download my data\n").substringBefore("\nRequest new archive")
        val second = first.replace("November 27", "November 28")
        val page = PageSnapshot(controls = listOf(download, download.copy(i = 2)),
            text = "Download my data\n$first\n$second", url = li.url)
        val cards = listOf(ProviderExportCardSnapshot(first, controlIndices = listOf(1)),
            ProviderExportCardSnapshot(second, controlIndices = listOf(2)))
        val result = scanProviderExports(li, "Alice Example", ProviderExportDocument(1, page, cards))
        assertEquals(ProviderExportState.Ready, result.state)
        assertEquals(2, result.entries.map { it.key }.distinct().size)
        assertEquals(listOf(1, 2), result.entries.map { it.control!!.i })
        assertEquals(ProviderExportState.Unknown,
            scanProviderExports(li, "Alice Example", ProviderExportDocument(1, page.copy(text = "Download my data"), cards)).state)
    }


    @Test fun completeDocumentBindingIgnoresIndicesAndFooterButRejectsChangedCardSet() {
        val original = metaDocument()
        val row = scanProviderExports(fb, "Alice Example", original).entries.first()
        val moved = original.copy(page = original.page.copy(text = original.page.text + "\nHarmless footer",
            controls = original.page.controls.map { it.copy(i = it.i + 10) }),
            cards = original.cards.map { it.copy(controlIndices = it.controlIndices.map { index -> index + 10 }) })
        assertEquals(row.documentSignature, scanProviderExports(fb, "Alice Example", moved).entries.first().documentSignature)
        val one = original.copy(page = original.page.copy(controls = original.page.controls.filter { it.i != 2 }), cards = original.cards.take(1))
        assertNotEquals(row.documentSignature, scanProviderExports(fb, "Alice Example", one).entries.first().documentSignature)
        assertEquals("false", ProviderExportList.selectScript(fb, "Alice Example", row.copy(documentSignature = "")))
    }


    @Test fun explicitMetaNoDownloadsAliasRequiresActivityAndUniqueRequestNavigation() {
        val create = PageControl(9, "button", "Create export")
        val empty = PageSnapshot(controls = listOf(create), text = "Export your information\nNo downloads available", url = fb.url)
        val recognized = scanProviderExports(fb, "Alice Example", empty)
        assertEquals(ProviderExportState.NoExports, recognized.state)
        assertEquals(create, recognized.requestControl)
        assertTrue(recognized.requestAllowed)
        for (page in listOf(empty.copy(text = "Unrelated page\nNo downloads available"),
            empty.copy(url = "https://accountscenter.facebook.com.invalid/info_and_permissions/"),
            empty.copy(controls = emptyList()), empty.copy(controls = listOf(create.copy(disabled = true))),
            empty.copy(controls = listOf(create, create.copy(i = 10))),
            empty.copy(text = empty.text + "\nAlice Example (Facebook)"))) {
            val rejected = scanProviderExports(fb, "Alice Example", page)
            assertNotEquals(ProviderExportState.NoExports, rejected.state)
            // Only the unclassified row keeps the provider's own usable Create export as a fallback.
            assertEquals(page.text.endsWith("(Facebook)"), rejected.requestAllowed)
        }
    }

    @Test fun linkedInPendingTextAndStatusSnapshotsDoNotRequireAButtonOrAuthorizeRequests() {
        for (label in listOf("Request pending", "Request in progress")) {
            val text = PageSnapshot(text = "Download my data\n$label", url = li.url)
            for (result in listOf(scanProviderExports(li, "Alice Example", text),
                scanProviderExports(li, "Alice Example", ProviderExportDocument(1, text)))) {
                assertEquals(ProviderExportState.Processing, result.state)
                assertNull(result.entries.single().providerDate)
                assertNull(result.entries.single().control)
                assertFalse(result.requestAllowed)
            }
            val disabled = text.copy(controls = listOf(download.copy(disabled = true), replacement))
            assertEquals(ProviderExportState.Processing, scanProviderExports(li, "Alice Example", disabled).state)
            assertFalse(scanProviderExports(li, "Alice Example", disabled).requestAllowed)
            assertEquals(ProviderExportState.Unknown,
                scanProviderExports(li, "Alice Example", text.copy(controls = listOf(download))).state)
            assertEquals(ProviderExportState.Ambiguous,
                scanProviderExports(li, "Alice Example", text.copy(text = text.text + "\n$label")).state)
        }
        val arbitrary = PageSnapshot(text = "Unrelated help\nRequest pending", url = li.url)
        assertEquals(ProviderExportState.Unknown, scanProviderExports(li, "Alice Example", arbitrary).state)
    }

    // Accounts Center with an empty Current activity tab: no "No exports" copy, only the tabs and Create export.
    private val ig = AccountExportGuide.Instagram
    private val create = PageControl(3, "button", "Create export")
    private fun activity(current: Boolean?, text: String = "") = PageSnapshot(
        controls = listOfNotNull(create,
            current?.let { PageControl(4, "tab", "Current activity", checked = it) },
            current?.let { PageControl(5, "tab", "Past activity", checked = !it) }),
        text = "Export your information\nCreate export\nCurrent activity\nPast activity$text", url = ig.url)

    @Test fun emptyCurrentActivityTabIsAVerifiedEmptyList() {
        for (page in listOf(activity(current = true), activity(current = null))) {
            for (result in listOf(scanProviderExports(ig, "Alice Example", page),
                scanProviderExports(ig, "Alice Example", ProviderExportDocument(1, page)))) {
                assertEquals(ProviderExportState.NoExports, result.state)
                assertTrue(result.requestAllowed)
                assertEquals(create, result.requestControl)
                assertTrue(result.entries.isEmpty())
            }
        }
        // An empty Past activity tab can hide a running export on the other tab.
        for (page in listOf(activity(current = false), activity(current = true, text = "\nAlice Example (Instagram)"),
            activity(current = true).copy(controls = activity(current = true).controls - create),
            activity(current = true).copy(controls = activity(current = true).controls + PageControl(6, "button", "Download")),
            activity(current = true).copy(text = "Export your information\nCreate export"))) {
            val result = scanProviderExports(ig, "Alice Example", ProviderExportDocument(1, page))
            assertNotEquals(ProviderExportState.NoExports, result.state)
            // Not a verified empty list, but a usable Create export with no Download is still offered.
            assertEquals(create in page.controls && page.controls.none { it.label == "Download" }, result.requestAllowed)
        }
    }

    @Test fun linkedInWithoutAnArchiveOffersItsRequestControl() {
        val request = PageControl(2, "button", "Request archive")
        val form = PageSnapshot(controls = listOf(PageControl(1, "radio", "Download larger data archive", checked = true), request),
            text = "Export your data\nRequest archive", url = li.url)
        val result = scanProviderExports(li, "Alice Example", form)
        assertEquals(ProviderExportState.NoExports, result.state)
        assertTrue(result.requestAllowed)
        assertEquals(request, result.requestControl)
    }

    @Test fun expiredOnlyListIsVerifiedWhateverItsFormat() {
        for (format in listOf("Export to Device · Once · JSON", "Export to Device · Once · HTML")) {
            val expired = ProviderExportCardSnapshot(
                "Alice Example (Instagram)\nAvailable information\n$format\nRequested on 10/27/26\nExpired", "Past activity")
            val page = activity(current = false, text = "\n" + expired.text)
            val result = scanProviderExports(ig, "Alice Example", ProviderExportDocument(1, page, listOf(expired)))
            assertEquals(ProviderExportState.Unavailable, result.state)
            assertEquals("2026-10-27", result.entries.single().providerDate)
            assertNull(result.entries.single().control)
            assertTrue(result.requestAllowed)
        }
        val html = ProviderExportCardSnapshot(
            "Alice Example (Instagram)\nAvailable information\nExport to Device · Once · HTML\nRequested on 10/27/26", "Past activity")
        assertEquals(ProviderExportState.Unknown, scanProviderExports(ig, "Alice Example",
            ProviderExportDocument(1, activity(current = false, text = "\n" + html.text), listOf(html))).state)
    }

    @Test fun metaCreateNavigationIsIndependentOfReadyPriorityButNeverAReviewSubmit() {
        val document = metaDocument()
        val ready = scanProviderExports(fb, "Alice Example", document)
        assertEquals(ProviderExportState.Ready, ready.state)
        assertEquals(ready.requestControl, metaNewExportRequest(document.page))
        for (page in listOf(document.page.copy(text = document.page.text + "\nConfirm your export"),
            document.page.copy(text = document.page.text + "\nChoose a profile"),
            document.page.copy(text = document.page.text + "\nConfirm your password"),
            document.page.copy(controls = document.page.controls + PageControl(12, "button", "Start export")),
            document.page.copy(url = li.url),
            document.page.copy(text = "Export your information\nArbitrary copy"))) {
            assertNull(metaNewExportRequest(page))
        }
    }


    @Test fun unclassifiedListWithTheProvidersOwnRequestControlStillOffersIt() {
        // Tabs exposed as plain buttons without a selected state cannot prove the list is empty.
        val tabs = PageSnapshot(controls = listOf(create, PageControl(4, "button", "Current activity"), PageControl(5, "button", "Past activity")),
            text = "Export your information\nCreate export\nCurrent activity\nPast activity", url = ig.url)
        val result = scanProviderExports(ig, "Alice Example", ProviderExportDocument(1, tabs))
        assertEquals(ProviderExportState.Unknown, result.state)
        assertTrue(result.requestAllowed)
        assertEquals(create, result.requestControl)
        assertTrue(result.diagnostic.contains("current=but:-"))
        assertTrue(result.diagnostic.contains("create=1"))
        assertFalse(result.diagnostic.contains("Alice"))
        // A root heading the observer could not anchor is still the provider's request page.
        assertTrue(scanProviderExports(ig, "Alice Example", ProviderExportDocument(1, tabs, issue = "unrecognized_page")).requestAllowed)
        for (rejected in listOf(
            ProviderExportDocument(1, tabs.copy(controls = tabs.controls + PageControl(6, "button", "Download"))),
            ProviderExportDocument(1, tabs, issue = "changed_account"),
            ProviderExportDocument(1, tabs, issue = "confirmation"),
            ProviderExportDocument(1, tabs.copy(text = tabs.text + "\nChoose a profile")),
            ProviderExportDocument(1, tabs.copy(controls = tabs.controls + create.copy(i = 7))),
            ProviderExportDocument(1, tabs.copy(controls = listOf(create.copy(disabled = true)))),
            ProviderExportDocument(1, tabs.copy(url = "https://accountscenter.instagram.com.invalid/info_and_permissions/")))) {
            assertFalse(scanProviderExports(ig, "Alice Example", rejected).requestAllowed)
        }
        assertFalse(scanProviderExports(ig, "", ProviderExportDocument(1, tabs)).requestAllowed)
        val linkedIn = PageSnapshot(controls = listOf(replacement), text = "Download my data\nYour archive has expired.\nRequest new archive", url = li.url)
        val unclassified = scanProviderExports(li, "Alice Example", ProviderExportDocument(1, linkedIn))
        assertTrue(unclassified.requestAllowed)
        assertEquals(replacement, unclassified.requestControl)
        assertFalse(scanProviderExports(li, "Alice Example", ProviderExportDocument(1,
            linkedIn.copy(controls = listOf(replacement, download)))).requestAllowed)
    }
}
