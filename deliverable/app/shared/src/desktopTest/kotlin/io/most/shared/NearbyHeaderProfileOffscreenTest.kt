package io.most.shared

import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.pointer.PointerButtons
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.PointerType
import androidx.compose.ui.unit.Density
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse

@OptIn(ExperimentalComposeUiApi::class, ExperimentalCoroutinesApi::class)
class NearbyHeaderProfileOffscreenTest {
    @Test
    fun tappingADeviceHeaderPushesExactlyOnePersonProfile() = runTest {
        for ((network, title, personId) in listOf(
            Triple("kdeconnect", "Example Laptop", 9L),
            Triple("localsend", "Example Desktop", 2L),
        )) {
            val channel = Conversation(7, network = network, kind = "dm", title = title)
            val chat = Screen.Channel(channel.id, channel.title)
            val stack = BackStack(chat)
            val scene = ImageComposeScene(360, 100, Density(1f), coroutineContext = coroutineContext) {
                MaterialTheme {
                    ChannelProfileTitle(channel.channelProfilePerson(personId), { stack.push(Screen.Profile(it)) }) {
                        Text(channel.title)
                    }
                }
            }
            try {
                scene.render(0).close()
                runCurrent()
                scene.render(16_000_000).close()
                val target = Offset(24f, 10f)
                scene.sendPointerEvent(PointerEventType.Press, target, timeMillis = 20, type = PointerType.Mouse,
                    buttons = PointerButtons(isPrimaryPressed = true))
                scene.sendPointerEvent(PointerEventType.Release, target, timeMillis = 32, type = PointerType.Mouse,
                    buttons = PointerButtons())
                runCurrent()
                scene.render(48_000_000).close()
                assertFalse(channel.hasThreadProfile())
                assertEquals(listOf(chat, Screen.Profile(personId)), stack.screens)
            } finally {
                scene.close()
            }
        }
    }
}
