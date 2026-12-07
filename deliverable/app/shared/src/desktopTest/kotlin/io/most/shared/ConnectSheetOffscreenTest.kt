package io.most.shared

import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.unit.Density
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertTrue

/**
 * A scan's result sheet floats over Connect (views.md "Connect", "Scanning"): when it appears, the
 * camera, the code card and the chips keep exactly their size and place, and the camera keeps
 * delivering codes underneath.
 */
@OptIn(ExperimentalComposeUiApi::class, ExperimentalCoroutinesApi::class)
class ConnectSheetOffscreenTest {
    @Test
    fun resultSheetOverlaysWithoutMovingTheCodeOrCamera() = runTest {
        val calls = mutableListOf<String>()
        val api = Api(object : CoreClient {
            override val events = MutableSharedFlow<JsonObject>()
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                calls += method
                return when (method) {
                    "connect.self" -> buildJsonObject {
                        put("name", "Alice Example")
                        put("phones", JsonArray(listOf(JsonPrimitive("+16135550101"))))
                        put("emails", JsonArray(listOf(JsonPrimitive("alice@example.com"))))
                    }
                    "connect.match" -> buildJsonObject { put("persons", JsonArray(emptyList())) }
                    "chat.capabilities" -> JsonArray(emptyList())
                    else -> JsonObject(emptyMap())
                }
            }
        })
        var deliver: ((String) -> Unit)? = null
        val seen = mutableMapOf<String, Rect>()
        val scene = ImageComposeScene(400, 860, Density(1f), coroutineContext = coroutineContext) {
            CompositionLocalProvider(
                LocalConnectLayoutProbe provides { tag, r -> seen[tag] = r },
                LocalConnectScanner provides { modifier, onCode, _, _ ->
                    deliver = onCode
                    androidx.compose.foundation.layout.Box(modifier)
                },
            ) {
                MostTheme { ConnectScreen(api, onBack = {}, onOpenConversation = { _, _ -> }, onOpenPerson = {}) }
            }
        }
        var time = 0L
        fun frames(n: Int) = repeat(n) {
            scene.render(time * 1_000_000L).close()
            time += 16
            runCurrent()
        }
        try {
            frames(30)
            val camera = assertNotNull(seen["camera"], "camera not laid out: ${seen.keys}")
            val code = assertNotNull(seen["code"], "code not laid out: ${seen.keys}, calls $calls")
            val chips = assertNotNull(seen["chips"], "chips not laid out: ${seen.keys}")
            assertTrue("sheet" !in seen, "a sheet before any scan")

            // An unrecognised link: no person, so the result sheet opens over the screen.
            assertNotNull(deliver)("https://example.com/menu")
            frames(60)
            assertNotNull(seen["sheet"], "no result sheet: ${seen.keys}")
            assertEquals(camera, seen["camera"], "the camera moved")
            assertEquals(code, seen["code"], "the code card moved or resized")
            assertEquals(chips, seen["chips"], "the chips moved")

            // The camera keeps scanning underneath: another code replaces the sheet's, the same one is ignored.
            val matches = calls.count { it == "connect.match" }
            deliver!!("https://example.com/menu")
            frames(10)
            assertEquals(matches, calls.count { it == "connect.match" }, "the same code was read again")
            deliver!!("https://example.com/other")
            frames(10)
            assertEquals(matches + 1, calls.count { it == "connect.match" }, "a new code was not read")
            assertEquals(code, seen["code"], "the code card moved after a second scan")
        } finally {
            scene.close()
        }
    }
}
