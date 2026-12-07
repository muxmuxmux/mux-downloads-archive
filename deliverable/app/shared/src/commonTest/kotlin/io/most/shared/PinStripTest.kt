package io.most.shared

import androidx.compose.ui.unit.dp
import kotlin.test.Test
import kotlin.test.assertEquals

/** The pin strip (views.md "Pinning"). */
class PinStripTest {
    @Test
    fun theFirstPinLinesUpWithTheHubRows() {
        // A pin is 72 dp wide with its 52 dp avatar centred, so 2 dp of padding puts the avatar 12 dp
        // in, where the hub rows' avatars sit.
        assertEquals(2.dp, PinStripPadding)
    }

    @Test
    fun theNameUnderAPinIsAFirstNameOrTheTitle() {
        assertEquals("Alice", pinName(Thread("p", kind = "person", title = "Alice Example")))
        assertEquals("Climbing crew", pinName(Thread("g", kind = "group", title = "Climbing crew")))
        assertEquals("Unknown", pinName(Thread("p", kind = "person")))
        assertEquals("Unnamed chat", pinName(Thread("s")))
    }

    @Test
    fun steamActivityFollowsPinsAndStories() {
        val friend = SteamPlayingContact(11, "Alice", "", "Fixture Game")
        assertEquals("Playing Fixture Game", friend.label)
        assertEquals("In game", friend.copy(game = "").label)
        assertEquals(listOf("person:11", "story:12", friend.key, "nearby:peer"),
            pinStripPositions(listOf("person:11"), listOf(12), listOf(friend.key, "nearby:peer")).keys.toList())
    }

    @Test
    fun nearbyDestinationsFollowStoriesAndDeduplicateOnlyTheExactPinnedChat() {
        val mesh = NearbyEndpoint("bitchat", "mesh-owner", "peer-a", "Alice", conversationId = 7)
        val different = NearbyEndpoint("bitchat", "mesh-owner", "peer-b", "Alice", conversationId = 8)
        val device = NearbyEndpoint("localsend", "wifi-owner", "device-a", "Alice")
        val pins = listOf(Thread("person:11", conversationId = 2, conversationIds = listOf(2, 7)))
        val endpoints = nearbyEndpointTiles(listOf(mesh, different, different, device), pins)
        assertEquals(listOf(different, device), endpoints)
        assertEquals(listOf("person:11", "story:12", different.key, device.key),
            pinStripPositions(pins.map { it.id }, listOf(12), endpoints.map { it.key }).keys.toList())
        assertEquals(listOf(mesh, different, device), nearbyEndpointTiles(listOf(mesh, different, device), emptyList()))
    }
}
