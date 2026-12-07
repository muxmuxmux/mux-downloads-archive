package io.most.shared

import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

// The standard chat status bar (views.md "Chat status bar"): its collapse logic, and the Google
// Photos import mapped to it.
class ChatStatusBarTest {
    private val gb = 1024L * 1024 * 1024
    private val export = GPhotosExport(id = "fake-archive", conversationId = 42, parts = 13, expires = 0)

    @AfterTest
    fun reset() = StatusBarMemory.clear()

    @Test
    fun collapseLogic() {
        // Expanded the first time a kind of bar is seen, collapsed after that, as the user left it once set.
        assertTrue(initialExpanded(null, firstView = true, done = false))
        assertFalse(initialExpanded(null, firstView = false, done = false))
        assertTrue(initialExpanded(true, firstView = false, done = false))
        assertFalse(initialExpanded(true, firstView = false, done = true))

        assertTrue(StatusBarMemory.open("gphotos", done = false))
        assertFalse(StatusBarMemory.open("gphotos", done = false))
        StatusBarMemory.set("gphotos", true)
        assertTrue(StatusBarMemory.open("gphotos", done = false))
        // Each kind of bar keeps its own.
        assertTrue(StatusBarMemory.open("tracking", done = false))

        var saved: Set<String> = emptySet()
        StatusBarMemory.persist = { _, _, dismissed -> saved = dismissed }
        assertFalse(StatusBarMemory.isDismissed("gphotos-done:fake-archive"))
        StatusBarMemory.dismiss("gphotos-done:fake-archive")
        assertTrue(StatusBarMemory.isDismissed("gphotos-done:fake-archive"))
        assertEquals(setOf("gphotos-done:fake-archive"), saved)
        StatusBarMemory.persist = null
    }

    private fun part(index: Int, state: String, mode: String = "", sidecars: Int = 0, total: Int = 0, bytes: Long = 0, fetched: Long = 0,
        error: String = "") =
        GPhotosPart(name = "takeout-x-%03d.zip".replace("%03d", (index + 1).toString().padStart(3, '0')), exportId = "fake-archive",
            index = index, state = state, mode = mode, sidecars = sidecars, sidecarsTotal = total, bytes = bytes, size = 50 * gb,
            fetched = fetched, error = error)

    @Test
    fun importMapsToTheBar() {
        // 3 of 13 read, part 4 in precision half-way, part 5 streaming a fifth, 6 queued, the rest not handed over.
        val parts = (0 until 3).map { part(it, "done", mode = "ranges", sidecars = 5000, total = 5000, fetched = 3L * 1024 * 1024) } +
            part(3, "reading", mode = "ranges", sidecars = 2500, total = 5000, bytes = 30 * gb, fetched = 2L * 1024 * 1024) +
            part(4, "reading", mode = "stream", bytes = 10 * gb) + part(5, "queued")
        val s = GPhotosStatus(exports = listOf(export), parts = parts)
        val bar = gphotosStatusBar(export, s)
        assertEquals("gphotos", bar.key)
        assertEquals("Importing", bar.title)
        // (3 + 0.5 + 0.2) / 13 = 28%.
        assertEquals("3 of 13 · 28%", bar.summary)
        assertEquals(3.7f / 13, bar.progress!!.fraction!!, 0.001f)
        assertEquals(13, bar.rows.size)
        assertEquals(listOf("done", "done", "done", "precision", "streaming", "queued", "not started"), bar.rows.take(7).map { it.state })
        assertEquals(0.5f, bar.rows[3].progress!!.fraction!!, 0.001f)
        assertEquals(0.2f, bar.rows[4].progress!!.fraction!!, 0.001f)
        assertEquals("2 MB fetched", bar.rows[3].detail)
        assertNull(bar.rows[6].progress)
        assertEquals(listOf("Stop", "Google Photos settings"), bar.actions.map { it.label })
    }

    @Test
    fun stoppedSignInAndDone() {
        val stopped = gphotosStatusBar(export, GPhotosStatus(exports = listOf(export),
            parts = (0 until 10).map { part(it, "done") } + (10 until 13).map { part(it, "queued", error = "Stopped") }))
        assertEquals("Resume (fast)", stopped.primary?.label)
        assertEquals("stopped", stopped.rows[10].state)
        assertEquals(StatusTone.Error, stopped.tone)

        val signIn = gphotosStatusBar(export, GPhotosStatus(exports = listOf(export), auto = mapOf("fake-archive" to "sign_in")))
        assertEquals("Sign in again", signIn.primary?.label)

        val e1 = export.copy(parts = 1)
        val done = gphotosStatusBar(e1, GPhotosStatus(exports = listOf(e1), parts = listOf(part(0, "done")),
            stats = GPhotosStats(photos = 8412, people = 96, places = 41)))
        assertTrue(done.done)
        assertEquals("gphotos-done:fake-archive", done.dismissKey)
        assertEquals("Imported · 8412 photos · 96 people · 41 places", done.title)
    }

    @Test
    fun precisionProgressFollowsSidecars() {
        val p = part(0, "reading", mode = "ranges", sidecars = 100, total = 400, bytes = 40 * gb)
        assertEquals(0.25f, partFraction(p), 0.001f)
        assertEquals(0.8f, partFraction(part(0, "reading", mode = "stream", bytes = 40 * gb)), 0.001f)
        assertEquals(1f, partFraction(part(0, "done")))
    }
}
