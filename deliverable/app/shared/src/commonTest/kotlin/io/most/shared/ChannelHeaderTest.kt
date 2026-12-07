package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class ChannelHeaderTest {
    @Test
    fun directAndGroupChatsShareTheAvatarBadgeAndShowOnlyDistinctAccounts() {
        val work = Account("whatsapp:work", network = "whatsapp", remoteName = "Work")
        val home = Account("whatsapp:home", network = "whatsapp", remoteName = "Home")
        val direct = Conversation(1, accountId = work.id, network = work.network, kind = "dm", title = "Alice")
        for (chat in listOf(direct, direct.copy(id = 2, kind = "group", title = "Cycling"))) {
            assertTrue(channelUsesChatHeader(chat))
            assertNull(channelHeaderSourceLabel(chat, listOf(work)))
            assertEquals("Work", channelHeaderSourceLabel(chat, listOf(work, home)))
        }
        assertFalse(channelUsesChatHeader(direct.copy(threadKind = "marketplace")))
        assertFalse(channelUsesChatHeader(direct.copy(network = TrackingNetwork)))
        val email = Conversation(3, network = "gmail", kind = "email_thread")
        assertFalse(channelUsesChatHeader(email))
        assertEquals("Gmail", channelHeaderSourceLabel(email, emptyList()))
    }

    @Test
    fun nearbyDeviceChatsUseTheExactPersonInsteadOfAThreadProfile() {
        for (network in listOf("kdeconnect", "localsend")) {
            val chat = Conversation(4, network = network, kind = "dm")
            assertFalse(chat.hasThreadProfile())
            assertNull(chat.channelProfilePerson(null))
            assertEquals(12L, chat.copy(threadPersonId = 91).channelProfilePerson(12L))
            assertFalse(chat.copy(kind = "group").hasThreadProfile())
        }
        assertFalse(Conversation(5, network = "telegram", kind = "dm").hasThreadProfile())
    }
}
