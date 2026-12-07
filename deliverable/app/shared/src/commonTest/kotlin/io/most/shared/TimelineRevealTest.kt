package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

// The timeline's swipe-left reveal and inline message sources (views.md "Message bubbles").
class TimelineRevealTest {
    private val berlin = "Europe/Berlin"

    // Tuesday 24 Nov 2026 in Berlin is day 20 781 after 1970-01-01.
    private fun at(dayOffset: Int, h: Int, m: Int) = zoneMillis(20_781L + dayOffset, h, m, berlin)
    private val now = at(0, 15, 0)

    @Test
    fun theRevealFollowsTheFingerLeftOnlyAndStopsAtTheGutter() {
        val max = 200f
        assertEquals(-50f, revealOffset(0f, -50f, max))
        assertEquals(-200f, revealOffset(-150f, -120f, max), "never past the gutter's width")
        assertEquals(0f, revealOffset(-30f, 80f, max), "a drag right only closes it; no swipe right")
        assertEquals(0f, revealOffset(0f, 40f, max))
    }

    @Test
    fun theGutterFadesInWithTheDrag() {
        assertEquals(0f, revealProgress(0f, 200f))
        assertEquals(0.5f, revealProgress(-100f, 200f))
        assertEquals(1f, revealProgress(-260f, 200f))
        assertEquals(0f, revealProgress(-50f, 0f))
    }

    @Test
    fun todayShowsTheClockTimeOtherDaysAddTheDate() {
        assertEquals(RevealTime(null, "9:05"), revealTime(at(0, 9, 5), now, berlin))
        assertEquals(RevealTime("Mon 23 Nov", "23:59"), revealTime(at(-1, 23, 59), now, berlin))
        assertEquals(RevealTime("Wed 31 Dec 2025", "8:00"), revealTime(zoneMillis(20_453L, 8, 0, berlin), now, berlin))
    }

    private fun row(id: Long, channel: Long, network: String = "whatsapp", kind: String = "message") =
        TimelineEntry(type = "item", network = network, item = Item(id, conversationId = channel, kind = kind))

    @Test
    fun mergedRowsUseAnInlineSourceBeforeAnOlderRouteLoads() {
        assertTrue(showTimelineSources(listOf(1, 2), listOf(row(1, 1))))
    }

    @Test
    fun aSingleConversationStillKeepsTheNetworkInTheSwipeReveal() {
        assertFalse(showTimelineSources(listOf(1), listOf(row(1, 1), row(2, 1))))
        assertFalse(showTimelineSources(emptyList(), emptyList()))
    }

    @Test
    fun emailAndChatSourcesBothCountInAMergedView() {
        assertTrue(showTimelineSources(listOf(1), listOf(row(1, 1), row(2, 2, "gmail", kind = "email"))))
    }

    @Test
    fun separateChatsOnTheSameNetworkStillHaveTheirOwnSource() {
        assertTrue(showTimelineSources(emptyList(), listOf(row(1, 1), row(2, 2))))
    }

    @Test
    fun theInlineLabelNamesTheNetworkAndAnAccountWhenGiven() {
        assertEquals("WhatsApp", inlineMessageNetworkLabel("whatsapp", null))
        assertEquals("WhatsApp · Work", inlineMessageNetworkLabel("whatsapp", "Work"))
    }
}
