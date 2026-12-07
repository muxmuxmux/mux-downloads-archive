package io.most.shared

import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.Json
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

// Pending scheduled messages in a chat (views.md "Pending scheduled messages"): which show, how they
// read, what they offer, and which core events reload them.
class PendingSendsTest {
    private val berlin = "Europe/Berlin"
    private val day = 24 * 3_600_000L

    // Tuesday 24 Nov 2026, 14:00 in Berlin; 20 781 days after 1970-01-01.
    private fun at(dayOffset: Int, h: Int, m: Int) = zoneMillis(20_781L + dayOffset, h, m, berlin)
    private val now = at(0, 14, 0)

    private val telegramChat = 10L
    private val whatsappChat = 20L
    private val otherChat = 30L

    private val list = listOf(
        ScheduledSend(id = 1, conversationId = whatsappChat, text = "See you", dueTs = at(1, 9, 0)),
        ScheduledSend(id = 2, conversationId = telegramChat, text = "Ahoj", dueTs = at(0, 15, 40), original = "Hi"),
        ScheduledSend(id = 3, conversationId = telegramChat, text = "Going out", dueTs = at(0, 14, 0), status = "sending"),
        ScheduledSend(id = 4, conversationId = otherChat, text = "Not this chat", dueTs = at(0, 16, 0)),
        ScheduledSend(id = 5, conversationId = telegramChat, text = "Already sent", dueTs = at(0, 13, 0), status = "sent"),
        ScheduledSend(id = 6, conversationId = whatsappChat, text = "Cancelled", dueTs = at(0, 18, 0), status = "cancelled"),
    )

    @Test
    fun aPersonWithSeveralNetworksSeesEachPendingMessageWithItsNetwork() {
        val b = pendingBubbles(list, setOf(telegramChat, whatsappChat), mapOf(telegramChat to "telegram", whatsappChat to "whatsapp"), now, berlin)
        assertEquals(listOf(3L, 2L, 1L), b.map { it.message.id }, "only pending and sending ones of these chats, soonest first")
        assertEquals(listOf("Sending…", "Sends Today 15:40", "Sends Tomorrow 9:00"), b.map { it.label })
        assertEquals(listOf(false, true, false), b.map { it.translated })
        assertEquals(listOf("telegram", "telegram", "whatsapp"), b.map { it.network })
    }

    @Test
    fun aSingleNetworkShowsNoNetworkIcon() {
        val b = pendingBubbles(list, setOf(whatsappChat), mapOf(whatsappChat to "whatsapp"), now, berlin)
        assertEquals(listOf(1L), b.map { it.message.id })
        assertNull(b.single().network)
    }

    @Test
    fun aPendingBubbleOffersTheScheduledScreensActions() {
        val b = pendingBubbles(list, setOf(telegramChat, whatsappChat), emptyMap(), now, berlin)
        val pending = b.first { it.message.id == 1L }
        assertEquals(listOf("Send now", "Edit", "Change time", "Cancel"), pending.actions.map { it.label })
        assertFalse(pending.sending)
        val sending = b.first { it.message.id == 3L }
        assertTrue(sending.sending)
        assertTrue(sending.actions.isEmpty(), "a message going out offers nothing")
    }

    @Test
    fun laterDaysUseTheSnoozeFormat() {
        val far = listOf(ScheduledSend(id = 7, conversationId = whatsappChat, text = "x", dueTs = at(6, 9, 0)))
        assertEquals("Sends Mon 9:00", pendingBubbles(far, setOf(whatsappChat), emptyMap(), now, berlin).single().label)
        val further = listOf(ScheduledSend(id = 8, conversationId = whatsappChat, text = "x", dueTs = at(13, 9, 0)))
        assertEquals("Sends Mon 7 Dec 9:00", pendingBubbles(further, setOf(whatsappChat), emptyMap(), now, berlin).single().label)
    }

    @Test
    fun scheduledChangedReloadsOnlyTheChatsItNames() {
        fun event(json: String): JsonObject = Json.parseToJsonElement(json).jsonObject
        val mine = setOf(telegramChat, whatsappChat)
        assertTrue(pendingSendsChanged(event("""{"type":"scheduled.changed","conversation_ids":[20]}"""), mine))
        assertFalse(pendingSendsChanged(event("""{"type":"scheduled.changed","conversation_ids":[30]}"""), mine))
        assertTrue(pendingSendsChanged(event("""{"type":"scheduled.changed","next_due_ts":0}"""), mine), "naming none means any")
    }

    @Test
    fun theConfirmationNamesTheTime() {
        assertEquals("Scheduled for Tomorrow 9:00", scheduledConfirmation(at(1, 9, 0), edited = false, now = now, zone = berlin))
        assertEquals("Rescheduled for Today 18:00", scheduledConfirmation(at(0, 18, 0), edited = true, now = now, zone = berlin))
    }

    @Test
    fun theCoresMessageCarriesItsTranslatedMark() {
        val m = MostJson.decodeFromString<ScheduledSend>("""{"id":2,"conversation_id":10,"text":"Ahoj","due_ts":1,"status":"pending","original":"Hi"}""")
        assertEquals("Hi", m.original)
        assertTrue(pendingBubbles(listOf(m), setOf(10L), emptyMap(), 0, berlin).single().translated)
        assertEquals(day, at(1, 0, 0) - at(0, 0, 0))
    }
}
