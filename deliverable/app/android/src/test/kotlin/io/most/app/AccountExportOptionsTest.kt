package io.most.app

import io.most.shared.AccountExportGuide
import io.most.shared.PageControl
import io.most.shared.PageDateInput
import io.most.shared.PageSnapshot
import java.time.LocalDate
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AccountExportOptionsTest {
    @Test
    fun metaEntryOpensOnlyTheUnambiguousPermissionsControl() {
        for (guide in listOf(AccountExportGuide.Facebook, AccountExportGuide.Instagram)) {
            val entry = PageControl(1, "button", "Export your information")
            val page = PageSnapshot(listOf(entry), "Your information and permissions\nExport your information", guide.url)
            val host = java.net.URI(guide.url).host
            assertEquals(entry, metaExportEntry(guide, page)?.control)
            assertEquals(entry.copy(role = "link"),
                metaExportEntry(guide, page.copy(controls = listOf(entry.copy(role = "link"))))?.control)
            assertNull(metaExportEntry(guide, page.copy(dialogOpen = true)))
            assertNull(metaExportEntry(guide, page.copy(url = "https://$host/info_and_permissions/dyi")))
            assertNull(metaExportEntry(guide, page.copy(url = "https://$host.example.com/info_and_permissions/")))
            assertNull(metaExportEntry(guide, page.copy(text = "Export your information")))
            assertNull(metaExportEntry(guide, page.copy(controls = listOf(entry, entry.copy(i = 2, role = "link")))))
            assertNull(metaExportEntry(guide, page.copy(controls = listOf(entry.copy(label = "Create export")))))
            assertNull(metaExportEntry(guide, page.copy(controls = listOf(entry.copy(disabled = true)))))
        }
    }

    @Test
    fun linkedInChoosesOnlyTheArchiveRadio() {
        val guide = AccountExportGuide.LinkedIn
        val choice = PageControl(1, "radio", "Download larger data archive", checked = false)
        val request = PageControl(2, "button", "Request archive")
        val page = PageSnapshot(listOf(choice, request), "Download your data\nRequest archive", guide.url)

        assertEquals(choice, accountExportOption(guide, "", page)?.control)
        assertEquals(choice, accountExportOption(guide, "", page.copy(
            url = "https://www.linkedin.com/mypreferences/d/download-my-data",
        ))?.control)
        assertNull(accountExportOption(guide, "", page.copy(controls = listOf(request))))
        assertNull(accountExportOption(guide, "", page.copy(controls = listOf(choice.copy(checked = true)))))
        assertNull(accountExportOption(guide, "", page.copy(url = "https://www.linkedin.com/login")))
    }

    @Test
    fun metaOptionsRequireTheExpectedProfileAndRecognizedStep() {
        for (guide in listOf(AccountExportGuide.Facebook, AccountExportGuide.Instagram)) {
            val profile = "Alice Example • ${guide.provider}"
            val save = PageControl(5, "button", "Save")
            val options = mapOf(
                "Choose where to export" to PageControl(0, "button", "Export to device"),
                "Format" to PageControl(1, "radio", "JSON", checked = false),
                "Date range" to PageControl(2, "radio", "All time May take longer to export", checked = false),
            )
            for ((heading, option) in options) {
                val page = PageSnapshot(listOf(option, save), "$profile\n$heading", guide.url)
                assertEquals(option, accountExportOption(guide, "Alice Example", page)?.control)
                assertNull(accountExportOption(guide, "Bob Example", page))
                assertNull(accountExportOption(guide, "", page))
                assertNull(accountExportOption(guide, "Alice Example", page.copy(controls = listOf(save))))
                assertNull(accountExportOption(guide, "Alice Example", page.copy(text = "$profile\nConfirm your export")))
            }
        }
    }

    @Test
    fun metaGuidedSetupOnlyAdvancesThroughIdentifiedSteps() {
        val guide = AccountExportGuide.Instagram
        val account = "Alice Example"
        val create = PageControl(0, "button", "Create export")
        val profile = PageControl(1, "button", "Alice Example Instagram")
        val device = PageControl(2, "button", "Export to device")
        val submit = PageControl(3, "button", "Start export")
        val layers = listOf(
            Triple("Export your information\nCurrent activity", create, "meta-create"),
            Triple("Choose a profile\nProfiles", profile, "meta-profile"),
            Triple("Alice Example • Instagram\nChoose where to export", device, "meta-device"),
        )
        for ((context, control, key) in layers) {
            val page = PageSnapshot(listOf(control), context, guide.url, dialogOpen = true)
            val step = metaGuidedExportStep(guide, account, page) as GuidedExportStep.Click
            assertEquals(key, step.key)
            assertFalse(step.submit)
        }
        assertTrue(metaGuidedExportStep(guide, "Bob Example",
            PageSnapshot(listOf(profile), "Choose a profile\nProfiles", guide.url)) is GuidedExportStep.Review)
        assertTrue(metaGuidedExportStep(guide, account,
            PageSnapshot(listOf(submit), "Customize your export", guide.url)) is GuidedExportStep.Review)
    }

    @Test
    fun metaAcceptanceNeedsTheCorrectRequestedProfileAndDeviceFormat() {
        val guide = AccountExportGuide.Facebook
        val requested = PageSnapshot(
            text = "Export your information\nRequested\nYour information is being prepared for export.\n" +
                "Alice Example (Facebook)\nAvailable information\nExport to Device · Once · JSON",
            url = guide.url,
        )
        assertTrue(metaGuidedExportStep(guide, "Alice Example", requested) is GuidedExportStep.AwaitArchive)
        assertTrue(metaGuidedExportStep(guide, "Bob Example", requested) is GuidedExportStep.Review)
        assertTrue(metaGuidedExportStep(guide, "Alice Example",
            requested.copy(text = requested.text.replace("JSON", "HTML"))) is GuidedExportStep.Review)
    }

    @Test
    fun metaReviewStartsOnlyWithSavedSettingsAndApprovedInformation() {
        val guide = AccountExportGuide.Instagram
        val page = metaReview(guide, "All time", "All available information")
        assertTrue(metaGuidedExportStep(guide, "Alice Example", page) is GuidedExportStep.Review)
        val approved = metaGuidedExportStep(guide, "Alice Example", page, allowAllInformation = true) as GuidedExportStep.Click
        assertTrue(approved.submit)
        assertEquals("Start export", approved.option.control.label)
        assertTrue(metaGuidedExportStep(guide, "Bob Example", page, allowAllInformation = true) is GuidedExportStep.Review)
        assertTrue(metaGuidedExportStep(guide, "Alice Example", page.copy(text = page.text.replace("JSON", "HTML")),
            allowAllInformation = true) is GuidedExportStep.Review)
        assertTrue(metaGuidedExportStep(guide, "Alice Example",
            page.copy(controls = page.controls + page.controls.single().copy(i = 1)),
            allowAllInformation = true) is GuidedExportStep.Review)
    }

    @Test
    fun recurringMetaNeedsTypedAndVerifiedCustomDates() {
        val guide = AccountExportGuide.Instagram
        val range = MetaExportDateRange(LocalDate.parse("2026-10-28"), LocalDate.parse("2026-11-27"))
        val custom = PageControl(0, "radio", "Custom", checked = false)
        val all = PageControl(1, "radio", "All time", checked = false)
        val save = PageControl(2, "button", "Save")
        val edit = PageControl(3, "button", "Edit")
        val outerText = "Alice Example • Instagram\nDate range\nLast week\nLast month\nAll time\nCustom\n"
        val page = PageSnapshot(listOf(custom, all, save, edit), outerText + "Jan 1, 2025 - Feb 3, 2025\nEdit\nSave", guide.url)
        assertEquals("meta-custom-date", (metaGuidedExportStep(guide, "Alice Example", page,
            monthlyRange = range) as GuidedExportStep.Click).key)
        val selected = page.copy(controls = listOf(custom.copy(checked = true), all, save, edit))
        assertEquals("meta-edit-custom-date", (metaGuidedExportStep(guide, "Alice Example", selected,
            monthlyRange = range) as GuidedExportStep.Click).key)
        val start = PageDateInput(0, "Start date", "Jan 1, 2025", type = "text")
        val end = PageDateInput(1, "End date", "Feb 3, 2025", type = "text")
        val editor = PageSnapshot(listOf(save), "Alice Example • Instagram\nDate range\nStart date\nEnd date\nSave",
            guide.url, dialogOpen = true, dateInputs = listOf(start, end))
        val fill = metaGuidedExportStep(guide, "Alice Example", editor, monthlyRange = range) as GuidedExportStep.SetDates
        assertEquals(range, fill.range)
        assertEquals(start, fill.start)
        assertEquals(end, fill.end)
        val ambiguous = editor.copy(dateInputs = listOf(start, end, end.copy(i = 2)))
        assertTrue(metaGuidedExportStep(guide, "Alice Example", ambiguous, monthlyRange = range) is GuidedExportStep.Review)
        val unknown = editor.copy(dateInputs = listOf(start.copy(value = "01/01/2025"), end))
        assertTrue(metaGuidedExportStep(guide, "Alice Example", unknown, monthlyRange = range) is GuidedExportStep.Review)
        val filled = editor.copy(dateInputs = listOf(start.copy(value = "Oct 28, 2026"), end.copy(value = "Nov 27, 2026")))
        val saveRange = metaGuidedExportStep(guide, "Alice Example", filled, monthlyRange = range) as GuidedExportStep.Click
        assertEquals("meta-save-date-editor", saveRange.key)
        assertEquals(filled.dateInputs, saveRange.option.requiredDates)
        val saved = selected.copy(text = outerText + "${range.display}\nEdit\nSave")
        val outerSave = metaGuidedExportStep(guide, "Alice Example", saved, monthlyRange = range) as GuidedExportStep.Click
        assertEquals("meta-save-custom-date", outerSave.key)
        assertTrue(outerSave.option.exactPage)
        val wrongReview = metaReview(guide, "All time", "Followers and following")
        assertTrue(metaGuidedExportStep(guide, "Alice Example", wrongReview, monthlyRange = range) is GuidedExportStep.Review)
        val confirmed = metaReview(guide, range.display, "Followers and following")
        val submit = metaGuidedExportStep(guide, "Alice Example", confirmed, monthlyRange = range) as GuidedExportStep.Click
        assertTrue(submit.submit)
        assertEquals(false, submit.metaAllInformation)
        assertTrue(metaGuidedExportStep(guide, "Alice Example", confirmed, allowAllInformation = true,
            monthlyRange = range) is GuidedExportStep.Review)
    }

    private fun metaReview(guide: AccountExportGuide, range: String, categories: String) = PageSnapshot(
        controls = listOf(PageControl(0, "button", "Start export")),
        text = "Confirm your export\nAlice Example\n${guide.provider}\nExport to Device · Once\n" +
            "Customize information\n$categories\nDate range\n$range\nFormat\nJSON\nStart export",
        url = guide.url,
        dialogOpen = true,
    )

    @Test
    fun untrustedPagesAndAmbiguousControlsStayManual() {
        val guide = AccountExportGuide.Instagram
        val control = PageControl(0, "radio", "JSON", checked = false)
        val page = PageSnapshot(listOf(control), "Alice Example • Instagram\nFormat", guide.url)
        val browser = exportPolicy(guide)

        assertTrue(browser.allows("https://www.instagram.com/accounts/login/"))
        for (url in listOf(
            "http://accountscenter.instagram.com/info_and_permissions/",
            "https://accountscenter.instagram.com:444/info_and_permissions/",
            "https://alice@accountscenter.instagram.com/info_and_permissions/",
            "https://accountscenter.instagram.com.example.com/info_and_permissions/",
        )) {
            assertFalse(browser.allows(url))
            assertNull(accountExportOption(guide, "Alice Example", page.copy(url = url)))
        }
        assertNull(accountExportOption(guide, "Alice Example", page.copy(url = AccountExportGuide.Facebook.url)))
        assertNull(accountExportOption(guide, "Alice Example", page.copy(controls = listOf(control, control.copy(i = 1)))))
    }

    @Test
    fun modernFacebookChooserMatchesTheVisibleProviderEvenWithIdenticalAccessibleNames() {
        val guide = AccountExportGuide.Facebook
        val name = "Alice Example"
        val facebook = PageControl(1, "button", name, profileChoice = listOf(name, "Facebook"))
        val ai = PageControl(2, "button", name, profileChoice = listOf(name, "AI, devices and more"))
        val whatsapp = PageControl(3, "button", name, profileChoice = listOf(name, "WhatsApp"))
        val background = PageControl(0, "button", "Create export")
        val chooser = PageSnapshot(
            controls = listOf(background, ai, facebook, whatsapp),
            // A long activity list can fill the generic body snapshot before the modal's text.
            text = "Export your information\nCurrent activity\nCreate export",
            url = guide.url,
            dialogOpen = true,
            facebookProfileChooser = true,
        )
        val step = metaGuidedExportStep(guide, name, chooser) as GuidedExportStep.Click
        assertEquals("meta-profile", step.key)
        assertEquals(facebook, step.option.control)
        assertEquals(step, metaVerifiedProfileSelection(guide, name, chooser))
        assertFalse(step.submit)
        assertNull(metaNewExportRequest(chooser))
        assertNull(providerFallbackRequest(guide, chooser))
        assertEquals("false", ExportBrowser.clickScript(exportPolicy(guide), chooser, facebook, allowSubmit = true))
    }

    @Test
    fun modernFacebookChooserRequiresOneExactVisibleProfile() {
        val guide = AccountExportGuide.Facebook
        val name = "Alice Example"
        val facebook = PageControl(1, "button", name, profileChoice = listOf(name, "Facebook"))
        val ai = PageControl(2, "button", name, profileChoice = listOf(name, "AI, devices and more"))
        val chooser = PageSnapshot(
            controls = listOf(facebook, ai),
            text = "Choose a profile\nSelect a profile to export your information",
            url = guide.url,
            dialogOpen = true,
            facebookProfileChooser = true,
        )
        for (manual in listOf(
            chooser.copy(controls = listOf(ai)),
            chooser.copy(controls = listOf(facebook, facebook.copy(i = 5))),
            chooser.copy(controls = listOf(facebook.copy(disabled = true))),
            chooser.copy(controls = listOf(facebook.copy(profileChoice = null))),
            chooser.copy(dialogOpen = false),
        )) {
            assertNull(metaVerifiedProfileSelection(guide, name, manual))
            assertEquals(GuidedExportStep.Review(FACEBOOK_PROFILE_SELECTION_GUIDANCE), metaGuidedExportStep(guide, name, manual))
        }
        assertNull(metaVerifiedProfileSelection(guide, "Bob Example", chooser))
        assertNull(metaVerifiedProfileSelection(guide, name, chooser.copy(url = AccountExportGuide.Instagram.url)))
    }

    @Test
    fun theOneProfileMatchingTheLinkedAccountIsSelectedWithoutSubmitting() {
        for (guide in listOf(AccountExportGuide.Instagram, AccountExportGuide.Facebook)) {
            val alice = PageControl(1, "button", "Alice Example ${guide.provider}")
            val bob = PageControl(2, "button", "Bob Example ${guide.provider}")
            val chooser = PageSnapshot(listOf(alice, bob), "Choose a profile\nProfiles", guide.url, dialogOpen = true)
            val step = metaVerifiedProfileSelection(guide, "Alice Example", chooser)!!
            assertEquals(alice, step.option.control)
            assertFalse(step.submit)
            // No match, two matches, a blank name, or a later form step: the user chooses.
            assertNull(metaVerifiedProfileSelection(guide, "Carol Example", chooser))
            assertNull(metaVerifiedProfileSelection(guide, "Alice Example", chooser.copy(controls = listOf(alice, alice.copy(i = 3)))))
            assertNull(metaVerifiedProfileSelection(guide, "", chooser))
            assertNull(metaVerifiedProfileSelection(guide, "Alice Example", chooser.copy(text = chooser.text + "\nConfirm your export")))
            assertNull(metaVerifiedProfileSelection(guide, "Alice Example", chooser.copy(text = "Export your information")))
        }
        assertNull(metaVerifiedProfileSelection(AccountExportGuide.LinkedIn, "Alice Example",
            PageSnapshot(listOf(PageControl(1, "button", "Alice Example LinkedIn")), "Choose a profile", AccountExportGuide.LinkedIn.url)))
    }
}
