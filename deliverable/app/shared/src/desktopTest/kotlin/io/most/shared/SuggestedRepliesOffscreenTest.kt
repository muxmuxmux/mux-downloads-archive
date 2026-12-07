package io.most.shared

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.pointer.PointerButtons
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.PointerType
import androidx.compose.ui.unit.Density
import java.nio.file.Files
import java.nio.file.Path
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.put
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/** Actual component, offscreen Skia canvas and synthetic pointer events; never creates a window. */
@OptIn(ExperimentalComposeUiApi::class, ExperimentalCoroutinesApi::class)
class SuggestedRepliesOffscreenTest {
    @Test
    fun tapSendsAndLongPressDeliberatelyEdits() = runTest {
        System.setProperty("java.awt.headless", "true")
        var picked: String? = null
        val sends = mutableListOf<String>()
        val calls = mutableListOf<String>()
        val client = object : CoreClient {
            override val events: SharedFlow<JsonObject> = MutableSharedFlow()
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                calls += method
                assertEquals("replies.suggest", method)
                return buildJsonObject { put("suggestions", buildJsonArray {
                    add(buildJsonObject { put("text", "Okay!") })
                    add(buildJsonObject { put("text", "Hidden fictional option"); put("hidden", true) })
                    add(buildJsonObject { put("text", "Thanks") })
                }) }
            }
        }
        val api = Api(client)
        var renderedChoices = emptyList<String>()
        val scene = ImageComposeScene(width = 400, height = 80, density = Density(1f), coroutineContext = coroutineContext) {
            MaterialTheme {
                val chips = rememberReplySuggestions(api, 7, 1, true)
                renderedChoices = chips.map { it.text }
                SuggestedReplyChips(chips, onPick = { picked = it }, onSend = { sends += it })
            }
        }
        try {
            scene.render(0).close()
            runCurrent()
            val image = scene.render(16_000_000L)
            assertEquals(listOf("replies.suggest"), calls, "actual composer query path uses the fictional core")
            assertEquals(listOf("Okay!", "Thanks"), renderedChoices, "hidden candidates cannot reach the rendered row")
            val png = image.encodeToData()!!.bytes
            image.close()
            val artifact = Path.of(System.getProperty("java.io.tmpdir"), "mux-suggested-replies-offscreen.png")
            Files.write(artifact, png)
            assertTrue(png.size > 500, "actual chip row rendered into PNG")
            scene.sendPointerEvent(PointerEventType.Press, Offset(28f, 18f), timeMillis = 20,
                type = PointerType.Mouse, buttons = PointerButtons(isPrimaryPressed = true))
            scene.sendPointerEvent(PointerEventType.Release, Offset(28f, 18f), timeMillis = 40,
                type = PointerType.Mouse, buttons = PointerButtons())
            runCurrent()
            assertEquals(null, picked, "tap must not silently replace a custom draft")
            assertEquals(listOf("Okay!"), sends, "tap invokes the explicit send callback")
            sends.clear()
            picked = null
            scene.sendPointerEvent(PointerEventType.Press, Offset(28f, 18f), timeMillis = 100,
                type = PointerType.Mouse, buttons = PointerButtons(isPrimaryPressed = true))
            advanceTimeBy(700)
            runCurrent()
            scene.sendPointerEvent(PointerEventType.Release, Offset(28f, 18f), timeMillis = 850,
                type = PointerType.Mouse, buttons = PointerButtons())
            runCurrent()
            assertTrue(sends.isEmpty(), "long press must not send")
            assertEquals("Okay!", picked, "long press deliberately edits the suggested text")
        } finally { scene.close() }
    }

    @Test
    fun composerGuardsKeepDraftAndRouteExact() {
        val settings = ReplySettings(learned = true, chats = true)
        val conv = Conversation(id = 7, accountId = "fictional", network = "whatsapp", kind = "dm", title = "Alice")
        val incoming = listOf(Item(id = 1, conversationId = 7, summary = "Are you free?"))
        assertTrue(replyChipsShown(settings, conv, incoming, "", false, false))
        assertEquals(false, replyChipsShown(settings, conv, incoming, "My draft", false, false))
        assertEquals(false, replyChipsShown(settings, conv, incoming, "", true, false))
        assertEquals(false, replyChipsShown(settings, conv, incoming, "", false, true))
        val target = ReplyTarget.Existing(PersonChannel(id = 8, accountId = "fictional-other", network = "signal", kind = "dm"))
        assertEquals(null, replyChipsTarget(settings, target, incoming, "", false, false), "another route's message cannot expose chips")
    }
    @Test
    fun actualTapTraversesValidatedNormalRpcExactlyOnce() = runTest {
        System.setProperty("java.awt.headless", "true")
        val channel = PersonChannel(7, accountId = "telegram:fictional", network = "telegram", kind = "dm")
        val turn = Item(11, conversationId = 7, accountId = channel.accountId, nativeId = "fictional-source", summary = "Would you like tea?")
        val activation = ReplyChipActivation(channel, "work", turn.id, turn.replyTurnHash())
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val client = object : CoreClient {
            override val events: SharedFlow<JsonObject> = MutableSharedFlow()
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                calls += method to params
                return when (method) {
                    "accounts.list" -> MostJson.encodeToJsonElement(listOf(Account(channel.accountId, network = channel.network)))
                    "conversation.get" -> MostJson.encodeToJsonElement(Conversation(7, accountId = channel.accountId, network = channel.network, kind = "dm"))
                    "channel.items" -> MostJson.encodeToJsonElement(listOf(turn))
                    "channel.features" -> MostJson.encodeToJsonElement(ChatFeatures(chat = true, send = true))
                    "channel.send" -> MostJson.encodeToJsonElement(Item(12, conversationId = 7, summary = "Okay!", fromMe = true))
                    else -> error("Unexpected fictional call: $method")
                }
            }
        }
        val api = Api(client)
        var accepted = 0
        var failure: String? = null
        val scene = ImageComposeScene(width = 400, height = 80, density = Density(1f), coroutineContext = coroutineContext) {
            MaterialTheme {
                SendableReplyChips(api, listOf(ReplySuggestion("Okay!")), activation, { true }, {},
                    { conv, text -> api.sendMessage(conv, text) }, { accepted++ }, { failure = it })
            }
        }
        try {
            scene.render(0).close(); runCurrent(); scene.render(16_000_000L).close()
            assertTrue(calls.isEmpty(), "rendering/recomposition sends nothing")
            repeat(2) { index ->
                scene.sendPointerEvent(PointerEventType.Press, Offset(28f, 18f), timeMillis = 20L + index * 40,
                    type = PointerType.Mouse, buttons = PointerButtons(isPrimaryPressed = true))
                scene.sendPointerEvent(PointerEventType.Release, Offset(28f, 18f), timeMillis = 40L + index * 40,
                    type = PointerType.Mouse, buttons = PointerButtons())
            }
            runCurrent(); scene.render(100_000_000L).close(); runCurrent()
            val sends = calls.filter { it.first == "channel.send" }
            assertEquals(1, sends.size, "repeated pointer taps invoke one normal send")
            assertEquals(buildJsonObject { put("conversation_id", 7); put("text", "Okay!") }, sends.single().second)
            assertEquals(1, accepted); assertEquals(null, failure)
        } finally { scene.close() }
    }

}
