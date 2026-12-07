package io.most.shared

import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.unit.Density
import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/**
 * The Rotary dial pad style (phone.md "Rotary dial"): the drawn phone replaces the keys inside the
 * width at 360 and 412 dp, under the number and the matches, with Message (and Call, for a screen
 * reader) below it. The in-call keypad stays keys.
 */
@OptIn(ExperimentalComposeUiApi::class)
class RotaryDialOffscreenTest {
    @AfterTest
    fun reset() {
        DialPadStyleHook.style.value = DialPadStyle.Keypad
        DialPadStyleHook.liftHintSeen.value = false
    }

    private fun layout(width: Int, height: Int, content: @androidx.compose.runtime.Composable () -> Unit): Map<String, Rect> {
        val seen = mutableMapOf<String, Rect>()
        val scene = ImageComposeScene(width, height, Density(1f)) {
            CompositionLocalProvider(LocalDialPadProbe provides { tag, r -> seen[tag] = r }) { MostTheme { content() } }
        }
        try {
            scene.render(0).close()
            scene.render(1_000_000_000L).close()
        } finally {
            scene.close()
        }
        return seen
    }

    private fun checkPhone(width: Int, height: Int, seen: Map<String, Rect>) {
        val tolerance = 1f
        assertTrue(DialKeys.none { seen.containsKey("key:${it.first}") }, "keys drawn in Rotary style at $width dp")
        val dial = assertNotNull(seen["dial"], "dial at $width dp")
        val handset = assertNotNull(seen["handset"], "handset at $width dp")
        val pad = DialPadSidePadding.toFloat()
        assertTrue(dial.left >= pad - tolerance && dial.right <= width - pad + tolerance, "dial $dial wider than $width dp")
        assertTrue(abs(dial.width - dial.height) <= tolerance, "dial is not round at $width dp")
        assertTrue(handset.bottom <= dial.top + tolerance, "handset overlaps the dial at $width dp")
        assertTrue(handset.left >= -tolerance && handset.right <= width + tolerance, "handset off screen at $width dp")
        val number = assertNotNull(seen["number"], "number at $width dp")
        assertTrue(number.bottom <= handset.top + tolerance, "number not above the phone at $width dp")
        assertNotNull(seen["backspace"], "⌫ at $width dp")
        for (d in RotaryDigits) {
            val hole = assertNotNull(seen["hole:$d"], "hole $d at $width dp")
            assertTrue(hole.left >= dial.left - tolerance && hole.right <= dial.right + tolerance &&
                hole.top >= dial.top - tolerance && hole.bottom <= dial.bottom + tolerance, "hole $d outside the dial at $width dp")
        }
        assertTrue(dial.bottom <= height + tolerance, "dial off screen at $width dp")
    }

    private fun abs(f: Float) = kotlin.math.abs(f)

    @Test
    fun rotaryDialScreenFitsAt360And412WithCallHiddenUnlessTouchExploring() {
        DialPadStyleHook.style.value = DialPadStyle.Rotary
        for (width in listOf(360, 412)) {
            val plain = layout(width, 640) { DialPadPanel("6135550101", onNumber = {}, onCall = { _, _ -> }) }
            checkPhone(width, 640, plain)
            assertNull(plain["call"], "Call shows without a screen reader at $width dp")

            val reader = layout(width, 720) {
                DialPadPanel("6135550101", onNumber = {}, onCall = { _, _ -> }, touchExploration = true)
            }
            checkPhone(width, 720, reader)
            val call = assertNotNull(reader["call"], "Call for TalkBack at $width dp")
            assertTrue(call.top >= reader.getValue("dial").bottom, "Call not below the dial at $width dp")
            assertTrue(call.bottom <= 720 + 1f, "Call off screen at $width dp")
        }
    }

    @Test
    fun rotaryDialSearchKeepsMatchesAndMessageAt360And412() {
        DialPadStyleHook.style.value = DialPadStyle.Rotary
        for (width in listOf(360, 412)) {
            val seen = layout(width, 760) {
                DialSearch("6135550101", onQuery = {}, onMessage = {}, onHide = {}, modifier = Modifier.fillMaxSize())
            }
            checkPhone(width, 760, seen)
            val matches = assertNotNull(seen["matches"], "matches at $width dp")
            assertTrue(matches.bottom <= seen.getValue("handset").top + 1f, "matches not above the phone at $width dp")
            // Text sits beside the number (phone.md "Placing a call"); ⌫ stays on the bottom row.
            val message = assertNotNull(seen["message"], "Message at $width dp")
            assertTrue(message.bottom <= seen.getValue("handset").top + 1f, "Message not on the number row at $width dp")
            val backspace = assertNotNull(seen["backspace"], "⌫ at $width dp")
            assertTrue(backspace.top >= seen.getValue("dial").bottom, "⌫ not below the dial at $width dp")
            assertTrue(backspace.bottom <= 760 + 1f, "⌫ off screen at $width dp")
            assertNull(seen["call"], "Call shows without a screen reader at $width dp")
        }
    }

    @Test
    fun keypadIsTheDefaultAndTheInCallKeypadStaysKeys() {
        assertEquals(DialPadStyle.Keypad, DialPadStyleHook.style.value)
        val keys = layout(360, 640) { DialPadPanel("", onNumber = {}, onCall = { _, _ -> }) }
        assertTrue(DialKeys.all { keys.containsKey("key:${it.first}") }, "keys missing in the default style")
        assertNull(keys["dial"])
        assertNotNull(keys["call"])

        // The in-call keypad (CallScreens.kt) draws DialPadKeys, which ignores the style.
        DialPadStyleHook.style.value = DialPadStyle.Rotary
        val inCall = layout(360, 640) { DialPadKeys(onKey = {}) }
        assertTrue(DialKeys.all { inCall.containsKey("key:${it.first}") }, "in-call keys missing in Rotary style")
        assertFalse(inCall.containsKey("dial"))
    }
}
