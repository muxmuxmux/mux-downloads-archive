package io.most.shared

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue

internal class ArchiveKeyDialogState {
    var open by mutableStateOf(false)
        private set
    var key by mutableStateOf<String?>(null)
        private set
    var confirmingRotation by mutableStateOf(false)
        private set
    var message by mutableStateOf<String?>(null)
        private set
    var busy by mutableStateOf(false)
        private set

    suspend fun reveal(read: suspend () -> String) {
        if (open) return
        open = true
        run { key = read() }
    }

    fun requestRotation() {
        if (open && !busy && key != null) confirmingRotation = true
    }

    fun cancelRotation() { confirmingRotation = false }

    suspend fun rotate(replace: suspend () -> String) {
        if (!confirmingRotation || busy) return
        confirmingRotation = false
        key = null
        run { key = replace() }
    }

    suspend fun retryReveal(read: suspend () -> String) {
        if (open && key == null) run { key = read() }
    }

    suspend fun copy(write: suspend (String) -> Boolean) {
        val current = key ?: return
        run { message = if (write(current)) "Export key copied." else "Could not copy the export key." }
    }

    fun close() {
        if (busy) return
        key = null
        open = false
        confirmingRotation = false
        message = null
    }

    private suspend fun run(action: suspend () -> Unit) {
        if (busy) return
        busy = true
        message = null
        try {
            action()
        } catch (e: Exception) {
            e.rethrowCancellation()
            message = "Could not access the export key."
        } finally {
            busy = false
        }
    }
}
