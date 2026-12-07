package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertTrue
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.jsonObject

class ArchiveTransferTest {
    @Test
    fun importCompletionRefreshesInboxAndContacts() {
        val event = JsonObject(mapOf("type" to JsonPrimitive("archive.current.changed")))
        assertTrue(event.type() in HubEvents)
        assertTrue(event.isPeopleEvent())
    }

    @Test
    fun reviewAndApplyPreserveExactSelectionDigestAndTarget() = runTest {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val client = object : CoreClient {
            override val events = MutableSharedFlow<JsonObject>()
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                calls += method to params
                return MostJson.parseToJsonElement(when (method) {
                    "archive.current.preview" -> """{"token":"receipt","sha256":"fixture","profile_id":"global","profile_name":"Global","selection":{"categories":["graph"]},"counts":{"graph":2}}"""
                    "archive.current.apply" -> """{"added":{"graph":2},"skipped":{}}"""
                    else -> "{}"
                })
            }
        }
        val source = object : ArchiveInput {
            override val path = "/private/fixture.mux"
            override fun remove() = Unit
        }
        val categories = setOf("graph")
        val review = client.reviewArchive(source, "synthetic-key", EverythingProfileId, categories)
        val preview = calls.single().second
        assertEquals(JsonPrimitive(EverythingProfileId), preview["profile_id"])
        assertEquals(JsonPrimitive("synthetic-key"), preview["encryption_key"])
        assertFailsWith<IllegalArgumentException> { client.applyArchive(review, "work", categories) }
        assertFailsWith<IllegalArgumentException> { client.applyArchive(review, GlobalProfileId, setOf("contacts")) }
        assertEquals(1, calls.size)
        assertEquals(mapOf("graph" to 2L), client.applyArchive(review, archiveDestination(EverythingProfileId), categories).added)
        val apply = calls.last().second
        assertEquals(JsonPrimitive("fixture"), apply["sha256"])
        assertEquals(JsonPrimitive("receipt"), apply["token"])
        assertEquals(preview["selection"]?.jsonObject, apply["selection"]?.jsonObject)
    }
}
