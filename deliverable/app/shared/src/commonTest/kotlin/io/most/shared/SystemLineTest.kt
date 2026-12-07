package io.most.shared

import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

/** WhatsApp placeholders show as system lines (chat-networks.md "WhatsApp messages waiting for decryption"). */
class SystemLineTest {
    private val marked = buildJsonObject { put("msgtype", "m.notice"); put("body", "x"); put("fi.mau.whatsapp.undecryptable", true) }

    @Test
    fun pendingAndViewOnceAreSystemLines() {
        assertEquals("Waiting for this message from WhatsApp",
            Item(id = 1, kind = "pending", summary = "Waiting for this message from WhatsApp", payload = marked).systemLine())
        assertEquals("View once message: open WhatsApp on your phone to see it",
            Item(id = 2, summary = "View once message: open WhatsApp on your phone to see it", payload = marked).systemLine())
    }

    @Test
    fun otherItemsAreBubbles() {
        assertNull(Item(id = 3, summary = "hi", payload = buildJsonObject { put("msgtype", "m.text"); put("body", "hi") }).systemLine())
        assertNull(Item(id = 4, summary = "", payload = marked, redacted = true).systemLine())
    }
}
