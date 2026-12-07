package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals

class DiagnosticsSnapshotTest {
    @Test
    fun theCoreSourceAsksForDiagnosticsSnapshotWithItsLimit() = runTest {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val client = object : CoreClient {
            override val events: SharedFlow<JsonObject> = MutableSharedFlow()
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                calls += method to params
                return buildJsonObject { put("issues", kotlinx.serialization.json.JsonArray(emptyList())) }
            }
        }
        val snap = coreDiagnosticsSnapshot(Api(client), limit = 20).snapshot()
        assertEquals(listOf("diagnostics.snapshot" to buildJsonObject { put("limit", 20) }), calls)
        assertEquals(setOf("issues"), snap.keys)
        assertEquals(JsonPrimitive(20), calls.single().second["limit"])
    }
}
