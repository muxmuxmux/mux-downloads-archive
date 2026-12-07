package io.most.shared

import androidx.compose.runtime.Composable

// The desktop has no dial pad of its own; the style lives in memory for this run.

@Composable
internal actual fun LoadDialPadStyle() {}

@Composable
actual fun rememberTouchExplorationOn(): Boolean = false
