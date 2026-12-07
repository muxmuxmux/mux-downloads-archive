package io.most.shared

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.first

/**
 * Whether the app is on screen, as the platform reports it. A screen's refresh loop waits here, so
 * it stops reading the core while the app is in the background (its coroutines keep running on
 * Android until the activity is destroyed). Until the platform reports, the app counts as visible.
 */
object AppForeground {
    private val state = MutableStateFlow(true)
    val visible: StateFlow<Boolean> get() = state

    fun set(visible: Boolean) {
        state.value = visible
    }

    /** Returns at once while the app is visible, else when it is visible again. */
    suspend fun await() {
        state.first { it }
    }
}
