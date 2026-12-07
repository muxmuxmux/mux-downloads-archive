package io.most.shared

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

/** The header's quiet mark of the active network filter: the network's glyph, or nothing for All. */
@Composable
fun TimelineFilterMark(active: List<String>) {
    val n = active.singleOrNull() ?: return
    Box(Modifier.padding(start = 6.dp)) { NetworkIcon(n, 14) }
}
