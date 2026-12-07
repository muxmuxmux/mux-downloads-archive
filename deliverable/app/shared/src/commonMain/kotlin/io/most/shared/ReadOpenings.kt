package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.Saver
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
data class UnreadAction(
    @SerialName("item_id") val itemId: Long = 0,
    @SerialName("unread_count") val count: Int = 0,
)

/** Shared by the stack so a covered or briefly recomposed opening keeps the same read policy. */
internal class ReadOpenings(initial: Map<Long, Long> = emptyMap()) {
    private data class Hold(val opening: Long)
    private val held = initial.mapValues { Hold(it.value) }.toMutableMap()
    private val requests = Mutex()

    suspend fun autoRead(opening: Long, id: Long, active: () -> Boolean, request: suspend () -> Unit) {
        requests.withLock {
            if (!active() || (held[id]?.opening ?: -1L) >= opening) return
            request()
            if ((held[id]?.opening ?: -1L) < opening) held.remove(id)
        }
    }

    fun markUnread(
        opening: Long, id: Long, scope: CoroutineScope, onError: (String?) -> Unit,
        result: (UnreadAction) -> Unit, request: suspend () -> UnreadAction,
    ) {
        val hold = Hold(opening)
        val previous = held.put(id, hold)
        scope.launch(start = CoroutineStart.UNDISPATCHED) {
            // A tap is still applied if the user immediately swipes away. Auto-reads already in
            // flight finish before the tap, and later requests check the hold after waiting.
            val action = withContext(NonCancellable) {
                requests.withLock {
                    runCatching { request() }.onFailure {
                        if (held[id] === hold) {
                            if (previous == null) held.remove(id) else held[id] = previous
                        }
                    }
                }
            }
            onError(action.exceptionOrNull()?.message)
            action.getOrNull()?.let(result)
        }
    }

    suspend fun markRead(id: Long, clearHold: Boolean, request: suspend () -> Unit) {
        requests.withLock {
            val previous = held[id]
            request()
            if (clearHold && held[id] === previous) held.remove(id)
        }
    }

    companion object {
        val Saver = Saver<ReadOpenings, LongArray>(
            save = { state -> state.held.flatMap { (id, hold) -> listOf(id, hold.opening) }.toLongArray() },
            restore = { saved -> ReadOpenings(saved.toList().chunked(2).associate { (id, opening) -> id to opening }) },
        )
    }
}

internal data class ReadOpening(val state: ReadOpenings, val id: Long) {
    suspend fun read(api: Api, conversation: Long, active: () -> Boolean) =
        state.autoRead(id, conversation, active) { api.markReadOnOpen(conversation) }

    fun markUnread(
        conversation: Long, scope: CoroutineScope, onError: (String?) -> Unit,
        result: (UnreadAction) -> Unit, request: suspend () -> UnreadAction,
    ) = state.markUnread(id, conversation, scope, onError, result, request)
}

internal val LocalReadOpening = compositionLocalOf<ReadOpening?> { null }

@Composable
internal fun rememberReadOpening(): ReadOpening = LocalReadOpening.current
    ?: remember { ReadOpening(ReadOpenings(), 0) }
