package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class TimelineMessageRunsTest {
    private val first = Item(id = 1, accountId = "signal:example", conversationId = 10, senderIdentityId = 4, ts = 1_000)
    private val second = first.copy(id = 2, ts = 61_000)
    private val third = first.copy(id = 3, ts = 181_000)

    private fun row(item: Item, network: String = "signal") = TimelineEntry("item", item.ts, network, item)

    private fun placements(
        vararg entries: TimelineEntry,
        unreadId: Long? = null,
        separator: (Long, Long) -> Boolean = { _, _ -> false },
        day: (Long) -> Long = { 1 },
        albums: AlbumIndex = AlbumIndex(emptyMap()),
    ) = timelineMessageRuns(entries.toList(), albums, unreadId, separator, day)

    @Test
    fun anOlderPageSkipsMessagesAlreadyLoaded() {
        assertEquals(listOf(first, second, third), withOlderPage(listOf(first, second), listOf(second, third)))
        assertEquals(listOf(second, third), withOlderPage(emptyList(), listOf(second, third)))
    }

    @Test
    fun chatTimelineRowsMatchTheTimelineHelpers() {
        val sent = third.copy(fromMe = true, senderIdentityId = null)
        val items = listOf(first, second, sent)
        val rows = chatTimelineRows(items, "signal", firstUnreadId = null, seenPositions = emptyList())
        val entries = items.map { row(it) }
        assertEquals(timelineMessageRuns(entries, rows.albums, null), rows.runs)
        assertEquals(sent, rows.deliveryTail)
        assertTrue(rows.readers.isEmpty())
        assertTrue(chatTimelineRows(items, "signal", firstUnreadId = second.id, seenPositions = emptyList()).runs[second.id] == null)
    }

    @Test
    fun groupsConsecutiveMessagesWithoutChangingMessageRows() {
        assertEquals(mapOf(1L to MessageRunPosition.First, 2L to MessageRunPosition.Middle, 3L to MessageRunPosition.Last),
            placements(row(first), row(second.copy(edited = true)), row(third)))
        assertTrue(placements(row(second), row(third.copy(ts = third.ts + 1))).isEmpty())
    }

    @Test
    fun leavesAnonymousOrInterveningSendersAndDifferentRoutesSeparate() {
        assertTrue(placements(row(first.copy(senderName = "Alex")),
            row(second.copy(senderIdentityId = 7, senderName = "Alex"))).isEmpty())
        assertTrue(placements(row(first.copy(senderIdentityId = null, senderName = "Alex")),
            row(second.copy(senderIdentityId = null, senderName = "Alex"))).isEmpty())
        assertTrue(placements(row(first), row(second.copy(fromMe = true)), row(third)).isEmpty())
        assertTrue(placements(row(first), row(second, network = "telegram")).isEmpty())
        assertTrue(placements(row(first), row(second.copy(accountId = "signal:other"))).isEmpty())
        assertTrue(placements(row(first), row(second.copy(conversationId = 11))).isEmpty())
    }

    @Test
    fun groupsOneDeliveryStateAndPreservesDifferentFailures() {
        val sent = first.copy(fromMe = true, senderIdentityId = null, sendStatus = "sent")
        val latest = sent.copy(id = 2, ts = 2_000)
        assertEquals(mapOf(1L to MessageRunPosition.First, 2L to MessageRunPosition.Last),
            placements(row(sent), row(latest.copy(sendStatus = ""))))
        assertTrue(placements(row(sent), row(latest.copy(sendStatus = "read"))).isEmpty())
        assertTrue(placements(row(sent.copy(sendStatus = "failed", sendError = "First error")),
            row(latest.copy(sendStatus = "failed", sendError = "Second error"))).isEmpty())
    }

    @Test
    fun honorsUnreadDayMomentAndStandaloneRowBoundaries() {
        assertTrue(placements(row(first), row(second), unreadId = second.id).isEmpty())
        assertTrue(placements(row(first), row(second), day = { it / 60_000 }).isEmpty())
        assertTrue(placements(row(first), row(second), separator = { _, _ -> true }).isEmpty())
        assertTrue(placements(row(first), TimelineEntry("event", 2_000), row(second)).isEmpty())
        assertTrue(placements(row(first), row(second.copy(kind = "email")), row(third)).isEmpty())
        assertTrue(placements(row(first), row(second.copy(redacted = true)), row(third)).isEmpty())
        val album = Album(listOf(second, third))
        assertTrue(placements(row(first), row(second), row(third),
            albums = AlbumIndex(mapOf(second.id to album, third.id to album))).isEmpty())
    }
}
