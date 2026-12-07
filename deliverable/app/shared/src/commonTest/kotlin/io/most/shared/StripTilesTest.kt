package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

/** The pin strip's tiers (views.md "Pinning"). */
class StripTilesTest {
    private fun story(id: Long, network: String, ts: Long, viewed: Boolean = false) = GraphStoryPerson(GraphPerson(id, "P$id"), listOf(network),
        unseenTs = if (viewed) 0 else ts, preview = GraphStoryPreview(key = "$network:$id", ts = ts, network = network))

    private fun status(id: Long, network: String, ts: Long, kind: String = "") = GraphStoryPerson(GraphPerson(id, "P$id"), listOf(network),
        preview = GraphStoryPreview(key = if (kind.isBlank()) "$network:$id" else "", kind = kind, ts = ts, network = network, status = true))

    @Test
    fun storiesRoundRobinAcrossNetworksNewestFirstWithinEach() {
        val wa1 = story(1, "whatsapp", 100)
        val wa2 = story(2, "whatsapp", 90)
        val wa3 = story(3, "whatsapp", 80)
        val tg1 = story(4, "telegram", 95)
        val tg2 = story(5, "telegram", 10)
        val fb1 = story(6, "messenger", 50)
        assertEquals(listOf(wa1, tg1, fb1, wa2, tg2, wa3), interleaveStories(listOf(wa3, tg2, fb1, wa1, wa2, tg1)))
    }

    @Test
    fun tiersRunPinsStoriesStatusesOnlineThenNearby() {
        val pin = Thread("person:1", kind = "person", personId = 1)
        val pinnedStory = story(1, "whatsapp", 500)
        val ig = story(2, "instagram", 300)
        val wa = story(3, "whatsapp", 200)
        val discord = status(4, "discord", 400, kind = "discord_status")
        val slack = status(5, "slack", 450)
        val playing = SteamPlayingContact(6, "Frank", "", "Fixture Game")
        val onlineStoryPerson = OnlineContact(2, "P2", networks = listOf("messenger"))
        val onlinePinned = OnlineContact(1, "P1", networks = listOf("discord"))
        val onlinePlaying = OnlineContact(6, "Frank", networks = listOf("steam"))
        val gina = OnlineContact(7, "Gina", networks = listOf("messenger"))
        val nearby = NearbyEndpoint("localsend", "wifi", "device", "Laptop")
        val tiles = stripTiles(listOf(pin), listOf(pinnedStory, discord, wa, slack, ig), listOf(playing),
            listOf(onlineStoryPerson, onlinePinned, onlinePlaying, gina), listOf(nearby))
        assertEquals(listOf<StripTile>(
            StripTile.Story(ig), StripTile.Story(wa),
            StripTile.Status(slack), StripTile.Status(discord), StripTile.Playing(playing),
            StripTile.Online(gina),
            StripTile.Nearby(nearby),
        ), tiles)
        assertEquals(listOf("person:1", "story:2", "story:3", "status:5", "status:4", playing.key, "online:7", nearby.key),
            pinStripPositions(listOf(pin.id), emptyList(), tiles.map { it.key }).keys.toList())
    }

    @Test
    fun aFriendStatusWithoutTheStatusFlagIsStillAStatus() {
        val line = GraphStoryPerson(GraphPerson(8, "Hana"), listOf("line"), preview = GraphStoryPreview(kind = "line_status", ts = 1))
        assertEquals(listOf<StripTile>(StripTile.Status(line)), stripTiles(emptyList(), listOf(line), emptyList(), emptyList(), emptyList()))
    }

    @Test
    fun viewedStoriesGoBehindEverythingIncludingNearby() {
        val newIg = story(1, "instagram", 300)
        val newWa = story(2, "whatsapp", 200)
        val seenWa = story(3, "whatsapp", 400, viewed = true)
        val seenTg = story(4, "telegram", 350, viewed = true)
        val seenWa2 = story(5, "whatsapp", 100, viewed = true)
        val slack = status(6, "slack", 450)
        val gina = OnlineContact(7, "Gina", networks = listOf("messenger"))
        val seenAndOnline = OnlineContact(3, "P3", networks = listOf("whatsapp"))
        val nearby = NearbyEndpoint("localsend", "wifi", "device", "Laptop")
        val tiles = stripTiles(emptyList(), listOf(seenWa, newIg, seenTg, slack, newWa, seenWa2), emptyList(),
            listOf(gina, seenAndOnline), listOf(nearby))
        assertEquals(listOf<StripTile>(
            StripTile.Story(newIg), StripTile.Story(newWa),
            StripTile.Status(slack),
            StripTile.Online(gina),
            StripTile.Nearby(nearby),
            // Viewed stories last, interleaved across networks like new ones; a person with a
            // viewed story keeps that tile rather than moving to the online tier.
            StripTile.Story(seenWa), StripTile.Story(seenTg), StripTile.Story(seenWa2),
        ), tiles)
    }

    @Test
    fun aPinnedPersonStaysInTheirPinWhetherTheirStoryIsNewOrViewed() {
        val pins = listOf(Thread("person:1", kind = "person", personId = 1), Thread("person:2", kind = "person", personId = 2))
        val pinnedNew = story(1, "whatsapp", 500)
        val pinnedViewed = story(2, "instagram", 400, viewed = true)
        val other = story(3, "telegram", 300, viewed = true)
        val nearby = NearbyEndpoint("localsend", "wifi", "device", "Laptop")
        val tiles = stripTiles(pins, listOf(pinnedViewed, pinnedNew, other), emptyList(), emptyList(), listOf(nearby))
        assertEquals(listOf<StripTile>(StripTile.Nearby(nearby), StripTile.Story(other)), tiles)
        assertEquals(listOf("person:1", "person:2", nearby.key, "story:3"),
            pinStripPositions(pins.map { it.id }, emptyList(), tiles.map { it.key }).keys.toList())
    }
}
