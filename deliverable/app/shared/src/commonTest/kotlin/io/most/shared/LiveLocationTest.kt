package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The live card's states and their lines (location-sharing.md "In the chat"). Fictional points only. */
class LiveLocationTest {
    private val start = 1_790_000_000_000L
    private val min = 60_000L
    private fun live(updated: Long, until: Long = 0, stopped: Boolean = false, follows: Boolean = true) =
        LiveLocation(48.144, 17.1078, updated, until, stopped, follows)

    @Test
    fun movingShowsTheUpdateAndTheEnd() {
        val now = start + 5 * min
        val card = liveCardOf(live(start + 3 * min, until = start + 60 * min), start, "telegram", now)
        assertEquals(LiveCard.Moving(start + 3 * min, start + 60 * min), card)
        assertEquals("Live · updated 2 min ago · until " + timeOfDay(start + 60 * min, now), liveCardLine(card, now))
    }

    @Test
    fun movingWithoutAnEndLeavesUntilOut() {
        val now = start + 10_000
        val card = liveCardOf(live(start), start, "telegram", now)
        assertEquals("Live · updated just now", liveCardLine(card, now))
    }

    @Test
    fun endsAtItsEndTime() {
        val until = start + 15 * min
        val l = live(start + 14 * min, until = until)
        assertTrue(liveCardOf(l, start, "telegram", until - 1) is LiveCard.Moving)
        val ended = liveCardOf(l, start, "telegram", until)
        assertEquals(LiveCard.Ended(start + 14 * min), ended)
        assertEquals("Live location ended · last seen " + timeOfDay(start + 14 * min, until), liveCardLine(ended, until))
    }

    @Test
    fun endsWhenStopped() {
        val l = live(start + 4 * min, until = start + 60 * min, stopped = true)
        assertEquals(LiveCard.Ended(start + 4 * min), liveCardOf(l, start, "telegram", start + 5 * min))
    }

    @Test
    fun endsAfterTheLongestPeriodWithoutAnEndTime() {
        val l = live(start)
        assertTrue(liveCardOf(l, start, "telegram", start + LiveLongestMs - 1) is LiveCard.Moving)
        assertEquals(LiveCard.Ended(start), liveCardOf(l, start, "telegram", start + LiveLongestMs))
    }

    @Test
    fun anUpdateOlderThanTheStartCountsFromTheStart() {
        assertEquals(LiveCard.Moving(start, 0), liveCardOf(live(0), start, "telegram", start + min))
    }

    @Test
    fun startOnlyNetworksSayWhereToFollowIt() {
        val l = live(start, follows = false)
        val card = liveCardOf(l, start, "whatsapp", start + 30 * min)
        assertEquals(LiveCard.InApp("WhatsApp"), card)
        assertEquals("Live · follow it in WhatsApp", liveCardLine(card, start + 30 * min))
        val later = liveCardOf(l, start, "whatsapp", start + LiveLongestMs)
        assertEquals(LiveCard.Shared(start), later)
        assertTrue(liveCardLine(later, start + LiveLongestMs).startsWith("Live location · shared "))
    }

    @Test
    fun theSpecsFollowTelegramAndMatrix() {
        assertEquals(setOf("telegram", "matrix"), NetworkSpecs.filter { it.liveLocation.supported }.map { it.id }.toSet())
    }

    @Test
    fun anItemCarriesItsLivePoint() {
        val it = MostJson.decodeFromString(Item.serializer(),
            """{"id":1,"ts":5,"payload":{"msgtype":"m.location","geo_uri":"geo:48.144,17.1078"},"live":{"lat":48.145,"lng":17.109,"updated_ts":9,"until_ts":99,"follows":true}}""")
        val l = assertNotNull(it.live)
        assertEquals(48.145, l.lat)
        assertEquals(99, l.untilTs)
        assertTrue(l.follows)
        assertNull(MostJson.decodeFromString(Item.serializer(), """{"id":2}""").live)
    }

    @Test
    fun mediaFeaturesReadLiveLocation() {
        val m = MostJson.decodeFromString(MediaFeatures.serializer(), """{"kinds":{},"location":true,"live_location":true}""")
        assertTrue(m.liveLocation && m.location)
    }

    @Test
    fun theDurationsAreTheDocumentedPresets() {
        assertEquals(listOf(900L, 3600L, 28800L), LiveDurations.map { it.second })
    }
}
