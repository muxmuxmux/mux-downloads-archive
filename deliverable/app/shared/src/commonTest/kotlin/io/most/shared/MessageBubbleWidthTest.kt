package io.most.shared

import androidx.compose.ui.unit.dp
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals

class MessageBubbleWidthTest {
    private fun item(type: String, fromMe: Boolean = false) = Item(1, fromMe = fromMe, summary = "Hi",
        payload = buildJsonObject { put("msgtype", type) })

    @Test
    fun shortIncomingAndOutgoingTextShareTheMinimumWidth() {
        assertEquals(80.dp, regularTextBubbleMinWidth(item("m.text")))
        assertEquals(80.dp, regularTextBubbleMinWidth(item("m.text", fromMe = true)))
        assertEquals(80.dp, regularTextBubbleMinWidth(Item(2, summary = "Hi")))
    }

    @Test
    fun mediaEmailAndSystemRowsKeepTheirOwnSizing() {
        for (type in listOf("m.image", "m.video", "m.audio", "m.file", "m.location")) {
            assertEquals(0.dp, regularTextBubbleMinWidth(item(type)), type)
        }
        assertEquals(0.dp, regularTextBubbleMinWidth(item("m.text").copy(kind = "email")))
        assertEquals(0.dp, regularTextBubbleMinWidth(item("m.text").copy(kind = "pending")))
        assertEquals(0.dp, regularTextBubbleMinWidth(item("m.text").copy(redacted = true)))
        assertEquals(0.dp, regularTextBubbleMinWidth(Item(3, eventType = "m.sticker")))
    }
}
