package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.unit.dp

/** Positions controls from the card measured during the same layout pass. */
internal fun mapChromeTop(viewportHeight: Int, cardHeight: Int, gap: Int, controlHeight: Int): Int =
    viewportHeight - cardHeight - gap - controlHeight

@Composable
internal fun MapBottomChrome(
    modifier: Modifier,
    pickingLocation: Boolean,
    card: @Composable () -> Unit,
    right: @Composable () -> Unit,
    left: @Composable () -> Unit,
    notice: @Composable () -> Unit,
) {
    Layout(listOf(card, right, left, notice), modifier) { slots, constraints ->
        val width = constraints.maxWidth
        val height = constraints.maxHeight
        val loose = constraints.copy(minWidth = 0, minHeight = 0)
        val margin = 12.dp.roundToPx()
        val reserve = 64.dp.roundToPx()
        val cardPlaceable = slots[0].singleOrNull()?.measure(loose.copy(maxHeight = (height - reserve).coerceAtLeast(0)))
        val cardHeight = cardPlaceable?.height ?: 0
        val leftGap = if (cardHeight > 0) margin else (if (pickingLocation) 72.dp else 32.dp).roundToPx()
        fun measure(slot: Int, gap: Int) = slots[slot].singleOrNull()?.measure(
            loose.copy(maxHeight = (height - cardHeight - gap).coerceAtLeast(0)))
        val rightPlaceable = measure(1, margin)
        val leftPlaceable = measure(2, leftGap)
        val noticeGap = leftGap + (leftPlaceable?.height ?: 0) + 8.dp.roundToPx()
        val noticePlaceable = measure(3, noticeGap)
        layout(width, height) {
            cardPlaceable?.placeRelative((width - cardPlaceable.width) / 2, height - cardHeight)
            rightPlaceable?.placeRelative((width - margin - rightPlaceable.width).coerceAtLeast(0),
                mapChromeTop(height, cardHeight, margin, rightPlaceable.height).coerceAtLeast(0))
            leftPlaceable?.placeRelative(margin, mapChromeTop(height, cardHeight, leftGap, leftPlaceable.height).coerceAtLeast(0))
            noticePlaceable?.placeRelative((width - noticePlaceable.width) / 2,
                mapChromeTop(height, cardHeight, noticeGap, noticePlaceable.height).coerceAtLeast(0))
        }
    }
}
