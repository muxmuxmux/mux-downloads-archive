package io.most.shared

import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.TextFieldValue
import kotlinx.serialization.json.Json
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

class ChatMentionsTest {
    private val scope = ChatMentionScope(24, "work")
    private val candidate = ChatMentionCandidate("alice-seat", "Alice Example", "@alice.e")

    private fun editor(text: String, caret: Int = text.length) = TextFieldValue(text, TextRange(caret))

    @Test
    fun triggersOnlyOnTypingStandaloneAtSign() {
        assertEquals(3, activateMention("Hi ", editor("Hi @"), null, emptyList()))
        assertNull(activateMention("email alice", editor("email alice@"), null, emptyList()))
        assertNull(mentionToken(editor("alice@example.com"), emptyList()))
        assertNull(activateMention("@Alice", editor("@Alice"), null, emptyList()))
        assertNull(activateMention("", editor("pasted @Alice"), null, emptyList()))
        assertEquals(8, activateMention("Replace Alice", editor("Replace @Alice", 9), null, emptyList()))
        assertNull(activateMention("https://example.org/", editor("https://example.org/@"), null, emptyList()))
        assertNull(mentionToken(TextFieldValue("@Alice", TextRange(1, 4)), emptyList()))
        assertEquals(MentionToken(1, 5, "Al"), mentionToken(editor("(@Ali)", 4), emptyList()))
    }

    @Test
    fun compositionCommitRetainsThePickerAnchor() {
        val composing = TextFieldValue("Hello @Ali", TextRange(10), TextRange(7, 10))
        assertNull(mentionToken(composing, emptyList()))
        val active = activateMention("Hello @", composing, 6, emptyList())
        assertEquals(6, active)
        val committed = composing.copy(composition = null)
        assertEquals(6, activateMention(composing.text, committed, active, emptyList()))
        assertEquals("Ali", mentionToken(committed, emptyList())?.search)
        assertNull(activateMention("alice@", composing.copy(text = "alice@Ali", selection = TextRange(9),
            composition = TextRange(6, 9)), null, emptyList()))
    }

    @Test
    fun midwordPickKeepsSuffixPunctuationAndAllOtherText() {
        val old = editor("  ☕ @Ali, see you!", 7)
        val token = assertNotNull(mentionToken(old, emptyList()))
        val (inserted, context) = insertMention(old, token, candidate, scope, null)
        assertEquals("  ☕ @Alice Example, see you!", inserted.text)
        assertEquals(18, inserted.selection.start)
        assertTrue(scope.contains(context))
        assertFalse(ChatMentionScope(25, "work").contains(context))
        assertFalse(ChatMentionScope(24, "personal").contains(context))
        assertEquals("@Alice Example", inserted.text.substring(context.mentions.single().start, context.mentions.single().end))
        assertEquals(ChatMentionSpan("alice-seat", 2, 16), context.forSending(inserted.text).mentions.single())
    }

    @Test
    fun existingReferencesSurviveOutsideEditsAndUnlinkOnInsideEdits() {
        val start = editor("@A")
        val (picked, context) = insertMention(start, assertNotNull(mentionToken(start, emptyList())), candidate, scope, null)
        assertEquals("@Alice Example ", picked.text)
        val second = editor(picked.text + "@B")
        val nextToken = assertNotNull(mentionToken(second, context.mentions))
        val (both, all) = insertMention(second, nextToken, ChatMentionCandidate("bob-seat", "Bob"), scope, context)
        assertEquals("@Alice Example @Bob ", both.text)
        assertEquals(listOf("alice-seat", "bob-seat"), all.mentions.map { it.id })
        assertNull(mentionToken(editor(both.text, 3), all.mentions))
        val prefixed = assertNotNull(all.updated(both.text, "💬 " + both.text))
        assertEquals(3, prefixed.mentions.first().start)
        assertEquals("bob-seat", all.updated(both.text, both.text.replace("Alice", "Anna"))?.mentions?.single()?.id)
        assertNull(context.updated(picked.text, "@Alice Examples "))
        assertNotNull(context.updated(picked.text, "@Alice Example!"))
    }

    @Test
    fun matchingUsesExactProviderNamesAndHandles() {
        val choices = listOf(ChatMentionCandidate("b", "Carla", "al.test"), ChatMentionCandidate("c", "Xavier"), candidate)
        assertEquals(listOf("alice-seat", "b"), filterMentionCandidates(choices, "al").map { it.id })
        assertEquals(listOf("alice-seat"), filterMentionCandidates(choices, "Example").map { it.id })
        assertEquals(emptyList(), filterMentionCandidates(choices, "xai"))
    }

    @Test
    fun minorNameTyposStayWithinTheRosterAndHandlesStayLiteral() {
        val roster = listOf(
            ChatMentionCandidate("typo-seat", "Ailce"),
            candidate,
            ChatMentionCandidate("exact-seat", "Alice"),
            ChatMentionCandidate("handle-seat", "Cobalt Example", "@cedarmouse"),
            ChatMentionCandidate("id-label-seat", "nightjar@example.com"),
        )
        assertEquals(listOf("exact-seat", "alice-seat", "typo-seat"), filterMentionCandidates(roster, "alice").map { it.id })
        assertEquals(listOf("exact-seat", "alice-seat"), filterMentionCandidates(roster, "alcie").map { it.id })
        assertEquals(listOf("handle-seat"), filterMentionCandidates(roster, "cedarmouse").map { it.id })
        assertTrue(filterMentionCandidates(roster, "cedramouse").isEmpty())
        assertTrue(filterMentionCandidates(roster, "ngihtjar").isEmpty())
        assertTrue(filterMentionCandidates(roster, "alx").isEmpty())
        assertEquals(LocalNameMatch.Typo, LocalNameQuery("brtholmew").name("Bartholomew"))
        assertEquals(LocalNameMatch.None, LocalNameQuery("axbcdya").name("aabcdza"))
    }

    @Test
    fun draftCanRestoreMentionsAlongsideLegacySubjectAndText() {
        val state = DraftState {}
        val editor = SubjectDraft(state)
        val context = ChatMentionContext(scope.conversationId, scope.profileId, listOf(ChatMentionSpan(candidate.id, 3, 17)))
        editor.subject = "A subject"
        editor.setComposerText("Hi @Alice Example", context)
        val saved = Json.encodeToString(state.local.value)
        val restored = DraftState {}
        restored.local.value = Json.decodeFromString(saved)
        val after = SubjectDraft(restored)
        assertEquals("A subject", after.subject)
        assertEquals("Hi @Alice Example", after.body)
        assertEquals(context, after.mentionContext)
        after.subject = "Changed"
        assertEquals(context, after.mentionContext)
        after.setComposerText(after.body, null)
        assertNull(after.mentionContext)
        assertEquals(ComposerDraft("plain"), Json.decodeFromString<ComposerDraft>("""{"text":"plain"}"""))
    }
}
