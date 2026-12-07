package io.most.shared

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.InternalComposeUiApi
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEvent
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.pointer.PointerButtons
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.PointerType
import androidx.compose.ui.unit.Density
import java.awt.Canvas
import java.awt.event.KeyEvent as AwtKeyEvent
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withContext
import kotlinx.coroutines.yield
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

@OptIn(ExperimentalComposeUiApi::class, InternalComposeUiApi::class, ExperimentalCoroutinesApi::class)
class EmojiPickerOffscreenTest {
    @Test
    fun searchAcceptsKeyboardInputAndPicksTheExactReactionInAShortWindow() = runTest {
        assertTrue(bundledEmojiCatalog.choices.isNotEmpty())
        val api = Api(EmojiPreferenceFixture())
        val picked = mutableListOf<String>()
        val scene = ImageComposeScene(width = 280, height = 144, density = Density(1f),
            coroutineContext = coroutineContext) {
            MaterialTheme { EmojiGrid(api, listOf("🎉", "+1"), onPick = { picked += it.value }) }
        }
        var timeMs = 0L
        suspend fun frames() {
            repeat(12) {
                scene.render(timeMs * 1_000_000).close()
                withContext(Dispatchers.Default) { yield() }
                advanceTimeBy(16)
                runCurrent()
                timeMs += 16
            }
        }
        fun tap(x: Float, y: Float) {
            scene.sendPointerEvent(PointerEventType.Press, Offset(x, y), timeMillis = timeMs,
                type = PointerType.Mouse, buttons = PointerButtons(isPrimaryPressed = true))
            scene.sendPointerEvent(PointerEventType.Release, Offset(x, y), timeMillis = timeMs + 1,
                type = PointerType.Mouse, buttons = PointerButtons())
        }
        try {
            frames()
            tap(258f, 21f)
            frames()
            val keyboard = Canvas()
            "thumbs up".forEach { character ->
                val typed = AwtKeyEvent(keyboard, AwtKeyEvent.KEY_TYPED, timeMs, 0, AwtKeyEvent.VK_UNDEFINED, character)
                assertTrue(scene.sendKeyEvent(KeyEvent(Key.Unknown, KeyEventType.Unknown, character.code, nativeEvent = typed)))
            }
            frames()
            // Search rearranges the second allowed entry into the first visible result.
            tap(23f, 88f)
            runCurrent()
            assertEquals(listOf("+1"), picked)
        } finally {
            scene.close()
        }
    }
}
