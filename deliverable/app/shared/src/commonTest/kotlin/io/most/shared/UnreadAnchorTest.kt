package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

/**
 * The unread divider's position (views.md "Message bubbles"): its top at the top of a reverse-layout
 * viewport, newer rows below, re-planned as rows take their real heights.
 */
class UnreadAnchorTest {
    /** Where row [row]'s top edge lands, measured from the viewport's top, for a list resting at [a]. */
    private fun topOf(row: Int, a: ListAnchor, viewport: Int, heights: List<Int>): Int {
        // Bottom edge of the anchor row sits a.offset below the viewport's bottom.
        var bottom = viewport + a.offset
        for (j in a.index until row) bottom -= heights[j]
        return bottom - heights[row]
    }

    @Test
    fun dividerRowEndsAtTheTop() {
        val heights = listOf(40, 120, 80, 200, 60, 30, 300, 90) // row 5 is the divider
        val a = planDividerAtTop(5, 500, heights::get)
        assertEquals(0, topOf(5, a, 500, heights))
    }

    @Test
    fun restsAtTheNewestWhenEverythingFits() {
        assertEquals(ListAnchor(0, 0), planDividerAtTop(3, 2_000) { 100 })
        assertEquals(ListAnchor(0, 0), planDividerAtTop(0, 800) { 100 })
    }

    /** Pictures and emails below the divider grow after load; planning again keeps the divider on top. */
    @Test
    fun heightsThatChangeAfterLoad() {
        val viewport = 600
        val estimate = 160
        val real = mutableListOf(48, 70, 260, 90, 32, 400, 120) // row 4 is the divider
        // First pass: nothing measured, every row estimated.
        val first = planDividerAtTop(4, viewport) { estimate }
        // The rows in view get measured, and a picture (row 2) then loads taller.
        real[2] = 520
        val measured = HashMap<Int, Int>()
        for (j in 0..4) measured[j] = real[j]
        val settled = planDividerAtTop(4, viewport) { measured[it] ?: estimate }
        assertEquals(0, topOf(4, settled, viewport, real))
        // Without planning again, the first plan leaves the divider pushed off the top.
        kotlin.test.assertTrue(topOf(4, first, viewport, real) < 0)
    }

    @Test
    fun unreadMarkAcrossConversations() {
        fun item(id: Long, conv: Long, ts: Long, mine: Boolean = false) = Item(id = id, conversationId = conv, ts = ts, fromMe = mine)
        val items = listOf(item(1, 7, 100), item(2, 8, 150), item(3, 7, 200), item(4, 8, 250, mine = true), item(5, 8, 300))
        // Two unread in conversation 8 (ids 2 and 5), one in 7 (id 3): the oldest of them is id 2.
        assertEquals(UnreadMark(2, 3), unreadMarkOf(items, mapOf(7L to 1, 8L to 2)))
        assertNull(unreadMarkOf(items, mapOf(7L to 0)))
        assertEquals(true, unreadBeyondPage(items, mapOf(7L to 5)))
    }
}
