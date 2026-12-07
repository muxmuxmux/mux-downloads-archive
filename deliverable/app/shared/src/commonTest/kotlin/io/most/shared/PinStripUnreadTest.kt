package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

class PinStripUnreadTest {
    private val pins = ('a'..'e').mapIndexed { i, c -> c.toString() to i }.toMap()

    private fun edges(
        unread: Set<String>,
        visible: List<VisiblePin>,
        start: Int = 0,
        end: Int = 160,
        back: Boolean = true,
        forward: Boolean = true,
        widths: Map<String, Int> = emptyMap(),
    ) = pinUnreadEdges(pins, unread, visible, start, end, 52, 2, widths, 19, back, forward)

    @Test
    fun unreadOnBothSidesOfTheVisiblePins() {
        val visible = listOf(VisiblePin("b", 0, 72), VisiblePin("c", 72, 72), VisiblePin("d", 144, 72))
        assertEquals(PinUnreadEdges(start = true, end = true), edges(setOf("a", "e"), visible))
        assertEquals(PinUnreadEdges(), edges(setOf("b", "c"), visible))
    }

    @Test
    fun clippedBadgeCountsUntilItsFullWidthIsVisible() {
        val visible = listOf(VisiblePin("b", -40, 72), VisiblePin("c", 32, 72), VisiblePin("d", 104, 72))
        // B's badge ends at 24, but its measured width puts the first digits outside the viewport.
        assertEquals(PinUnreadEdges(start = true, end = true), edges(setOf("b", "d"), visible, widths = mapOf("b" to 30)))
        assertEquals(PinUnreadEdges(end = true), edges(setOf("b", "d"), visible))
        assertEquals(PinUnreadEdges(), edges(setOf("d"), visible, end = 168))
    }

    @Test
    fun usesStableKeysAndTheActualPaddedViewport() {
        val visible = listOf(VisiblePin("previously-pinned", -72, 72), VisiblePin("a", 0, 72), VisiblePin("b", 72, 72))
        assertEquals(PinUnreadEdges(end = true), edges(setOf("a", "d"), visible, start = -2, back = false))
        assertEquals(PinUnreadEdges(), edges(setOf("a", "d"), emptyList()))
        assertEquals(PinUnreadEdges(), edges(setOf("a", "d"), visible, back = false, forward = false))
    }

    @Test
    fun unreadPinHintStaysVisibleWhenOnlyStoriesAreOnScreen() {
        val positions = pinStripPositions(listOf("person:1", "person:2"), listOf(1, 3))
        assertEquals(listOf("person:1", "person:2", "story:1", "story:3"), positions.keys.toList())
        val visible = listOf(VisiblePin("story:1", 0, 72), VisiblePin("story:3", 72, 72))
        assertEquals(PinUnreadEdges(start = true), pinUnreadEdges(positions, setOf("person:1"), visible,
            0, 160, 52, 2, emptyMap(), 19, canScrollBack = true, canScrollForward = false))
        assertEquals(PinUnreadEdges(), pinUnreadEdges(positions, emptySet(), visible,
            0, 160, 52, 2, emptyMap(), 19, canScrollBack = true, canScrollForward = false))
    }

    @Test
    fun unreadPinHintStaysVisibleWhenOnlyNearbyEndpointsAreOnScreen() {
        val positions = pinStripPositions(listOf("person:1"), listOf(2), listOf("nearby:peer"))
        assertEquals(PinUnreadEdges(start = true), pinUnreadEdges(positions, setOf("person:1"),
            listOf(VisiblePin("nearby:peer", 0, 72)), 0, 160, 52, 2, emptyMap(), 19,
            canScrollBack = true, canScrollForward = false))
    }
}
