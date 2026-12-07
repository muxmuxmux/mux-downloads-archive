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
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonObject
import kotlin.test.Test
import kotlin.test.assertEquals

@OptIn(ExperimentalComposeUiApi::class, ExperimentalCoroutinesApi::class)
class NearbyPinStripOffscreenTest {
    @Test
    fun nearbyTileGoesAfterStoriesAndOpensTheExactDestination() = runTest {
        val api = Api(object : CoreClient {
            override val events = MutableSharedFlow<JsonObject>()
            override suspend fun call(method: String, params: JsonObject): Nothing = error("Unexpected call: $method")
        })
        val pin = Thread("person:1", title = "Alice", conversationIds = listOf(10))
        val story = GraphStoryPerson(person = GraphPerson(2, "Bob"), networks = listOf("telegram"), unseenTs = 1)
        val endpoint = NearbyEndpoint("bitchat", "bitchat:fixture", "peer", "Chris")
        val alreadyPinned = endpoint.copy(id = "other", label = "Alice", conversationId = 10)
        var pins by mutableStateOf(listOf(pin))
        var stories by mutableStateOf(listOf(story))
        var endpoints by mutableStateOf(listOf(alreadyPinned, endpoint))
        val opened = mutableListOf<String>()
        val scene = ImageComposeScene(325, 120, Density(1f), coroutineContext = coroutineContext) {
            MaterialTheme {
                PinStrip(pins, api, { opened += it.id }, selecting = false, isSelected = { false },
                    onToggle = {}, stories = stories, onOpenStory = { entry, _ -> opened += "story:${entry.person.id}" },
                    endpoints = endpoints, onOpenEndpoint = { opened += it.key }, menu = { _, _ -> })
            }
        }
        var time = 0L
        fun frame() {
            scene.render(time * 1_000_000L).close()
            time += 16
            runCurrent()
        }
        fun tap(x: Float) {
            val point = Offset(x, 30f)
            scene.sendPointerEvent(PointerEventType.Press, point, timeMillis = time, type = PointerType.Mouse,
                buttons = PointerButtons(isPrimaryPressed = true))
            scene.sendPointerEvent(PointerEventType.Release, point, timeMillis = time + 12, type = PointerType.Mouse,
                buttons = PointerButtons())
            time += 16
            runCurrent()
        }
        try {
            frame()
            frame()
            assertEquals(emptyList(), opened)
            tap(38f)
            tap(110f)
            tap(182f)
            assertEquals(listOf(pin.id, "story:2", endpoint.key), opened)

            pins = emptyList()
            stories = emptyList()
            endpoints = listOf(endpoint)
            frame()
            tap(38f)
            assertEquals(listOf(pin.id, "story:2", endpoint.key, endpoint.key), opened)

            endpoints = emptyList()
            frame()
            tap(38f)
            assertEquals(4, opened.size)
        } finally {
            scene.close()
        }
    }
}
