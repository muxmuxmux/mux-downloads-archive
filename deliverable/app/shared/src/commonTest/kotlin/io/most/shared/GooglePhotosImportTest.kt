package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class GooglePhotosImportTest {
    private val gb = 1024L * 1024 * 1024
    private fun part(index: Int, state: String, bytes: Long = 0, size: Long = 0, sidecars: Int = 0, error: String = "", export: String = "fake-archive") =
        GPhotosPart(name = "takeout-x-00${index + 1}.tgz", exportId = export, index = index, state = state, bytes = bytes, size = size,
            sidecars = sidecars, error = error)

    @Test
    fun thousands() {
        assertEquals("0", groupThousands(0))
        assertEquals("999", groupThousands(999))
        assertEquals("1,240", groupThousands(1240))
        assertEquals("1,234,567", groupThousands(1234567))
    }

    @Test
    fun progressLabelWithEverySizeKnown() {
        val parts = listOf(part(0, "done", bytes = 0, size = 10 * gb, sidecars = 1000), part(1, "reading", bytes = (0.4 * gb).toLong(), size = 40 * gb, sidecars = 240))
        val p = importProgress(parts, total = 2)
        assertEquals("Part 2 of 2 · 10.4 of 50 GB · 1,240 photos", p.label)
        assertEquals(10.4f / 50f, p.fraction!!, 0.001f)
    }

    @Test
    fun progressLabelWithSizesUnknown() {
        // Six parts in the export, two handed over: the bytes read, the bar by parts read.
        val parts = listOf(part(0, "done", bytes = (1.4 * gb).toLong(), sidecars = 1240), part(1, "reading"))
        val p = importProgress(parts, total = 6)
        assertEquals("Part 2 of 6 · 1.4 GB · 1,240 photos", p.label)
        assertEquals(1f / 6f, p.fraction!!, 0.001f)
        // No total and no sizes: a bar without an end.
        val q = importProgress(listOf(part(0, "reading", bytes = 300L * 1024 * 1024)))
        assertEquals("300 MB", q.label)
        assertNull(q.fraction)
        assertEquals("Starting…", importProgress(listOf(part(0, "queued"))).label)
    }

    @Test
    fun panelStepsForEachState() {
        val start = takeoutPanel(TakeoutPanelInput())
        assertEquals(listOf(StepState.Active, StepState.Todo, StepState.Todo, StepState.Todo), start.steps.map { it.state })
        assertEquals(PanelPrimary.None, start.primary)
        assertEquals("Sign in to Google", start.slimTitle)

        val signed = takeoutPanel(TakeoutPanelInput(signedIn = true, account = "alice@example.com", total = 6))
        assertEquals(listOf(StepState.Done, StepState.Active, StepState.Todo, StepState.Todo), signed.steps.map { it.state })
        assertEquals(PanelPrimary.ConfirmAccount, signed.primary)
        assertEquals("alice@example.com\nmux will download all 6 parts with this account", signed.steps[1].detail)
        assertEquals("mux will download this export's parts with this account",
            takeoutPanel(TakeoutPanelInput(signedIn = true)).steps[1].detail.substringAfter("\n"))

        val handing = takeoutPanel(TakeoutPanelInput(signedIn = true, confirmed = true, total = 6, handed = setOf(0, 1),
            parts = listOf(part(0, "reading", sidecars = 10), part(1, "queued"))))
        assertEquals(listOf(StepState.Done, StepState.Done, StepState.Active, StepState.Todo), handing.steps.map { it.state })
        assertEquals("2 of 6 handed over", handing.handedLabel)
        assertEquals(2f / 6f, handing.handedFraction!!, 0.001f)
        assertEquals(PanelPrimary.None, handing.primary)
        assertFalse(handing.cancelInOverflow)

        val password = takeoutPanel(TakeoutPanelInput(signedIn = true, confirmed = true, total = 6, handed = setOf(0, 1), passwordPart = 2))
        assertEquals(StepState.Attention, password.steps[2].state)
        assertEquals("Google wants your password again (part 3 of 6)", password.steps[2].title)
        assertEquals("Google wants your password again (part 3 of 6)", password.slimTitle)

        val unknown = takeoutPanel(TakeoutPanelInput(signedIn = true, confirmed = true, handed = setOf(0, 1)))
        assertEquals("2 parts so far", unknown.handedLabel)
        assertNull(unknown.handedFraction)
        assertFalse(unknown.safeToClose)

        val typing = takeoutPanel(TakeoutPanelInput(typing = true))
        assertTrue(typing.collapsed)
        assertEquals(TakeoutRefusedText, takeoutPanel(TakeoutPanelInput(refused = true)).notice)
    }

    @Test
    fun safeToCloseOnceEveryPartIsHandedOver() {
        // Parts the core read already count as handed over.
        val parts = listOf(part(0, "done"), part(1, "reading"), part(2, "queued"))
        val safe = takeoutPanel(TakeoutPanelInput(signedIn = true, confirmed = true, total = 3, handed = setOf(1, 2), parts = parts))
        assertTrue(safe.safeToClose)
        assertEquals(listOf(StepState.Done, StepState.Done, StepState.Done, StepState.Active), safe.steps.map { it.state })
        assertEquals(PanelPrimary.ContinueInBackground, safe.primary)
        assertTrue(safe.cancelInOverflow)
        assertEquals("Downloads continue in the background", safe.steps[3].detail)
        // Not before the account is confirmed, and not with a part left.
        assertFalse(takeoutPanel(TakeoutPanelInput(signedIn = true, total = 3, handed = setOf(0, 1, 2))).safeToClose)
        assertFalse(takeoutPanel(TakeoutPanelInput(signedIn = true, confirmed = true, total = 3, handed = setOf(0, 1))).safeToClose)
        // A part stopped earlier is not handed over.
        assertFalse(takeoutPanel(TakeoutPanelInput(signedIn = true, confirmed = true, total = 2, handed = setOf(0),
            parts = listOf(part(1, "queued", error = "Stopped")))).safeToClose)
    }

    @Test
    fun cancelWording() {
        assertNull(takeoutCancelPrompt(takeoutPanel(TakeoutPanelInput(signedIn = true))))
        val prompt = takeoutCancelPrompt(takeoutPanel(TakeoutPanelInput(signedIn = true, confirmed = true, total = 3, handed = setOf(0))))!!
        assertEquals("Stop importing?", prompt.title)
        assertEquals("Parts already handed over keep downloading.", prompt.message)
        assertEquals(listOf("Stop all", "Keep downloading", "Back"), prompt.choices)
    }

    private val export = GPhotosExport(id = "fake-archive", conversationId = 42, parts = 2)
    private val stats = GPhotosStats(photos = 8412, people = 96, places = 41)

    @Test
    fun noticeWhileRunning() {
        val s = GPhotosStatus(stats = stats, exports = listOf(export),
            parts = listOf(part(0, "done", size = 10 * gb, sidecars = 1000), part(1, "reading", bytes = 2 * gb, size = 10 * gb, sidecars = 240)))
        val n = importNotice(s)!!
        assertEquals(ImportNoticeKind.Running, n.kind)
        assertEquals("Importing Google Photos", n.title)
        assertEquals("Part 2 of 2 · 12 of 20 GB · 1,240 photos", n.text)
        assertTrue(n.ongoing && n.stop && n.showProgress)
        assertEquals(0.6f, n.fraction!!, 0.001f)
        assertEquals(42L, n.conversationId)

        val wifi = importNotice(s.copy(metered = true))!!
        assertEquals(ImportNoticeKind.WaitingWifi, wifi.kind)
        assertEquals("Waiting for Wi-Fi · Part 2 of 2 · 12 of 20 GB · 1,240 photos", wifi.text)

        val pw = importNotice(s, passwordPart = 1, passwordTotal = 2)!!
        assertEquals(ImportNoticeKind.Password, pw.kind)
        assertEquals("Google wants your password again (part 2 of 2)", pw.text)
        assertTrue(pw.opensBrowser)

        // A folder part with no export: indeterminate without a size, tap opens settings.
        val folder = importNotice(GPhotosStatus(parts = listOf(part(-1, "reading", bytes = 5L * 1024 * 1024, export = ""))))!!
        assertEquals("5 MB", folder.text)
        assertEquals(0L, folder.conversationId)
    }

    @Test
    fun noticeEndStates() {
        // A download paused for a new sign-in ends its notification quietly; the Accounts page shows
        // the trouble instead (login-and-health.md).
        assertNull(importNotice(GPhotosStatus(exports = listOf(export), parts = listOf(part(0, "done"), part(1, "sign_in")))))
        assertNull(importNotice(GPhotosStatus(exports = listOf(export), parts = listOf(part(0, "done"), part(1, "sign_in"))),
            lastExport = "fake-archive"))
        // An expired export's sign-in asks nothing.
        assertNull(importNotice(GPhotosStatus(exports = listOf(export.copy(expired = true)), parts = listOf(part(1, "sign_in")))))

        val done = GPhotosStatus(stats = stats, exports = listOf(export), parts = listOf(part(0, "done"), part(1, "done")))
        assertNull(importNotice(done), "no end state without a run")
        val fin = importNotice(done, lastExport = "fake-archive")!!
        assertEquals(ImportNoticeKind.Done, fin.kind)
        assertEquals("Imported · 8,412 photos · 96 people · 41 places", fin.title)
        assertFalse(fin.ongoing)

        val failed = importNotice(done.copy(parts = listOf(part(0, "done"), part(1, "failed", error = "This file isn't a Takeout zip or tgz"))),
            lastExport = "fake-archive")!!
        assertEquals(ImportNoticeKind.Failed, failed.kind)
        assertEquals("Part 2 couldn't be read: This file isn't a Takeout zip or tgz", failed.text)

        assertNull(importNotice(done.copy(parts = listOf(part(0, "done"), part(1, "queued", error = "Stopped"))), lastExport = "fake-archive"))
    }

    @Test
    fun partsAtOnce() {
        // Three parts read side by side: the combined bytes and photos, and how many are done.
        val parts = listOf(part(0, "done", bytes = 50 * gb, size = 50 * gb, sidecars = 1000), part(1, "reading", bytes = 10 * gb, size = 50 * gb, sidecars = 100),
            part(2, "reading", bytes = 5 * gb, size = 50 * gb, sidecars = 50), part(3, "reading", bytes = 1 * gb, size = 50 * gb, sidecars = 10),
            part(4, "queued", size = 50 * gb))
        val p = importProgress(parts, total = 5)
        assertEquals("3 parts at once · 1 of 5 done · 66 of 250 GB · 1,160 photos", p.label)
        assertEquals(66f / 250f, p.fraction!!, 0.001f)
        assertEquals(2, nextParallel(1))
        assertEquals(1, nextParallel(3))
    }

    @Test
    fun precisionShowsFetched() {
        // Only the sidecars fetched: 40 MB of a 50 GB part, beside the position in it.
        val p = part(0, "reading", bytes = 20 * gb, size = 50 * gb, sidecars = 1240).copy(mode = "ranges", fetched = 40L * 1024 * 1024,
            sidecarsTotal = 4960)
        val pr = importProgress(listOf(p, part(1, "queued", size = 50 * gb)), total = 2)
        // The bar follows the sidecars (1,240 of 4,960 in one of two parts), not the bytes skipped.
        assertEquals("Part 1 of 2 · 1,240 photos · 40 MB fetched of 100 GB", pr.label)
        assertEquals(0.125f, pr.fraction!!, 0.001f)
        assertEquals("Part 1 · reading 40% · 1,240 photos · 40 MB fetched", partDetailLine(p))
    }
}
