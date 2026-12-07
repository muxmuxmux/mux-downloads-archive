package io.most.shared

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Job
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals

class ReadOpeningsTest {
    @Test
    fun explicitUnreadWaitsForSlowOldReadAndSurvivesImmediateBack() = runTest {
        val reading = ReadOpenings()
        val events = mutableListOf<String>()
        val releaseRead = CompletableDeferred<Unit>()
        val chat = 42L
        launch(start = CoroutineStart.UNDISPATCHED) {
            reading.autoRead(4, chat, { true }) {
                events += "old read started"
                releaseRead.await()
                events += "old read ended"
            }
        }
        val screen = CoroutineScope(coroutineContext + Job())
        reading.markUnread(4, chat, screen, {}, {}) {
            events += "mark unread"
            UnreadAction(5, 1)
        }
        screen.cancel()
        launch {
            reading.autoRead(4, chat, { true }) { events += "same opening (should not run)" }
            reading.autoRead(3, chat, { true }) { events += "covered opening (should not run)" }
        }
        releaseRead.complete(Unit)
        runCurrent()

        assertEquals(listOf("old read started", "old read ended", "mark unread"), events)
        reading.autoRead(5, chat, { false }) { events += "gesture preview (should not run)" }
        reading.autoRead(5, chat, { true }) { events += "later opening" }
        assertEquals("later opening", events.last())
        assertEquals(4, events.size)
    }

    @Test
    fun markUnreadOnlyHoldsItsOwnChannelOfAMergedView() = runTest {
        val reading = ReadOpenings(initial = mapOf(42L to 4L))
        val seen = mutableListOf<Long>()
        for (channel in listOf(42L, 43L)) reading.autoRead(4, channel, { true }) { seen += channel }
        assertEquals(listOf(43L), seen)
        reading.markRead(42, clearHold = true) { seen += 42L }
        reading.autoRead(4, 42, { true }) { seen += 42L }
        assertEquals(listOf(43L, 42L, 42L), seen)
    }

    @Test
    fun mergedDividerUsesTheExplicitAnchorBeforeUnseenCounts() {
        val items = listOf(
            Item(1, conversationId = 42, nativeId = "marked", ts = 10),
            Item(2, conversationId = 43, ts = 20),
            Item(3, conversationId = 42, ts = 30),
        )
        assertEquals(UnreadMark(1, 2), unreadMarkOf(items, mapOf(42L to 1, 43L to 1), mapOf(42L to "marked")))
    }
}
