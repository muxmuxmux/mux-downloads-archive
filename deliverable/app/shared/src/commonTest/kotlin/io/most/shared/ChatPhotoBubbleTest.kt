package io.most.shared

import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class ChatPhotoBubbleTest {
    private fun photo(id: Long, body: String = "photo.jpg") = Item(
        id = id, conversationId = 1, ts = id * 1_000, blobRef = "fixture-$id",
        payload = buildJsonObject {
            put("msgtype", "m.image")
            put("body", body)
            put("filename", "photo.jpg")
        },
    )

    @Test
    fun bareIncomingPhotoNeedsNoFooter() {
        val incoming = photo(1)
        assertFalse(messageBubbleHasBody(true, incoming.caption(), false, false))
        assertNull(messageStatus(incoming, ""))
        val whitespace = photo(2, "   ")
        assertFalse(messageBubbleHasBody(true, whitespace.caption(), false, false))
    }

    @Test
    fun photoKeepsCaptionInBodyAndMovesEditsAndDeliveryOutside() {
        val captioned = photo(1, "Saturday walk")
        assertTrue(messageBubbleHasBody(true, captioned.caption(), false, false))
        val edited = photo(2).copy(edited = true)
        assertTrue(messageStatus(edited, "")?.edited == true)
        assertFalse(messageBubbleHasBody(true, edited.caption(), false, false))
        for (status in listOf("pending", "sent", "delivered", "read", "failed")) {
            val outgoing = photo(3).copy(fromMe = true, sendStatus = status)
            assertTrue(messageStatus(outgoing, "")?.delivery != null, status)
            assertFalse(messageBubbleHasBody(true, outgoing.caption(), false, false), status)
        }
    }

    @Test
    fun albumFooterUsesTheSourceOfItsCaption() {
        val first = photo(1)
        val last = photo(2, "Saturday walk")
        val album = Album(listOf(first, last))
        assertEquals(last.id, album.captionItem.id)
        assertTrue(messageBubbleHasBody(true, album.caption, false, false))
        assertFalse(messageBubbleHasBody(true, Album(listOf(first, photo(3))).caption, false, false))
    }
}
