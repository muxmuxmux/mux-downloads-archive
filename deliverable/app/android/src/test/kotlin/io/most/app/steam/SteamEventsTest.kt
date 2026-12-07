package io.most.app.steam

import `in`.dragonbra.javasteam.protobufs.steamclient.SteammessagesClientserverFriends.CMsgClientPlayerNicknameList
import `in`.dragonbra.javasteam.protobufs.steamclient.SteammessagesFriendmessagesSteamclient.CFriendMessages_AckMessage_Notification
import `in`.dragonbra.javasteam.protobufs.steamclient.SteammessagesFriendmessagesSteamclient.CFriendMessages_IncomingMessage_Notification
import `in`.dragonbra.javasteam.protobufs.steamclient.SteammessagesFriendmessagesSteamclient.CFriendMessages_MessageReaction_Notification
import `in`.dragonbra.javasteam.protobufs.steamclient.SteammessagesFriendmessagesSteamclient.EMessageReactionType
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class SteamEventsTest {
    private val bob = 76561197960265771L
    private val alice = 76561197960265770L

    private fun incoming(type: Int, text: String = "", echo: Boolean = false) =
        CFriendMessages_IncomingMessage_Notification.newBuilder()
            .setSteamidFriend(bob).setChatEntryType(type).setMessage(text).setMessageNoBbcode(text)
            .setRtime32ServerTimestamp(1_700_000_000).setOrdinal(2).setLocalEcho(echo)

    @Test
    fun textTypingAndInviteEntriesMapToEvents() {
        assertEquals(
            SteamFriendMessage(bob, 1_700_000_000, 2, "Hello", false, "Bob"),
            steamIncomingEvent(incoming(1, "Hello"), "Bob") { null },
        )
        assertEquals(SteamTyping(bob), steamIncomingEvent(incoming(2), "Bob") { null })
        assertNull("the user's own typing echo is not shown", steamIncomingEvent(incoming(2, echo = true), "Bob") { null })
        assertEquals(
            SteamFriendMessage(bob, 1_700_000_000, 2, "", false, "Bob", GAME_INVITE_KIND, "Fixture Quest"),
            steamIncomingEvent(incoming(3), "Bob") { "Fixture Quest" },
        )
        assertEquals("Fixture Arena",
            (steamIncomingEvent(incoming(3, "Fixture Arena"), "Bob") { "Fixture Quest" } as SteamFriendMessage).game)
        assertNull("a link is not a game title",
            (steamIncomingEvent(incoming(3, "steam://run/10"), "Bob") { null } as SteamFriendMessage).game)
        assertNull("other entry types are ignored", steamIncomingEvent(incoming(6), "Bob") { null })
        assertNull(steamIncomingEvent(incoming(1, "Hi").setSteamidFriend(0), null) { null })
    }

    @Test
    fun reactionNotificationsNameTheirMessage() {
        val reaction = CFriendMessages_MessageReaction_Notification.newBuilder()
            .setSteamidFriend(bob).setServerTimestamp(1_700_000_000).setOrdinal(3).setReactor(alice)
            .setReactionType(EMessageReactionType.k_EMessageReactionType_Emoticon).setReaction(":steamhappy:")
            .setIsAdd(true)
        assertEquals(
            SteamReaction(bob, 1_700_000_000, 3, alice, "emoticon", ":steamhappy:", true),
            steamReactionEvent(reaction),
        )
        assertEquals("sticker", steamReactionEvent(
            reaction.clone().setReactionType(EMessageReactionType.k_EMessageReactionType_Sticker).setIsAdd(false))?.type)
        assertNull(steamReactionEvent(reaction.clone().setReactionType(EMessageReactionType.k_EMessageReactionType_Invalid)))
        assertNull(steamReactionEvent(reaction.clone().setReaction(" ")))
        assertEquals(
            """{"peer":"76561197960265771","timestamp":1700000000,"ordinal":3,"reactor":"76561197960265770","type":"emoticon","key":":steamhappy:","add":true}""",
            steamReactionJson(steamReactionEvent(reaction)!!).toString(),
        )
    }

    @Test
    fun readAcknowledgementsCarryTheConversationTime() {
        val ack = CFriendMessages_AckMessage_Notification.newBuilder().setSteamidPartner(bob).setTimestamp(-1)
        assertEquals(SteamReadAck(bob, 4_294_967_295), steamReadAck(ack))
        assertNull(steamReadAck(ack.clone().setTimestamp(0)))
    }

    @Test
    fun nicknameListsReplaceOrUpdateTheKnownSet() {
        fun list(incremental: Boolean, removal: Boolean, vararg names: Pair<Long, String>) =
            CMsgClientPlayerNicknameList.newBuilder().setIncremental(incremental).setRemoval(removal).apply {
                for ((id, name) in names) addNicknames(
                    CMsgClientPlayerNicknameList.PlayerNickname.newBuilder().setSteamid(id).setNickname(name))
            }
        val carol = 76561197960265772L
        assertNull("an update before the full list is not a complete set",
            applySteamNicknames(null, list(true, false, bob to "Bobby")))
        val full = applySteamNicknames(null, list(false, false, bob to "Bobby", carol to " Caz "))
        assertEquals(mapOf(bob to "Bobby", carol to "Caz"), full)
        val renamed = applySteamNicknames(full, list(true, false, bob to "Robert"))
        assertEquals(mapOf(bob to "Robert", carol to "Caz"), renamed)
        assertEquals(mapOf(bob to "Robert"), applySteamNicknames(renamed, list(true, true, carol to "")))
        assertEquals(emptyMap<Long, String>(), applySteamNicknames(renamed, list(false, false)))
        assertEquals("""{"76561197960265771":"Robert","76561197960265772":"Caz"}""", steamNicknamesJson(renamed!!).toString())
    }
}
