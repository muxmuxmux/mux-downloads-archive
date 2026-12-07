package io.most.shared

import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.pointer.PointerButtons
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.PointerType
import androidx.compose.ui.unit.Density
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.long
import kotlinx.serialization.json.jsonPrimitive
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse

@OptIn(ExperimentalComposeUiApi::class, ExperimentalCoroutinesApi::class)
class LocalSendVerificationOffscreenTest {
    @Test
    fun tappingVerifyShowsTheSheetWhileCoreIsStillChecking() = runTest {
        val reply = CompletableDeferred<JsonObject>()
        val calls = mutableListOf<JsonObject>()
        val api = Api(object : CoreClient {
            override val events = MutableSharedFlow<JsonObject>()
            override suspend fun call(method: String, params: JsonObject): JsonObject {
                assertEquals("localsend.compare_device", method)
                calls += params
                return reply.await()
            }
        })
        var destination by mutableStateOf<Screen.LocalSendVerification?>(null)
        val scene = ImageComposeScene(360, 380, Density(1f), coroutineContext = coroutineContext) {
            MaterialTheme {
                val sheet = destination
                if (sheet == null) LocalSendVerificationAction {
                    destination = Screen.LocalSendVerification(7, EverythingProfileId)
                } else LocalSendVerificationSheet(api, sheet.conversationId, sheet.profileId) { destination = null }
            }
        }
        var time = 0L
        fun render(): ByteArray {
            val image = scene.render(time * 1_000_000)
            val bytes = image.encodeToData()!!.use { it.bytes }
            image.close()
            time += 16
            runCurrent()
            return bytes
        }
        try {
            render()
            val entry = render()
            val target = Offset(64f, 25f)
            scene.sendPointerEvent(PointerEventType.Press, target, timeMillis = time, type = PointerType.Mouse,
                buttons = PointerButtons(isPrimaryPressed = true))
            scene.sendPointerEvent(PointerEventType.Release, target, timeMillis = time + 12,
                type = PointerType.Mouse, buttons = PointerButtons())
            time += 16
            runCurrent()
            render()
            val checking = render()

            assertEquals(Screen.LocalSendVerification(7, EverythingProfileId), destination)
            assertEquals(7L, calls.single().getValue("conversation_id").jsonPrimitive.long)
            assertEquals(EverythingProfileId, calls.single().getValue("profile_id").jsonPrimitive.content)
            assertFalse(reply.isCompleted)
            assertFalse(entry.contentEquals(checking), "the verification sheet should already be rendered")
        } finally {
            scene.close()
        }
    }
}
