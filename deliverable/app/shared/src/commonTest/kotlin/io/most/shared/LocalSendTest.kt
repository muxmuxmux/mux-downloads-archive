package io.most.shared

import androidx.compose.ui.graphics.Color
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertSame
import kotlin.test.assertTrue

/** LocalSend in the app (localsend.md): its branding, the events the core pushes and the prompts' text. */
class LocalSendTest {
    private fun evt(s: String) = Json.parseToJsonElement(s).jsonObject

    @Test
    fun branding() {
        assertEquals("LocalSend", networkLabel("localsend"))
        assertSame(BrandMarks.LocalSend, networkGlyph("localsend"))
        assertEquals(Color(0xFF008080), networkColours("localsend")?.background)
    }

    @Test
    fun stateAndVisibility() {
        val st = localsendStateOf(evt("""{"type":"localsend.state","state":{"enabled":true,"mode":"open","alias":"Alice's phone","fingerprint":"AB","port":53317,"nearby":2,"running":true}}"""))!!
        assertEquals(2, st.nearby)
        assertEquals("Visible to nearby devices as Alice's phone", localsendVisibility(st))
        assertEquals("On while the app is open, as Alice's phone", localsendVisibility(st.copy(running = false)))
        assertEquals("Not visible to nearby devices", localsendVisibility(LocalSendStatus()))
        assertNull(localsendStateOf(evt("""{"type":"bitchat.state","state":{}}""")))
    }

    @Test
    fun offerPrompt() {
        val o = localsendOfferOf(evt("""{"type":"localsend.offer","offer":{"id":"o1","device":{"fingerprint":"CD","alias":"Bob's laptop","type":"desktop"},
            "verified":true,"size":2500000,"files":[{"name":"beach.jpg","size":2400000,"mime":"image/jpeg"},{"name":"notes.txt","size":100000,"mime":"text/plain"}]}}"""))!!
        assertEquals("Accept files from Bob's laptop?", offerTitle(o))
        assertEquals(listOf("beach.jpg · 2.4 MB", "notes.txt · 100 KB"), offerLines(o))
        val text = o.copy(text = true, files = listOf(LocalSendOfferFile("message.txt", 5, "text/plain", "Hello")))
        assertEquals(listOf("Hello"), offerLines(text))
        assertEquals("o1", localsendOfferEndedOf(evt("""{"type":"localsend.offer_ended","offer_id":"o1","reason":"cancelled"}""")))
        assertNull(localsendOfferEndedOf(evt("""{"type":"localsend.offer","offer_id":"o1"}""")))
    }

    @Test
    fun shareConfirmation() {
        val one = SharedPayload(listOf(PickedFile("/tmp/a.jpg", "image/jpeg", "a.jpg")))
        assertEquals("Send 1 file to Bob's laptop?", shareConfirmText(one, "Bob's laptop"))
        assertEquals("Send 2 files to Bob's laptop?", shareConfirmText(SharedPayload(one.files + one.files), "Bob's laptop"))
        assertEquals("Send this text to Bob's laptop?", shareConfirmText(SharedPayload(text = "hi"), "Bob's laptop"))
    }

    @Test
    fun offerNotificationsCarryOnlyTheExactChatRoute() {
        val offered = localsendOfferOf(evt("""{"type":"localsend.offer","offer":{"id":"offer-1","conversation_id":7,"device":{"alias":"Bob"}}}"""))!!
        assertEquals(7L, offered.conversation_id)
        assertTrue(offered.files.isEmpty())
        assertEquals("offer-1", localsendOfferEndedOf(evt("""{"type":"localsend.offer_answered","conversation_id":7,"offer_id":"offer-1"}""")))
        val pin = localsendTransferOf(evt("""{"type":"localsend.transfer","transfer":{"id":"t1","conversation_id":7,"state":"pin_required","pin_generation":2,"wrong_pin":true}}"""))!!
        assertEquals(7L, pin.conversation_id)
        assertEquals(2, pin.pin_generation)
        assertTrue(pin.wrong_pin)
    }

    @Test
    fun transferProgress() {
        val t = localsendTransferOf(evt("""{"type":"localsend.transfer","transfer":{"id":"t1","conversation_id":7,"alias":"Bob","files":3,"sent":1,"state":"sending"}}"""))!!
        assertTrue(t.active)
        assertEquals("Sending to Bob: 1 of 3", transferLine(t))
        assertEquals("Bob asks for a PIN", transferLine(t.copy(state = "pin_required")))
        val queued = t.copy(state = "queued")
        assertTrue(queued.active)
        assertEquals("Queued for Bob", transferLine(queued))
        val busy = t.copy(state = "receiver_busy")
        assertTrue(busy.active)
        assertEquals("Bob is busy. Will try again…", transferLine(busy))
        assertNull(transferLine(t.copy(state = "sent")))
        assertFalse(t.copy(state = "failed").active)
    }

    @Test
    fun threadsThatTakeFilesGetAttachments() {
        assertTrue(ChatFeatures(media = MediaFeatures(kinds = mapOf("file" to MediaKind()))).attachable)
        assertFalse(ChatFeatures().attachable)
        assertTrue(ChatFeatures(chat = true).attachable)
        // Any file type goes: the kinds have no type list.
        assertEquals("file", sendKind(PickSource.File, PickedFile("/tmp/x.zip", "application/zip", "x.zip"),
            MediaFeatures(kinds = mapOf("file" to MediaKind(), "image" to MediaKind()))))
    }

    @Test
    fun threadDevice() {
        assertEquals("AB12", localsendDeviceOf("localsend:AB12CD34/dev/AB12"))
        assertEquals("", localsendDeviceOf("!room:most.local"))
    }

    @Test
    fun sizes() {
        assertEquals("999 B", byteSize(999))
        assertEquals("12 KB", byteSize(12_345))
        assertEquals("1.2 GB", byteSize(1_234_567_890))
    }
}
