package io.most.shared

import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** The rail's live dot on the Map entry (views.md "Channel rail"). Fictional people. */
class LiveRailTest {
    private val now = 1_800_000_000_000L
    private fun pos(id: Long, until: Long = 0, updated: Long = now) = LivePosition(personId = id, name = "Alice", untilTs = until, updatedTs = updated)

    @Test
    fun countsOnlySharesStillRunning() {
        val live = listOf(pos(1, until = now + 60_000), pos(2, until = now - 1), pos(3, updated = now - 3600_000))
        assertEquals(2, liveSharingCount(live, now))
        // Without an end time a share lapses eight hours after its last update.
        assertEquals(0, liveSharingCount(listOf(pos(4, updated = now - LiveMaxDurationMs - 1)), now))
    }

    @Test
    fun theDotGoesWhenTheLastShareEnds() {
        val live = listOf(pos(1, until = now + 60_000), pos(2, until = now + 120_000))
        assertEquals(now + 60_000, liveNextEnd(live, now))
        assertEquals(1, liveSharingCount(live, now + 60_000))
        assertEquals(0, liveSharingCount(live, now + 120_000))
        assertEquals(0L, liveNextEnd(live, now + 120_000))
        assertEquals(0L, liveNextEnd(emptyList(), now))
    }

    @Test
    fun mapEntryDotAndLabel() {
        assertTrue(railMapLive(RailViewState(graphOn = true, live = 2)))
        assertFalse(railMapLive(RailViewState(graphOn = true, live = 0)))
        // No Map entry while Graph is off, so no dot either.
        assertFalse(railMapLive(RailViewState(graphOn = false, live = 2)))
        assertEquals("Map · 2 live", railMapLabel(2))
        assertEquals("Map · 1 live", railMapLabel(1))
        assertEquals("Map", railMapLabel(0))
    }

    @Test
    fun refreshesWhenSharesMayStartOrEnd() {
        assertTrue(liveEventMatters("item.added", buildJsonObject { put("live", buildJsonObject { put("lat", 1.0) }) }))
        assertFalse(liveEventMatters("item.added", buildJsonObject { put("text", "hi") }))
        assertTrue(liveEventMatters("item.changed", null))
        assertTrue(liveEventMatters("profiles.changed", null))
        assertFalse(liveEventMatters("graph.changed", null))
    }
}
