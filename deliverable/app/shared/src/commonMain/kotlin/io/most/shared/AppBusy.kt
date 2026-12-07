package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.update

/**
 * Work in this process that a restart would cut short: a voice note, a Talk session, a backup, an
 * archive or an account export (apps.md "Direct Android updates"). The updater does not install by
 * itself while anything holds it. Only kinds are kept, never content.
 */
object AppBusy {
    private val holds = MutableStateFlow<Map<Hold, String>>(emptyMap())

    /** One piece of work; [release] it when the work ends. Releasing twice is harmless. */
    class Hold internal constructor() {
        fun release() = holds.update { it - this }
    }

    fun hold(kind: String): Hold {
        val h = Hold()
        holds.update { it + (h to kind) }
        return h
    }

    /** Runs [block] while holding [kind]. */
    inline fun <T> during(kind: String, block: () -> T): T {
        val h = hold(kind)
        try { return block() } finally { h.release() }
    }

    /** The kinds of work running now, sorted and without repeats; empty when idle. */
    fun kinds(): List<String> = holds.value.values.toSortedSet().toList()
}

/** Holds [kind] while this composable is shown. */
@Composable
fun HoldAppBusy(kind: String) {
    DisposableEffect(kind) {
        val h = AppBusy.hold(kind)
        onDispose { h.release() }
    }
}
