package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.encodeToJsonElement
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

class ChannelComposerSendTest {
    @Test
    fun offlineKdeComposerSendAddsFailedRowAndDoesNotReportSubmissionError() = runTest {
        val failed = Item(12, conversationId = 42, kind = "message", fromMe = true,
            summary = "See you later", sendStatus = "failed", sendError = "Laptop is not connected",
            canRetrySend = true, chatSendProfileId = "work")
        val api = Api(object : CoreClient {
            override val events = MutableSharedFlow<JsonObject>()

            override suspend fun call(method: String, params: JsonObject): JsonObject {
                assertEquals("channel.send", method)
                assertEquals(JsonPrimitive(42), params["conversation_id"])
                assertEquals(JsonPrimitive("work"), params["profile_id"])
                assertEquals(JsonPrimitive("See you later"), params["text"])
                return MostJson.encodeToJsonElement(failed) as JsonObject
            }
        })
        val rows = mutableListOf<Item>()
        var composerError: String? = null
        submitChannelComposer(
            submit = { api.sendMessage(42, failed.summary, profileId = "work") },
            onAccepted = { item -> rows.add(requireNotNull(item)) },
            onRejected = { composerError = it },
        )
        assertNull(composerError)
        assertEquals(12L, rows.single().id)
        assertEquals(DeliveryLabel.Failed, messageStatus(rows.single(), "")?.delivery)
        assertEquals("Laptop is not connected", messageStatus(rows.single(), "")?.error)
        assertTrue(rows.single().canRetrySend)
    }
}
