package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull

class ChatReadPresentationTest {
    private val first = Item(id = 1, accountId = "signal:personal", conversationId = 10, fromMe = true, sendStatus = "sent", ts = 10)
    private val second = first.copy(id = 2, accountId = "signal:work", conversationId = 20, sendStatus = "delivered", ts = 20)
    private val incoming = second.copy(id = 3, fromMe = false, sendStatus = "", ts = 30)
    private fun entry(item: Item) = TimelineEntry("item", item.ts, "signal", item)

    @Test
    fun statusFollowsTheLatestMessageAcrossMergedAccounts() {
        val albums = AlbumIndex(emptyMap())
        val recent = listOf(entry(first), entry(second), TimelineEntry("event", 25))
        val tail = chatMessageTail(recent)?.item
        assertNull(chatDeliveryItem(tail, first, albums))
        assertEquals(second, chatDeliveryItem(tail, second, albums))
        val reply = chatMessageTail(recent + entry(incoming))?.item
        assertNull(chatDeliveryItem(reply, second, albums))
        assertNull(chatDeliveryItem(reply, incoming, albums))
    }

    @Test
    fun multiSendUsesItsOwnSourceItemReceiptsAndLeavesThemOutOfTheDeliveryText() {
        val route = PersonMultiSendRoute(id = 1, conversationId = 10, network = "signal", accountId = "signal:personal",
            itemStatus = "read", sourceItemIds = listOf(first.id))
        val dispatch = PersonMultiSend(id = 1, text = "Example", ts = 10, routes = listOf(route))
        val match = GroupReadPosition(first.conversationId, first.id, 11)
        val wrong = match.copy(conversationId = 20)
        assertEquals(listOf(match), multiSendReadPositions(dispatch, listOf(match, wrong)))
        assertEquals("1 of 2 delivered", personMultiSendSummary(listOf(route.copy(itemStatus = "delivered")), 2))
        assertEquals("Sending", personMultiSendSummary(listOf(route.copy(itemStatus = "pending")), 2))
    }

    @Test
    fun oldReadersRemainAtTheirOwnMessagesAndAlbumReceiptsRemainVisible() {
        val photoOne = incoming.copy(id = 4, ts = 40)
        val photoTwo = incoming.copy(id = 5, ts = 41)
        val album = Album(listOf(photoOne, photoTwo))
        val albums = AlbumIndex(mapOf(photoOne.id to album, photoTwo.id to album))
        val old = GroupReadPosition(first.conversationId, first.id, 11, name = "Alice")
        val next = GroupReadPosition(second.conversationId, photoTwo.id, 12, name = "Bob")
        val sameReaderOtherAccount = GroupReadPosition(second.conversationId, incoming.id, 11, name = "Alice")
        val wrongSource = GroupReadPosition(first.conversationId, second.id, 13, name = "Wrong")
        val missing = GroupReadPosition(first.conversationId, 123, 14, name = "Outside the page")
        val visible = visibleChatReadPositions(listOf(old, next, sameReaderOtherAccount, wrongSource, missing),
            listOf(first, second, incoming, photoOne, photoTwo), albums)
        assertEquals(mapOf(first.id to listOf(old), photoOne.id to listOf(next),
            incoming.id to listOf(sameReaderOtherAccount)), visible)
        assertNotNull(visible[first.id])
        assertEquals(photoTwo.id, visible[photoOne.id]?.single()?.itemId)
    }
}
