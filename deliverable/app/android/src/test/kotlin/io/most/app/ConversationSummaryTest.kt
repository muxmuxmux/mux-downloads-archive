package io.most.app

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ConversationSummaryTest {
    @Test fun classifiesProfileStacksAndConversationChildren() {
        val base = "io.most.app.MESSAGES"
        assertEquals("", messageStackProfile(base, base))
        assertEquals("profile_a", messageStackProfile("$base.profile_a", base))
        assertNull(messageStackProfile("$base.profile_a.summary", base))
        assertNull(messageStackProfile("$base-other", base))
        assertTrue(isStackConversation(1042, null, "conversation_42", false))
        assertFalse(isStackConversation(1042, null, "conversation_42", true))
        assertFalse(isStackConversation(1042, "code", "conversation_42", false))
        assertFalse(isStackConversation(1042, null, "conversation_43", false))
        assertFalse(isStackConversation(1042, null, null, false))
    }

    @Test fun singleConversationUsesTheChildsDisplayAndDestination() {
        val direct = StackConversation("Alice", "Coffee at noon?", "chat", "conversation/42")
        val blast = StackConversation("Book club", "Thursday works", "chat", "blast/7/81")
        for (child in listOf(direct, blast)) {
            val result = conversationSummary(listOf(child))
            assertEquals(child.title, result.title)
            assertEquals(child.preview, result.preview)
            assertEquals(child.destination, result.destination)
            assertEquals("1 conversation", result.publicTitle)
        }
        val redacted = conversationSummary(listOf(direct.copy(title = null, preview = null)))
        assertEquals("1 conversation", redacted.title)
        assertNull(redacted.preview)
    }

    @Test fun multipleChildrenCountAcrossChannelsAndKeepOnlySameChannelTitles() {
        val alice = StackConversation("Alice", "Coffee at noon?", "chat", "conversation/42")
        val bob = StackConversation("Bob", "A document", "email", "conversation/43")
        val result = conversationSummary(listOf(alice, bob))
        assertEquals("2 conversations", result.title)
        assertEquals("2 conversations", result.publicTitle)
        assertEquals(listOf("Alice"), result.lines)
        assertNull(result.preview)
        assertNull(result.destination)

        val remaining = conversationSummary(listOf(bob))
        assertEquals("Bob", remaining.title)
        assertEquals("conversation/43", remaining.destination)
        val empty = conversationSummary<String>(emptyList())
        assertEquals("Messages", empty.title)
        assertNull(empty.destination)
    }

    @Test fun anActiveChildOrPendingPostProtectsTheGroupFromCancellation() {
        assertFalse(canRemoveStackSummary(hasGroupedChild = true, hasPendingPost = false))
        assertFalse(canRemoveStackSummary(hasGroupedChild = false, hasPendingPost = true))
        assertTrue(canRemoveStackSummary(hasGroupedChild = false, hasPendingPost = false))
    }

    @Test fun onlyASinglePrivateCollageCanAppearOnTheStackSummary() {
        val group = StackConversation("Study group", "Coffee at noon?", "chat", "conversation/42", hasPrivateCollage = true)
        val direct = StackConversation("Bob", "A document", "email", "conversation/43")
        val onlyGroup = conversationSummary(listOf(group))
        assertTrue(onlyGroup.mirrorChildCollage)
        assertEquals("1 conversation", onlyGroup.publicTitle)
        assertFalse(conversationSummary(listOf(direct)).mirrorChildCollage)
        assertFalse(conversationSummary(listOf(group, direct)).mirrorChildCollage)
        assertFalse(conversationSummary(listOf(group.copy(title = null, preview = null,
            destination = null, hasPrivateCollage = false))).mirrorChildCollage)
    }
}
