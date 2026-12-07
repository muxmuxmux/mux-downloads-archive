package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

// chat-networks.md "Block and report spam" and people.md "On the network".
class NetworkPersonActionsTest {
    @Test
    fun instagramReportSaysItDeletesTheChat() {
        assertTrue("deletes this chat" in reportDisclosure("instagram"))
        assertTrue("future message requests to spam" in reportDisclosure("instagram"))
        assertTrue("share recent messages" in reportDisclosure("gmessages"))
        assertTrue("reports this chat as spam" in reportDisclosure("telegram"))
    }

    @Test
    fun effectsNameTheNetwork() {
        assertTrue("WhatsApp won't tell them" in personActionEffect("whatsapp", "block"))
        assertEquals("They are removed from your Discord friends. The chat stays.", personActionEffect("discord", "remove_connection"))
        assertEquals("They are removed from your Telegram contacts. The chat stays.", personActionEffect("telegram", "remove_connection"))
    }

    @Test
    fun personActionNetworksNeverIncludeNetworksWithoutABlock() {
        for (n in listOf("slack", "googlechat", "linkedin", "reddit", "irc")) assertFalse(n in PersonActionNetworks, n)
        for (n in listOf("signal", "instagram", "messenger", "discord", "x", "line", "xmpp", "matrix", "steam")) assertTrue(n in PersonActionNetworks, n)
        assertTrue("stops showing you their messages" in personActionEffect("matrix", "block"))
    }
}
