package io.most.shared

import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

class TypingStoreTest {
    private fun typing(conv: Long, who: Long, name: String, on: Boolean = true, timeoutMs: Long = 5_000, recording: Boolean = false) =
        buildJsonObject {
            put("type", "typing"); put("conversation_id", conv); put("identity_id", who); put("sender_name", name)
            put("typing", on); put("recording", recording); put("timeout_ms", timeoutMs)
        }

    @Test
    fun labelsNameTheTypersInGroupsAndNotInDirectChats() {
        val a = Typer("Alice", false, 0)
        val b = Typer("Bob", false, 0)
        val c = Typer("Carol", false, 0)
        val d = Typer("Dave", false, 0)
        assertNull(typingLabel(emptyList(), isGroup = true))
        assertEquals("typing…", typingLabel(listOf(a), isGroup = false))
        assertEquals("Alice is typing…", typingLabel(listOf(a), isGroup = true))
        assertEquals("Alice and Bob are typing…", typingLabel(listOf(a, b), isGroup = true))
        assertEquals("Alice, Bob and Carol are typing…", typingLabel(listOf(a, b, c), isGroup = true))
        assertEquals("Alice, Bob and 2 others are typing…", typingLabel(listOf(a, b, c, d), isGroup = true))
        assertEquals("Someone is typing…", typingLabel(listOf(Typer("", false, 0)), isGroup = true))
    }

    @Test
    fun recordingShowsOnlyWhenEveryoneIsRecording() {
        assertEquals("recording…", typingLabel(listOf(Typer("Alice", true, 0)), isGroup = false))
        assertEquals("Alice is recording…", typingLabel(listOf(Typer("Alice", true, 0)), isGroup = true))
        assertEquals("Alice and Bob are typing…", typingLabel(listOf(Typer("Alice", true, 0), Typer("Bob", false, 0)), isGroup = true))
    }

    @Test
    fun aStopOrTheTimeoutEndsTyping() {
        val store = TypingStore()
        store.onEvent(typing(1, 10, "Alice"), now = 0)
        store.onEvent(typing(1, 11, "Bob", timeoutMs = 12_000), now = 0)
        store.onEvent(typing(2, 12, "Carol"), now = 0)
        assertEquals(listOf("Alice", "Bob"), store.typers(listOf(1)).map { it.name })
        assertEquals(listOf("Alice", "Bob", "Carol"), store.typers(listOf(1, 2)).map { it.name })

        // A stop (also what the core sends when the typer's message arrives) removes only them.
        store.onEvent(typing(1, 10, "Alice", on = false), now = 1_000)
        assertEquals(listOf("Bob"), store.typers(listOf(1)).map { it.name })

        // Expiry drops Carol at 5 s and reports Bob's expiry next.
        assertEquals(12_000L, store.expire(now = 5_001))
        assertTrue(store.typers(listOf(2)).isEmpty())
        assertNull(store.expire(now = 12_001))
        assertTrue(store.typers(listOf(1, 2)).isEmpty())
    }

    @Test
    fun aRefreshExtendsTypingAndKeepsTheOrder() {
        val store = TypingStore()
        store.onEvent(typing(1, 10, "Alice"), now = 0)
        store.onEvent(typing(1, 11, "Bob"), now = 1_000)
        store.onEvent(typing(1, 10, "Alice"), now = 4_000)
        assertEquals(listOf("Alice", "Bob"), store.typers(listOf(1)).map { it.name })
        assertEquals(9_000L, store.typers(listOf(1)).first().until)
        assertEquals(6_000L, store.expire(now = 5_500))
    }

    @Test
    fun timeoutsAreClampedAndOtherEventsIgnored() {
        val store = TypingStore()
        store.onEvent(typing(1, 10, "Alice", timeoutMs = 0), now = 0)
        store.onEvent(typing(1, 11, "Bob", timeoutMs = 600_000), now = 0)
        assertEquals(listOf(TypingStore.MIN_TIMEOUT_MS, TypingStore.MAX_TIMEOUT_MS), store.typers(listOf(1)).map { it.until })
        store.onEvent(buildJsonObject { put("type", "item.added"); put("conversation_id", 3) }, now = 0)
        store.onEvent(typing(3, 12, "Carol", on = false), now = 0)
        assertTrue(store.typers(listOf(3)).isEmpty())
    }

    @Test
    fun dotsPulseInTurn() {
        assertEquals(1f, dotAlpha(0f, 0))
        assertEquals(0.4f, dotAlpha(0f, 1))
        assertEquals(1f, dotAlpha(1f, 1))
        assertEquals(1f, dotAlpha(2f, 2))
    }
}
