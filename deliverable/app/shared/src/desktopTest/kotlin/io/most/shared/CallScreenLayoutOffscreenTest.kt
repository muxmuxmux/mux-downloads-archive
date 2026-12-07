package io.most.shared

import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.unit.Density
import kotlin.test.Test
import kotlin.test.assertTrue

/**
 * The call screens fit phones from 360 dp wide, with large text too (phone.md "In-call screen"):
 * every button on screen and at least 48 dp, none overlapping, and End below the scrolling middle.
 */
@OptIn(ExperimentalComposeUiApi::class)
class CallScreenLayoutOffscreenTest {
    private val noop = object : InCallActions {
        override fun answer(id: String) {}
        override fun decline(id: String) {}
        override fun end(id: String) {}
        override fun hold(id: String, on: Boolean) {}
        override fun mute(on: Boolean) {}
        override fun route(id: String) {}
        override fun dtmf(key: Char) {}
        override fun addCall() {}
        override fun merge() {}
        override fun swap() {}
        override fun split(childId: String) {}
        override fun holdAndAnswer(waitingId: String) {}
        override fun endAndAnswer(waitingId: String) {}
        override fun message(number: String) {}
        override fun contactInfo(number: String) {}
    }

    private val routes = CallAudio(
        listOf(
            AudioRouteOption("ear", AudioRouteKind.Earpiece, "Phone"),
            AudioRouteOption("spk", AudioRouteKind.Speaker, "Speaker"),
            AudioRouteOption("bt:1", AudioRouteKind.Bluetooth, "Example Buds"),
        ),
        "bt:1",
    )
    private val alice = CallUi("1", "Alice Example-Longname", "+16135550101", CallPhase.Active, connectedAt = 0, sim = "Work")

    private fun layout(width: Int, height: Int, fontScale: Float, content: @androidx.compose.runtime.Composable () -> Unit): Map<String, Rect> {
        val seen = mutableMapOf<String, Rect>()
        val scene = ImageComposeScene(width, height, Density(1f, fontScale)) {
            CompositionLocalProvider(LocalCallLayoutProbe provides { tag, r -> seen[tag] = r }) { MostTheme { content() } }
        }
        try {
            scene.render(0).close()
            scene.render(1_000_000_000L).close()
        } finally {
            scene.close()
        }
        return seen
    }

    private fun overlap(a: Rect, b: Rect) = a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom

    private fun checkInCall(width: Int, height: Int, fontScale: Float, ui: InCallUi, wholeGridVisible: Boolean) {
        val seen = layout(width, height, fontScale) { InCallScreen(ui, noop, nowMs = { 42_000 }) }
        val where = "${width}x$height at font ${fontScale}x"
        val end = seen.getValue("end")
        val middle = seen.getValue("middle")
        // The middle scrolls; End stays below it and on screen.
        val buttons = seen.filterKeys { it.startsWith("button:") }
        assertTrue(buttons.size == callButtons(ui).size, "$where: buttons ${buttons.keys}")
        assertTrue(end.bottom <= height && end.top >= middle.bottom - 0.5f, "$where: End $end overlaps the middle $middle")
        assertTrue(end.width >= 48 && end.height >= 48, "$where: End $end is too small")
        for ((tag, r) in buttons + mapOf("avatar" to seen.getValue("avatar"), "name" to seen.getValue("name"))) {
            assertTrue(r.left >= 0f && r.right <= width, "$where: $tag $r leaves the screen")
        }
        for ((tag, r) in buttons) assertTrue(r.width >= 48 && r.height >= 48, "$where: $tag $r is under 48 dp")
        val list = buttons.entries.toList()
        for (i in list.indices) for (j in i + 1 until list.size) {
            assertTrue(!overlap(list[i].value, list[j].value), "$where: ${list[i].key} overlaps ${list[j].key}")
        }
        if (wholeGridVisible) for ((tag, r) in buttons) assertTrue(r.bottom <= middle.bottom, "$where: $tag $r is below the fold $middle")
    }

    @Test
    fun inCallFitsAt360And412() {
        val full = InCallUi(primary = alice, muted = true, audio = routes, speakerReturnTo = "bt:1")
        checkInCall(412, 892, 1f, full, wholeGridVisible = true)
        checkInCall(360, 780, 1f, full, wholeGridVisible = true)
        checkInCall(360, 640, 1.3f, full, wholeGridVisible = false)
        checkInCall(412, 892, 1.3f, full, wholeGridVisible = false)
    }

    @Test
    fun twoCallsAndWaitingFit() {
        val held = alice.copy(id = "2", name = "Bob Example", phase = CallPhase.Holding)
        checkInCall(360, 780, 1f, InCallUi(primary = alice, secondary = held, audio = routes, canSwap = true, canMerge = true),
            wholeGridVisible = false)
        checkInCall(360, 640, 1.3f, InCallUi(primary = alice, secondary = held.copy(phase = CallPhase.Ringing), audio = routes),
            wholeGridVisible = false)
    }

    @Test
    fun ringingFitsWithBothButtonsApart() {
        for ((w, h, f) in listOf(Triple(360, 640, 1.3f), Triple(360, 780, 1f), Triple(412, 892, 1f))) {
            val seen = layout(w, h, f) {
                RingingScreen("Alice Example-Longname", "WhatsApp video call · Work", "whatsapp",
                    answerLabel = "Answer in WhatsApp", onAnswer = {}, onDecline = {})
            }
            val answer = seen.getValue("answer")
            val decline = seen.getValue("decline")
            for (r in listOf(answer, decline)) {
                assertTrue(r.left >= 0 && r.right <= w && r.bottom <= h, "${w}x$h: $r leaves the screen")
                assertTrue(r.width >= 48 && r.height >= 48, "${w}x$h: $r is under 48 dp")
            }
            assertTrue(!overlap(answer, decline), "${w}x$h: Answer $answer overlaps Decline $decline")
            assertTrue(decline.right < answer.left, "${w}x$h: Decline is not left of Answer")
        }
    }
}
