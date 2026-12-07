package io.most.shared

import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class FeedbackReportTest {
    private val inputs = FeedbackInputs(
        description = "Sending to bob@example.com failed with token=abc123secret",
        build = AppBuildInfo("0.1.0", 7, "802c6d9"),
        buildId = "2026-12-02.1",
        platform = "android",
        device = mapOf("model" to "Pixel", "os" to "Android 16"),
        coreLog = listOf(
            """{"level":"warn","network":"whatsapp","body":"Lunch?","message":"Send failed","error":"timeout"}""",
            """{"level":"info","message":"Connected","access_token":"ya29.secret"}""",
        ),
        appLog = listOf("12-02 09:27:24.123  4321  4400 W MuxSync: call +1 613 555 0123 failed"),
        diagnostics = JsonObject(mapOf("wakeups" to JsonPrimitive(12))),
        accounts = listOf(
            Account(id = "acct-1", network = "telegram", remoteName = "Alice", state = "CONNECTED"),
            Account(id = "acct-2", network = "telegram", remoteName = "Alice work", state = "BAD_CREDENTIALS",
                attention = AccountAttention(reason = "logged_out", text = "Logged out")),
            Account(id = "acct-3", network = "gmail", remoteName = "alice@example.com", state = "CONNECTED"),
        ),
        screenshotPng = byteArrayOf(1, 2, 3),
        createdAt = "2026-12-02T14:05:09Z",
    )

    private fun files(choices: FeedbackChoices = FeedbackChoices()) = feedbackFiles(inputs, choices).associateBy { it.name }

    @Test
    fun includesEverythingByDefaultWithPersonalDataMasked() {
        val f = files()
        assertEquals(
            setOf("report.txt", "app.json", "device.json", "health.json", "diagnostics.json", "logs/core.log", "logs/app.log", "screenshot.png"),
            f.keys,
        )
        val all = f.values.mapNotNull { it.text }.joinToString("\n")
        for (leak in listOf("bob@example.com", "abc123secret", "Lunch?", "ya29.secret", "555 0123", "alice@example.com", "acct-1", "Alice")) {
            assertFalse(leak in all, "leaked $leak")
        }
        assertTrue("2026-12-02.1" in f.getValue("app.json").text!!)
        assertTrue("802c6d9" in f.getValue("report.txt").text!!)
        assertTrue("Personal data: masked" in f.getValue("report.txt").text!!)
    }

    @Test
    fun togglesLeaveOutTheirFilesButAppVersionStays() {
        val f = files(FeedbackChoices(screenshot = false, logs = false, diagnostics = false, device = false, health = false))
        assertEquals(setOf("report.txt", "app.json"), f.keys)
    }

    @Test
    fun includingPersonalDataKeepsTextButStillMasksSecrets() {
        val f = files(FeedbackChoices(includePersonal = true))
        val all = f.values.mapNotNull { it.text }.joinToString("\n")
        assertTrue("bob@example.com" in all)
        assertTrue("Lunch?" in all)
        assertFalse("abc123secret" in all)
        assertFalse("ya29.secret" in all)
    }

    @Test
    fun healthSummaryHasCountsAndReasonsOnly() {
        val text = files().getValue("health.json").text!!
        assertTrue("\"logged_out\": 1" in text)
        assertTrue("\"needing_attention\": 1" in text)
        assertFalse("acct-" in text)
    }

    @Test
    fun missingDiagnosticsLeavesNoFile() {
        assertNull(feedbackFiles(inputs.copy(diagnostics = null), FeedbackChoices()).find { it.name == "diagnostics.json" })
    }

    @Test
    fun zipNameAndIsoTime() {
        assertEquals("mux-feedback-20261202-140509.zip", feedbackZipName("2026-12-02T14:05:09Z"))
        assertEquals("1970-01-01T00:00:00Z", isoUtc(0))
        assertEquals("2026-12-02T14:05:09Z", isoUtc(1796220309000))
        assertEquals("2000-02-29T23:59:59Z", isoUtc(951868799000))
    }

    @Test
    fun appLogLinesParse() {
        val e = appLogEntry("12-02 09:27:24.123  4321  4400 W MuxSync: retry 2")
        assertEquals("warn", e.level)
        assertEquals("MuxSync: retry 2", e.message)
        assertEquals("T09:27:24.123", e.time)
        val mac = appLogEntry("2026-12-02T14:05:09.120Z err boom")
        assertEquals("warn", mac.level)
        assertEquals("boom", mac.message)
        assertEquals(listOf(e), filterLogEntries(listOf(e, mac), "muxsync"))
    }

    @Test
    fun shakeListensOnlyInFrontWithTheScreenOnAndUnlocked() {
        assertTrue(shakeShouldListen(enabled = true, resumed = true, interactive = true, locked = false))
        assertFalse(shakeShouldListen(enabled = false, resumed = true, interactive = true, locked = false))
        assertFalse(shakeShouldListen(enabled = true, resumed = false, interactive = true, locked = false), "in the background")
        assertFalse(shakeShouldListen(enabled = true, resumed = true, interactive = false, locked = false), "screen off")
        assertFalse(shakeShouldListen(enabled = true, resumed = true, interactive = true, locked = true), "lock screen")
        assertTrue(shakeMayOpen(listening = true, imeVisible = false, videoPlaying = false, sheetOpen = false))
        assertFalse(shakeMayOpen(listening = false, imeVisible = false, videoPlaying = false, sheetOpen = false))
        assertFalse(shakeMayOpen(listening = true, imeVisible = true, videoPlaying = false, sheetOpen = false))
        assertFalse(shakeMayOpen(listening = true, imeVisible = false, videoPlaying = true, sheetOpen = false))
        assertFalse(shakeMayOpen(listening = true, imeVisible = false, videoPlaying = false, sheetOpen = true))
    }
}
