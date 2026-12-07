package io.most.shared

import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.TextFieldValue
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class BlastUiTest {
    @Test
    fun reviewUsesFrozenMessagesAndBlocksUnresolvedRecipients() {
        val alice = BroadcastPreviewRecipient("p:1", name = "Alice", text = "Hello Alice", conversationId = 8, eligible = true)
        val bob = BroadcastPreviewRecipient("p:2", name = "Bob", text = "Hello Bob", conversationId = 9, eligible = true)
        val preview = BlastPreview(reviewId = "example-review", recipients = listOf(alice, bob), canSend = true)
        assertTrue(blastReviewCanSend(preview))
        assertFalse(blastReviewCanSend(preview.copy(reviewId = "")))
        assertFalse(blastReviewCanSend(preview.copy(recipients = listOf(alice, bob.copy(eligible = false)))))
        assertFalse(blastReviewCanSend(preview.copy(recipients = listOf(alice.copy(conversationId = 0)))))
    }

    @Test
    fun previewAndConfirmationUseSeparateRequests() = runTest {
        val commands = mutableListOf<Pair<String, JsonObject>>()
        val fake = object : CoreClient {
            override val events: SharedFlow<JsonObject> = MutableSharedFlow()
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                commands += method to params
                return MostJson.parseToJsonElement(
                    when (method) {
                        "blast.preview" -> """{"review_id":"review","can_send":true,"recipients":[{"thread_id":"p:1","conversation_id":8,"eligible":true,"text":"Hello Alice"}]}"""
                        "blast.send" -> """{"id":1,"blast_group_id":7}"""
                        else -> error(method)
                    },
                )
            }
        }
        val api = Api(fake)
        val review = api.previewBlast(7, "Hello {greeting_name}")
        assertEquals(listOf("blast.preview"), commands.map { it.first })
        assertEquals("Hello Alice", review.recipients.single().text)
        api.sendReviewedBlast(7, review.reviewId)
        assertEquals(listOf("blast.preview", "blast.send"), commands.map { it.first })
        assertEquals(JsonObject(mapOf("id" to JsonPrimitive(7), "review_id" to JsonPrimitive("review"))), commands.last().second)
    }

    @Test
    fun acceptedRoutesDoNotReportSentOrRead() {
        val accepted = BroadcastRecipient(id = 1, status = "accepted", itemStatus = "read")
        val sent = BroadcastRecipient(id = 2, status = "sent", itemStatus = "delivered")
        val uncertain = BroadcastRecipient(id = 3, status = "uncertain")
        val draft = Broadcast(id = 1, total = 3, sent = 1, recipients = listOf(accepted, sent, uncertain))
        assertEquals("Sending · 1 of 3 sent · 1 to check", blastSendStatus(draft))
        assertEquals("Sending", blastRouteStatus(accepted))
        assertEquals("Delivered", blastRouteStatus(sent))
        assertEquals("Check the source chat", blastRouteStatus(uncertain))
    }

    @Test
    fun stalledRouteChecksShowTheirReason() {
        val waiting = BroadcastRecipient(id = 1, status = "waiting", error = "checking the route")
        val offline = BroadcastRecipient(id = 2, status = "waiting")
        val attention = BroadcastRecipient(id = 3, status = "attention", error = "the app's storage is busy")
        val blast = Broadcast(id = 1, total = 3, queued = 2, attention = 1, recipients = listOf(waiting, offline, attention))
        assertEquals("Waiting: checking the route", blastRouteStatus(waiting))
        assertEquals("Waiting", blastRouteStatus(offline))
        assertEquals("Needs attention: the app's storage is busy", blastRouteStatus(attention))
        assertEquals("Sending · 0 of 3 sent · 1 need attention", blastSendStatus(blast))
    }

    @Test
    fun templatesReplaceOnlyTheSelectedText() {
        val draft = TextFieldValue("Hello there, see you!", TextRange(6, 11))
        val inserted = insertBlastText(draft, "{greeting_name}")
        assertEquals("Hello {greeting_name}, see you!", inserted.text)
        assertEquals(TextRange(21), inserted.selection)
    }

    @Test
    fun blastNotificationRoutesToItsTimelineAndKeepsAnOpenDraft() {
        val stack = BackStack(Screen.Hub)
        applyNavRequest(stack, NavRequest.Blast(4, 12))
        val showing = stack.top
        assertEquals(Screen.Blast(4, 12), showing.screen)
        applyNavRequest(stack, NavRequest.Blast(4, 15))
        assertEquals(showing, stack.top)
    }

    @Test
    fun blastsAreInterleavedInAllAndGroupLists() {
        val threads = listOf(Thread("new", lastActivityTs = 50), Thread("old", lastActivityTs = 10))
        val blasts = listOf(BlastGroup(1, "Weekend", lastTs = 30))
        assertEquals(listOf("new", "blast:1", "old"), interleaveBlastThreads(threads, blasts).map { it.id })
        assertTrue(showBlastsInHub(HubFilter(kinds = listOf("group"))))
        assertFalse(showBlastsInHub(HubFilter(kinds = listOf("person"))))
        assertFalse(showBlastsInHub(HubFilter(networks = listOf("signal"))))
    }
}
