package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

/** A person's avatar shows every network they can be reached on (views.md "Avatar badges"). */
class ReachableNetworksTest {
    @Test
    fun aHubRowAddsReachableNetworksAfterItsConversations() {
        val row = Thread(id = "person:4", recentNetworks = listOf("whatsapp"), networks = listOf("whatsapp"), reachableNetworks = listOf("messenger", "signal"))
        assertEquals(listOf("whatsapp", "messenger", "signal"), badgeNetworks(row))
    }

    @Test
    fun theChatHeaderShowsEveryEligibleRoute() {
        val p = PersonDetail(
            id = 4, displayName = "Erin Example",
            channels = listOf(PersonChannel(id = 1, network = "whatsapp", kind = "dm")),
            newChats = listOf(
                NewChatOption(network = "messenger", available = true),
                NewChatOption(network = "telegram", available = false, reason = "Not logged in"),
                NewChatOption(network = "whatsapp", available = true),
            ),
        )
        assertEquals(listOf("whatsapp", "messenger"), personHeaderNetworks(p))
    }
}
