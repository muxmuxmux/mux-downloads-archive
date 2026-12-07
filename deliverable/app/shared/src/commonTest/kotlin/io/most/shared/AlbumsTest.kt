package io.most.shared

import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Album grouping (chat-networks.md "Albums"). */
class AlbumsTest {
    private var next = 1L

    private fun photo(ts: Long, sender: Long? = 7, caption: String = "", video: Boolean = false, conv: Long = 1) = Item(
        id = next++, conversationId = conv, ts = ts, senderIdentityId = sender, blobRef = "b$next",
        payload = buildJsonObject {
            put("msgtype", if (video) "m.video" else "m.image")
            if (caption.isNotBlank()) { put("body", caption); put("filename", "p.jpg") } else put("body", "p.jpg")
        },
    )

    private fun text(ts: Long, sender: Long? = 7) = Item(id = next++, conversationId = 1, ts = ts, senderIdentityId = sender, summary = "hi",
        payload = buildJsonObject { put("msgtype", "m.text") })

    @Test
    fun groupsConsecutivePhotosAndVideos() {
        val a = photo(1_000); val b = photo(20_000, video = true); val c = photo(70_000)
        val index = groupAlbums(listOf(a, b, c))
        val album = index.albumOf(a)!!
        assertEquals(listOf(a, b, c), album.items)
        assertTrue(album.hasVideo)
        assertTrue(index.hides(b) && index.hides(c))
        assertFalse(index.hides(a))
    }

    @Test
    fun breaksOnGapsSendersTextAndSingles() {
        val a = photo(1_000); val b = photo(100_000) // 99 s apart
        assertNull(groupAlbums(listOf(a, b)).albumOf(a))
        val c = photo(1_000); val d = photo(2_000, sender = 8)
        assertNull(groupAlbums(listOf(c, d)).albumOf(c))
        val e = photo(1_000); val t = text(2_000); val f = photo(3_000)
        assertNull(groupAlbums(listOf(e, t, f)).albumOf(e))
        val g = photo(1_000); val h = photo(2_000, conv = 2)
        assertNull(groupAlbums(listOf(g, h)).albumOf(g))
    }

    @Test
    fun failedAndUnconfirmedOutgoingPhotosKeepTheirOwnTimelineRows() {
        val failed = photo(1_000).copy(fromMe = true, sendStatus = "failed")
        val sent = photo(2_000).copy(fromMe = true, sendStatus = "sent")
        val uncertain = photo(3_000).copy(fromMe = true, sendStatus = "uncertain")
        val next = photo(4_000).copy(fromMe = true, sendStatus = "sent")
        val index = groupAlbums(listOf(failed, sent, uncertain, next))
        assertTrue(failed.requiresOwnDeliveryStatus())
        assertTrue(uncertain.requiresOwnDeliveryStatus())
        assertFalse(sent.requiresOwnDeliveryStatus())
        assertTrue(index.albums.isEmpty())
        assertFalse(index.hides(failed))
        assertFalse(index.hides(uncertain))
    }

    @Test
    fun captionsOnlyFirstOrLast() {
        val a = photo(1_000, caption = "trip"); val b = photo(2_000); val c = photo(3_000, caption = "end")
        assertEquals(3, groupAlbums(listOf(a, b, c)).albumOf(a)?.items?.size)
        // A caption in the middle ends the album after it.
        val d = photo(1_000); val e = photo(2_000, caption = "middle"); val f = photo(3_000); val g = photo(4_000)
        val index = groupAlbums(listOf(d, e, f, g))
        assertEquals(listOf(d, e), index.albumOf(d)?.items)
        assertEquals(listOf(f, g), index.albumOf(f)?.items)
    }

    @Test
    fun whatsAppNoticeJoinsTheAlbum() {
        val notice = Item(id = next++, conversationId = 1, ts = 1_000, senderIdentityId = 7, summary = "Sent an album with 2 images:",
            payload = buildJsonObject { put("msgtype", "m.notice") })
        val a = photo(1_500); val b = photo(1_600)
        val index = groupAlbums(listOf(notice, a, b))
        assertEquals(notice, index.albumOf(a)?.notice)
        assertTrue(index.hides(notice))
    }

    @Test
    fun stickersAndGifsStayAlone() {
        val sticker = Item(id = next++, conversationId = 1, ts = 1_000, senderIdentityId = 7, blobRef = "s", eventType = "m.sticker")
        val a = photo(2_000)
        assertNull(groupAlbums(listOf(sticker, a)).albumOf(sticker))
        assertNull(groupAlbums(listOf(sticker, a)).albumOf(a))
    }
}
