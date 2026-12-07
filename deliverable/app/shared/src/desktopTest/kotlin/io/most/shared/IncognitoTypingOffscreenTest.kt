package io.most.shared

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.unit.Density
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.boolean
import kotlin.test.Test
import kotlin.test.assertEquals

@OptIn(ExperimentalComposeUiApi::class, ExperimentalCoroutinesApi::class)
class IncognitoTypingOffscreenTest {
    @Test
    fun switchingPrivacyWithAnExistingDraftDoesNotSendTyping() = runTest {
        val requests = mutableListOf<Boolean>()
        val api = Api(object : CoreClient {
            override val events = MutableSharedFlow<JsonObject>()
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                assertEquals("channel.typing", method)
                assertEquals(17L, params.long("conversation_id"))
                requests += (params.getValue("typing") as JsonPrimitive).boolean
                return JsonNull
            }
        })
        var draft by mutableStateOf("A saved draft")
        var canType by mutableStateOf(false)
        val scene = ImageComposeScene(80, 80, Density(1f), coroutineContext = coroutineContext) {
            TypingSender(api, 17, draft, canType)
        }
        var frameTime = 0L
        fun advanceFrames() {
            repeat(2) {
                Snapshot.sendApplyNotifications()
                runCurrent()
                scene.render(frameTime).close()
                frameTime += 16_000_000L
                runCurrent()
            }
        }

        try {
            advanceFrames()
            canType = true
            advanceFrames()
            assertEquals(emptyList<Boolean>(), requests)
            draft = "An intentional edit"
            advanceFrames()
            assertEquals(listOf(true), requests)
            canType = false
            advanceFrames()
            // The edit precedes the privacy change, but both reach the sender in one frame.
            Snapshot.withMutableSnapshot {
                draft = "Local edit during Incognito"
                canType = true
            }
            advanceFrames()
            assertEquals(listOf(true), requests)
            draft += "!"
            advanceFrames()
            assertEquals(listOf(true, true), requests)
        } finally {
            scene.close()
        }
    }
}
