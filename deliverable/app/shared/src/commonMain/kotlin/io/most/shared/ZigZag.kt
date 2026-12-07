package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlin.math.roundToInt

/**
 * Packs items of [widths] into rows for the Connect chips' zig-zag (views.md "Connect"): at most
 * [maxPerRow] to a row, and fewer when the next one would not fit in [maxWidth] with [gap] between
 * them. Each row holds at least one item. Returns the item indices of each row.
 */
fun waveRows(widths: List<Int>, maxWidth: Int, gap: Int, maxPerRow: Int): List<List<Int>> {
    val rows = mutableListOf<MutableList<Int>>()
    var used = 0
    for ((i, w) in widths.withIndex()) {
        val row = rows.lastOrNull()
        if (row != null && row.size < maxPerRow && used + gap + w <= maxWidth) {
            row += i
            used += gap + w
        } else {
            rows += mutableListOf(i)
            used = w
        }
    }
    return rows
}

/** Where row [row] of [rows] sits across the width: left, centre, right, centre, left… (0 to 1). */
fun waveBias(row: Int, rows: Int): Float = if (rows <= 1) 0.5f else when (row % 4) {
    0 -> 0f
    1, 3 -> 0.5f
    else -> 1f
}

/**
 * Lays its children out in rows of at most [maxPerRow] that zig-zag down the width (views.md
 * "Connect"), [gap] apart in a row and [rowGap] between rows.
 */
@Composable
fun ZigZagRows(
    modifier: Modifier = Modifier,
    maxPerRow: Int = 3,
    gap: Dp = 8.dp,
    rowGap: Dp = 8.dp,
    content: @Composable () -> Unit,
) {
    Layout(content, modifier) { measurables, constraints ->
        val loose = constraints.copy(minWidth = 0, minHeight = 0)
        val placeables = measurables.map { it.measure(loose) }
        val g = gap.roundToPx()
        val rg = rowGap.roundToPx()
        val limit = if (constraints.hasBoundedWidth) constraints.maxWidth else Int.MAX_VALUE
        val rows = waveRows(placeables.map { it.width }, limit, g, maxPerRow)
        val rowWidths = rows.map { r -> r.sumOf { placeables[it].width } + g * (r.size - 1) }
        val rowHeights = rows.map { r -> r.maxOf { placeables[it].height } }
        val width = if (constraints.hasBoundedWidth) constraints.maxWidth else (rowWidths.maxOrNull() ?: 0)
        val height = (rowHeights.sum() + rg * (rows.size - 1).coerceAtLeast(0)).coerceIn(constraints.minHeight, constraints.maxHeight)
        layout(width, height) {
            var y = 0
            for ((ri, r) in rows.withIndex()) {
                var x = ((width - rowWidths[ri]).coerceAtLeast(0) * waveBias(ri, rows.size)).roundToInt()
                for (i in r) {
                    val p = placeables[i]
                    p.placeRelative(x, y + (rowHeights[ri] - p.height) / 2)
                    x += p.width + g
                }
                y += rowHeights[ri] + rg
            }
        }
    }
}

/** Whether the system's animations are turned off (reduced motion), so entrances skip their motion. */
@Composable
expect fun rememberReducedMotion(): Boolean
