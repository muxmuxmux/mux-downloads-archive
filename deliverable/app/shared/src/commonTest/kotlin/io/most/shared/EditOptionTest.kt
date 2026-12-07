package io.most.shared

import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

/** Edit in the long-press menu: offered, greyed out with a reason, or hidden (views.md "Message actions"). */
class EditOptionTest {
    private val minute = 60_000L
    private val now = 1_000_000_000L
    private val text = buildJsonObject { put("msgtype", "m.text"); put("body", "hi") }
    private val image = buildJsonObject { put("msgtype", "m.image"); put("body", "photo.jpg") }
    private fun mine(ageMs: Long = minute, editCount: Int = 0, payload: kotlinx.serialization.json.JsonObject = text) =
        Item(id = 1, kind = "message", fromMe = true, ts = now - ageMs, summary = "hi", payload = payload, sendStatus = "sent", editCount = editCount)

    private val whatsapp = ChatFeatures(chat = true, networkName = "WhatsApp", edit = true, editMaxAgeMs = 15 * minute)
    private val messenger = ChatFeatures(chat = true, networkName = "Messenger", edit = true, editMaxAgeMs = 15 * minute, editMaxCount = 5)

    @Test
    fun offeredWithinTheLimits() {
        assertEquals(EditOption(true), editOption(mine(), whatsapp, now))
        assertEquals(EditOption(true), editOption(mine(ageMs = 15 * minute), whatsapp, now))
        // No limit (Discord, Slack without a workspace window).
        assertEquals(EditOption(true), editOption(mine(ageMs = 400 * 24 * 60 * minute), ChatFeatures(chat = true, networkName = "Discord", edit = true), now))
        // A message from the phone has no send status.
        assertEquals(EditOption(true), editOption(mine().copy(sendStatus = ""), whatsapp, now))
        assertEquals(EditOption(true), editOption(mine(editCount = 4), messenger, now))
    }

    @Test
    fun greyedOutWithTheReason() {
        assertEquals(EditOption(false, "WhatsApp allows edits for 15 minutes"), editOption(mine(ageMs = 16 * minute), whatsapp, now))
        assertEquals(EditOption(false, "Telegram allows edits for 2 days"),
            editOption(mine(ageMs = 49 * 60 * minute), ChatFeatures(chat = true, networkName = "Telegram", edit = true, editMaxAgeMs = 48 * 60 * minute), now))
        assertEquals(EditOption(false, "Signal allows edits for 24 hours"),
            editOption(mine(ageMs = 25 * 60 * minute), ChatFeatures(chat = true, networkName = "Signal", edit = true, editMaxAgeMs = 24 * 60 * minute), now))
        assertEquals(EditOption(false, "Messenger allows 5 edits"), editOption(mine(editCount = 5), messenger, now))
        assertEquals(EditOption(false, "Google Messages does not support editing"),
            editOption(mine(), ChatFeatures(chat = true, networkName = "Google Messages"), now))
        assertEquals(EditOption(false, "Not connected to Signal"),
            editOption(mine(), ChatFeatures(chat = true, networkName = "Signal", unavailableReason = "Not connected to Signal"), now))
    }

    @Test
    fun hiddenWhereEditDoesNotApply() {
        assertNull(editOption(mine().copy(fromMe = false), whatsapp, now))
        assertNull(editOption(mine(payload = image), whatsapp, now))
        assertNull(editOption(mine().copy(sendStatus = "pending"), whatsapp, now))
        assertNull(editOption(mine().copy(sendStatus = "failed"), whatsapp, now))
        assertNull(editOption(mine().copy(redacted = true), whatsapp, now))
        assertNull(editOption(mine().copy(kind = "email"), whatsapp, now))
        // Features still loading, or not a chat (email, GitHub).
        assertNull(editOption(mine(), ChatFeatures(), now))
    }

    @Test
    fun featuresAndItemsDecodeTheCoreFields() {
        val f = MostJson.decodeFromString<ChatFeatures>("""{"chat":true,"edit":true,"edit_max_age_ms":900000,"edit_max_count":5,"network_name":"Messenger"}""")
        assertEquals(messenger, f)
        assertEquals(3, MostJson.decodeFromString<Item>("""{"id":1,"edit_count":3}""").editCount)
        assertEquals("1 minute", humanAge(minute))
        assertEquals("60 minutes", humanAge(60 * minute))
    }
}
