package io.most.shared

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.pointer.PointerButtons
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.PointerType
import androidx.compose.ui.unit.Density
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonObject
import kotlin.test.Test
import kotlin.test.assertEquals

/** A pinned person's pin opens the chat, even on the story ring and preview (views.md "Pinning"). */
@OptIn(ExperimentalComposeUiApi::class, ExperimentalCoroutinesApi::class)
class PinnedStoryOpensChatOffscreenTest {
    @Test
    fun tappingAPinnedPersonWithAStoryOpensTheChat() = runTest {
        val api = Api(object : CoreClient {
            override val events = MutableSharedFlow<JsonObject>()
            override suspend fun call(method: String, params: JsonObject): Nothing = error("Unexpected call: $method")
        })
        val pin = Thread("person:1", kind = "person", title = "Alice", personId = 1)
        val story = GraphStoryPerson(GraphPerson(1, "Alice"), listOf("whatsapp"), unseenTs = 5,
            preview = GraphStoryPreview(key = "wa:1", text = "Beach day", ts = 5, network = "whatsapp"))
        val opened = mutableListOf<String>()
        val scene = ImageComposeScene(200, 120, Density(1f), coroutineContext = coroutineContext) {
            MaterialTheme {
                PinStrip(listOf(pin), api, { opened += it.id }, selecting = false, isSelected = { false },
                    onToggle = {}, stories = listOf(story), onOpenStory = { entry, _ -> opened += "story:${entry.person.id}" },
                    menu = { _, _ -> })
            }
        }
        var time = 0L
        fun tap(x: Float, y: Float) {
            val point = Offset(x, y)
            scene.sendPointerEvent(PointerEventType.Press, point, timeMillis = time, type = PointerType.Mouse,
                buttons = PointerButtons(isPrimaryPressed = true))
            scene.sendPointerEvent(PointerEventType.Release, point, timeMillis = time + 12, type = PointerType.Mouse,
                buttons = PointerButtons())
            time += 16
            runCurrent()
        }
        try {
            scene.render(0).close()
            scene.render(16_000_000L).close()
            runCurrent()
            tap(38f, 34f) // the ringed avatar
            tap(38f, 86f) // the story preview line
            assertEquals(listOf(pin.id, pin.id), opened)
        } finally {
            scene.close()
        }
    }
}
