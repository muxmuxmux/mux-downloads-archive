package io.most.shared

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.decodeFromJsonElement
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Discord in the app (chat-networks.md "Discord"): its branding and the rail's guild channels. */
class DiscordTest {
    @Test
    fun branding() {
        assertEquals("Discord", networkLabel("discord"))
        assertEquals(BrandMarks.Discord, networkGlyph("discord"))
    }

    @Test
    fun threadSpacesDecode() {
        val t = MostJson.decodeFromJsonElement<Thread>(Json.parseToJsonElement(
            """{"id":"c:1","spaces":[{"account_id":"discord:1","id":"*42","name":"Rust"}]}"""))
        assertEquals(listOf(ThreadSpace("discord:1", "*42", "Rust")), t.spaces)
    }

    @Test
    fun guildChannels() {
        val rust = ThreadSpace("discord:1", "*42", "Rust")
        val go = ThreadSpace("discord:1", "*7", "Gophers")
        val t1 = Thread(id = "c:1", networks = listOf("discord"), accountIds = listOf("discord:1"), spaces = listOf(rust), lastActivityTs = 3)
        val t2 = Thread(id = "c:2", networks = listOf("discord"), accountIds = listOf("discord:1"), spaces = listOf(go), lastActivityTs = 2)
        val dm = Thread(id = "p:3", networks = listOf("discord"), accountIds = listOf("discord:1"), lastActivityTs = 4)
        val discord = RailChannel("net:discord", "Discord", "discord")
        val whatsapp = RailChannel("net:whatsapp", "WhatsApp", "whatsapp")
        val chans = withSpaceChannels(listOf(whatsapp, discord), listOf(t1, t2, dm), discord)
        // Guilds follow the account's entry, most recently active first (views.md "Channel rail").
        assertEquals(listOf("net:whatsapp", "net:discord", "space:discord:1/*42", "space:discord:1/*7"), chans.map { it.key })
        val c = chans[2]
        assertEquals("Rust", c.label)
        assertTrue(c.matches(t1))
        assertTrue(!c.matches(t2) && !c.matches(dm))
        val f = c.apply(HubFilter(networks = listOf("discord")))
        assertEquals(listOf("space:discord:1/*42"), f.spaces)
        assertTrue(f.networks.isEmpty())
        // A selected guild keeps the list open; another channel closes it.
        assertEquals(4, withSpaceChannels(listOf(whatsapp, discord), listOf(t1, t2), c).size)
        assertEquals(2, withSpaceChannels(listOf(whatsapp, discord), listOf(t1, t2), whatsapp).size)
        // A remembered guild resolves from its key alone.
        assertEquals("discord:1", spaceRailChannel("space:discord:1/*42")?.accountId)
        assertNull(spaceRailChannel("repo:github:matus/a/b"))
    }
}
