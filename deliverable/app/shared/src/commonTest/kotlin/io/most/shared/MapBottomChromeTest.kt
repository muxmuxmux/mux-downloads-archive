package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

class MapBottomChromeTest {
    @Test
    fun directContactSwitchKeepsBothControlsAboveTheNewlyMeasuredCard() {
        val viewport = 340
        val gap = 12
        val rightHeight = 140
        val leftHeight = 48
        // A is still open when B replaces it. Each pass places from its own measurement.
        for (cardHeight in listOf(120, 174, 148)) {
            val cardTop = viewport - cardHeight
            assertEquals(cardTop - gap, mapChromeTop(viewport, cardHeight, gap, rightHeight) + rightHeight)
            assertEquals(cardTop - gap, mapChromeTop(viewport, cardHeight, gap, leftHeight) + leftHeight)
        }
    }
}
