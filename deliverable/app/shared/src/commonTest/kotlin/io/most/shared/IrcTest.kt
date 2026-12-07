package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotEquals

/** IRC in the app (irc.md): its label, own glyph and colour, its rail place and its paused badge. */
class IrcTest {
    @Test
    fun branding() {
        assertEquals("IRC", networkLabel("irc"))
        assertEquals(Glyphs.Irc, networkGlyph("irc"))
        assertNotEquals(Glyphs.Generic, networkGlyph("irc"))
        assertNotEquals(networkColor("unknown"), networkColor("irc"))
    }

    @Test
    fun railAfterTheKnownNetworks() {
        val rail = railChannels(listOf(
            Account(id = "irc:alice@irc.example.net", network = "irc", remoteName = "alice on ExampleNet"),
            Account(id = "whatsapp:1", network = "whatsapp"),
            Account(id = "reddit:t2_a", network = "reddit"),
        ))
        assertEquals(listOf("whatsapp", "irc", "reddit"), rail.map { it.network })
        assertEquals("IRC", rail[1].label)
    }

    @Test
    fun twoServersAreTwoEntries() {
        val rail = railChannels(listOf(
            Account(id = "irc:alice@irc.libera.chat", network = "irc", remoteName = "alice on Libera.Chat"),
            Account(id = "irc:alice@irc.oftc.net", network = "irc", remoteName = "alice on OFTC"),
        ))
        assertEquals(listOf("acct:irc:alice@irc.libera.chat", "acct:irc:alice@irc.oftc.net"), rail.map { it.key })
        assertEquals(listOf("irc", "irc"), rail.map { it.network })
    }

    @Test
    fun pausedIsNotAnError() {
        val h = healthOf("PAUSED")
        assertEquals(HealthLevel.Unknown, h.level)
        assertEquals("Paused while mux is closed", h.label)
        assertFalse(h.relogin)
    }

    @Test
    fun identityRowsAfterX() {
        val rows = identityRows(listOf(
            IdentityInfo(id = 1, network = "irc", nativeId = "irc.example.net/alice"),
            IdentityInfo(id = 2, network = "x", nativeId = "2"),
        ))
        assertEquals(listOf("x", "irc"), rows.map { it.network })
    }
}
