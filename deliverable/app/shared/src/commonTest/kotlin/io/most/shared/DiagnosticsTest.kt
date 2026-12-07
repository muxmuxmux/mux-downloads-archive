package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class DiagnosticsTest {
    private val json = """
        {"summary":{"since_ts":1000,"methods":[{"method":"hub.threads","calls":40,"slow":2,"max_ms":900,"total_ms":4000},
          {"method":"core.info","calls":3,"slow":0,"max_ms":1,"total_ms":2}],
          "events":[{"type":"item.added","count":12}],"reconnects":{"telegram":3},"issue_counts":{"slow_call":1},
          "drain_screen_off":{"end_ts":5000,"minutes":120,"used_pct":10,"pct_per_hour":5.0,"screen_on":false},
          "wakes_last_hour":4,"wakes_last_day":30,"wakes_since_ts":1000},
         "issues":[{"ts":4000,"kind":"slow_call","source":"hub.threads","duration_ms":900,"count":2},
          {"ts":3000,"kind":"frames","source":"chat","detail":"worst 180 ms","count":12}]}
    """.trimIndent()

    @Test
    fun decodesTheSnapshotAndWritesTheReport() {
        val snap = MostJson.decodeFromString(DiagnosticsSnapshot.serializer(), json)
        assertEquals(2, snap.issues.size)
        assertEquals(5.0, snap.summary.drainScreenOff?.pctPerHour)
        val text = diagnosticsReportText(snap, now = 6000) { "t$it" }
        assertTrue(text.startsWith("mux diagnostics, t6000\n"), text)
        assertTrue("Wake-ups: 4 in the last hour, 30 in the last 24 hours" in text, text)
        assertTrue("Battery, screen off: 5.0 % per hour (10 % over 120 min)" in text, text)
        assertTrue("Battery, screen on: not measured yet" in text, text)
        assertTrue("Slow calls: hub.threads 2× (max 900 ms)" in text, text)
        assertTrue("t4000  Slow call · hub.threads · 900 ms · ×2" in text, text)
        assertTrue("t3000  Slow frames · chat · ×12 · worst 180 ms" in text, text)
    }

    @Test
    fun downloadsShowTheirBytes() {
        val lines = diagnosticSummaryLines(DiagnosticSummary(transfers = mapOf("google_photos" to 1_234_000_000L)))
        assertTrue("Downloads: Google Photos 1.2 GB" in lines, lines.toString())
        assertEquals("999 B", formatBytes(999))
        assertEquals("3.4 MB", formatBytes(3_400_000))
    }

    @Test
    fun anEmptySnapshotSaysNone() {
        val text = diagnosticsReportText(DiagnosticsSnapshot(), now = 1)
        assertTrue("Reconnects: none" in text && "Slow calls: none" in text && "Recent issues (0):\nnone" in text, text)
    }

    @Test
    fun diagnosticsSitsUnderDeveloperAndKeepsTheLogsAlias() {
        assertEquals(SettingsSection.Developer, SettingsSection.Performance.parentSection)
        assertEquals(SettingsTarget.Page(SettingsSection.Performance), settingsRoute("app-health"))
        assertEquals("Developer › Performance & battery", settingsPath(settingsItem("app-health")))
    }
}
