package io.most.app

import io.most.shared.AvatarMember
import io.most.shared.Conversation
import io.most.shared.notificationAvatar
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class NotificationConversationAvatarTest {
    private val alice = AvatarMember(10, "Alice", "mxc://local/alice")
    private val bob = AvatarMember(20, "Bob")

    @Test
    fun projectedEmailMembersUseGroupMessagingAndTheCollageWithOneUnreadSender() {
        val thread = Conversation(1, network = "imap", kind = "email_thread", avatarMembers = listOf(bob, alice))
        val appearance = notificationConversationAppearance(thread, email = true, unreadEmailSenders = 1)

        assertTrue(appearance.group)
        assertEquals(listOf(alice, bob), appearance.members)
        assertFalse(appearance.newestEmailSenderIcon)
        assertFalse(appearance.directSenderIcon)
        assertEquals(alice.avatar, notificationAvatar(alice.avatar, alice.name, thread.kind, thread.avatar, thread.title).uri)
        assertEquals("", notificationAvatar("", bob.name, thread.kind, thread.avatar, thread.title).uri)
    }

    @Test
    fun singleMemberEmailKeepsSenderIconAndGroupStyleStillFollowsSeveralUnreadSenders() {
        val thread = Conversation(1, network = "gmail", kind = "email_thread", avatarMembers = listOf(alice))
        val single = notificationConversationAppearance(thread, email = true, unreadEmailSenders = 1)
        assertFalse(single.group)
        assertTrue(single.members.isEmpty())
        assertTrue(single.newestEmailSenderIcon)

        val several = notificationConversationAppearance(thread, email = true, unreadEmailSenders = 2)
        assertTrue(several.group)
        assertTrue(several.members.isEmpty())
        assertTrue(several.newestEmailSenderIcon)
    }

    @Test
    fun chosenGroupPhotoKeepsPrecedenceAndDirectMessagesKeepTheirOwnPicture() {
        val conversation = Conversation(1, kind = "group", avatar = "mxc://local/chosen", avatarMembers = listOf(alice, bob))
        val group = notificationConversationAppearance(conversation, email = false, unreadEmailSenders = 0)
        assertTrue(group.group)
        assertTrue(group.members.isEmpty())
        assertFalse(group.newestEmailSenderIcon)
        assertFalse(group.directSenderIcon)

        val direct = notificationConversationAppearance(conversation.copy(kind = "dm"), email = false, unreadEmailSenders = 0)
        assertFalse(direct.group)
        assertTrue(direct.directSenderIcon)
        assertTrue(direct.members.isEmpty())
        assertEquals(conversation.avatar, notificationAvatar("", alice.name, "dm", conversation.avatar, "").uri)
    }

    @Test
    fun directMessageUsesSenderPhotoEvenWithoutARoomPhoto() {
        val direct = Conversation(1, network = "whatsapp", kind = "dm", title = "Alice")

        assertTrue(notificationConversationAppearance(direct, email = false, unreadEmailSenders = 0).directSenderIcon)
        assertEquals(alice.avatar, notificationAvatar(alice.avatar, alice.name, direct.kind, direct.avatar, direct.title).uri)
    }

    @Test
    fun groupAndDiscussionMembersAreDistinctStableAndBoundedBeforeLoadingPictures() {
        val extra = listOf(AvatarMember(30, "Carla"), AvatarMember(40, "David"), AvatarMember(50, "Eve"))
        val members = listOf(bob, alice, alice.copy(name = "Duplicate")) + extra.reversed()
        for (kind in listOf("group", "thread")) {
            val conversation = Conversation(1, kind = kind, avatarMembers = members)
            val appearance = notificationConversationAppearance(conversation, email = false, unreadEmailSenders = 0)
            assertTrue(appearance.group)
            assertEquals(listOf(alice, bob) + extra.take(2), appearance.members)
        }
    }
}
