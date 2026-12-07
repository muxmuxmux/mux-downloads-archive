package io.most.shared

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.size
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

internal val DesktopExpandedRailWidth = 176.dp
internal val DesktopMinimumInboxWidth = 200.dp

// The former icon rail was 56 dp and visible labels reached full opacity at 120 dp.
internal fun desktopRailExpanded(savedWidth: Float): Boolean = savedWidth >= (56f + 120f) / 2

internal fun desktopRailWidth(expanded: Boolean): Dp = if (expanded) DesktopExpandedRailWidth else RailWidth

@Composable
internal fun rememberDesktopRail(): MutableState<Float> =
    rememberSaveable { mutableStateOf(DesktopExpandedRailWidth.value) }

@Composable
internal fun DesktopRailToggle(expanded: Boolean, onToggle: () -> Unit) {
    val label = if (expanded) "Collapse sidebar" else "Expand sidebar"
    Box(Modifier.fillMaxWidth().height(44.dp), contentAlignment = if (expanded) Alignment.CenterEnd else Alignment.Center) {
        IconButton(onClick = onToggle) {
            Icon(
                SettingsGlyphs.Chevron, contentDescription = label, modifier = Modifier.size(22.dp).rotate(if (expanded) 180f else 0f),
                tint = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}
