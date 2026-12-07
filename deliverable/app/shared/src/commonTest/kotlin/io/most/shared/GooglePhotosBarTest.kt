package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

class GooglePhotosBarTest {
    private val export = GPhotosExport(id = "fake-archive", conversationId = 42, parts = 0, expires = 0)
    private val stats = GPhotosStats(photos = 8412, people = 96, places = 41)
    private fun part(index: Int, state: String, error: String = "", bytes: Long = 0, size: Long = 0, sidecars: Int = 0) =
        GPhotosPart(name = "takeout-x-00${index + 1}.tgz", exportId = "fake-archive", index = index, state = state, error = error,
            bytes = bytes, size = size, sidecars = sidecars)

    @Test
    fun ready() {
        val bar = exportBar(export, emptyList(), stats)
        assertEquals(ExportBarKind.Ready, bar.kind)
        assertTrue(bar.title.startsWith("Google Photos export · expires "), bar.title)
        assertEquals("Export ready", bar.chip)
        assertEquals(ExportBarKind.Ready, exportBar(export, emptyList(), stats, auto = "browser").kind)
        assertTrue(exportBar(export.copy(parts = 6), emptyList(), stats).title.startsWith("Google Photos export · 6 parts · expires "))
    }

    @Test
    fun downloading() {
        val bar = exportBar(export, listOf(part(0, "done"), part(1, "reading", bytes = 50, size = 200, sidecars = 1240),
            part(2, "waiting", error = "Waiting for Wi-Fi")), stats)
        assertEquals(ExportBarKind.Downloading, bar.kind)
        assertEquals("Importing", bar.chip)
        assertEquals(listOf("Part 2 · reading 25% · 1240 photos", "Part 3 · Waiting for Wi-Fi"), bar.lines)
        assertTrue(bar.title.contains("1 read"))
    }

    @Test
    fun imported() {
        val bar = exportBar(export, listOf(part(0, "done"), part(1, "done")), stats)
        assertEquals(ExportBarKind.Imported, bar.kind)
        assertEquals("Imported · 8412 photos · 96 people · 41 places", bar.title)
        val stale = exportBar(export.copy(parts = 2, done = 2), listOf(part(0, "sign_in")), stats, auto = "sign_in")
        assertEquals(ExportBarKind.Imported, stale.kind)
        // An email that lists 3 parts is not imported with 2 read.
        assertEquals(ExportBarKind.Ready, exportBar(export.copy(parts = 3), listOf(part(0, "done"), part(1, "done")), stats).kind)
    }

    @Test
    fun failedAndExpired() {
        val failed = exportBar(export, listOf(part(0, "done"), part(1, "failed", error = "The connection failed")), stats)
        assertEquals(ExportBarKind.Failed, failed.kind)
        assertEquals("Needs attention", failed.chip)
        assertEquals(listOf("Part 2 · failed: The connection failed"), failed.lines)
        val signIn = exportBar(export, listOf(part(0, "sign_in", error = "Stopped when the app closed")), stats)
        assertEquals(ExportBarKind.Failed, signIn.kind)
        val expired = exportBar(export.copy(expired = true), emptyList(), stats)
        assertEquals(ExportBarKind.Expired, expired.kind)
        assertEquals("Links expired — request a new export", expired.title)
        // Parts of another export do not count.
        val other = exportBar(export, listOf(part(0, "failed").copy(exportId = "other")), stats)
        assertEquals(ExportBarKind.Ready, other.kind)
    }

    @Test
    fun conversationLookup() {
        val status = GPhotosStatus(exports = listOf(export))
        assertEquals(export, exportOf(status, listOf(1, 42)))
        assertNull(exportOf(status, listOf(7)))
        assertNull(exportOf(GPhotosStatus(exports = listOf(export.copy(conversationId = 0))), listOf(0)))
    }

    @Test
    fun anInterruptedExportCanResumeWithoutASignInWarning() {
        val done = part(0, "done")
        val paused = part(1, "sign_in").copy(resumeInBrowser = true)
        val e = export.copy(parts = 2, done = 1)
        val status = GPhotosStatus(exports = listOf(e), parts = listOf(done, paused))
        assertNull(signInExport(status))
        assertEquals(ExportBarKind.Paused, exportBar(e, status.parts, stats).kind)
        assertEquals("Resume (fast)", gphotosStatusBar(e, status).primary?.label)
        assertEquals("ready to resume", gphotosPartRow(1, paused).state)
    }

    @Test
    fun stoppedExportResumes() {
        // Parts 1-10 read, 11 stopped mid-way, 12 and 13 stopped while queued: Resume (fast).
        val parts = (0 until 13).map { i -> part(i, if (i < 10) "done" else "queued", error = if (i < 10) "" else "Stopped") }
        val e = export.copy(parts = 13)
        assertEquals(ExportBarKind.Failed, exportBar(e, parts, stats).kind)
        kotlin.test.assertTrue(stoppedOnly(e, parts))
        kotlin.test.assertFalse(stoppedOnly(e, parts.map { if (it.index == 12) it.copy(state = "failed", error = "The connection failed") else it }))
    }
}
