package io.most.shared

import androidx.compose.foundation.lazy.LazyItemScope
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.runtime.Composable
import androidx.compose.runtime.withFrameNanos
import kotlinx.coroutines.withTimeoutOrNull

// Finding a timeline row by its key, not by counting positions (views.md "Network filter and
// search"): rows that are not messages (pending bubbles, moments, the typing line, the unread
// divider) never shift a jump to a search result, a quoted message or the unread divider.

/** The keys of a LazyColumn's rows, in list order, as last emitted through [keyedRows]. */
class RowKeys {
    private var building = ArrayList<Any>()
    private var keys: List<Any> = emptyList()

    /** Bumped each time the list's rows are emitted again. */
    var version: Int = 0
        private set

    /** The list index of the row with [key], or -1 when there is none. */
    fun indexOf(key: Any): Int = keys.indexOf(key)

    internal fun begin() {
        building = ArrayList()
    }

    internal fun record(key: Any) {
        building.add(key)
    }

    internal fun end() {
        keys = building
        version++
    }

    /** Emits rows through [block] while recording their keys; [scope] null only records (tests). */
    fun rows(scope: LazyListScope?, block: KeyedRows.() -> Unit) {
        begin()
        KeyedRows(scope, this).block()
        end()
    }

    /**
     * Waits for the row with [key] after the list was changed at [since] (its [version] then), and
     * returns its index; null when it never shows. A list that was not emitted again (the same
     * rows) is read after a few frames.
     */
    suspend fun awaitIndex(key: Any, since: Int, timeoutMs: Long = 3_000): Int? = withTimeoutOrNull(timeoutMs) {
        var frames = 0
        while (true) {
            val i = indexOf(key)
            if (i >= 0 && (version != since || frames >= 3)) return@withTimeoutOrNull i
            withFrameNanos { }
            frames++
        }
        @Suppress("UNREACHABLE_CODE")
        null
    }
}

/** The key of a person, group or channel timeline row holding item [itemId]. */
fun personRowKey(itemId: Long?): String = "i$itemId"

/** Waits until [row] names a row (≥ 0), for a target known only once the list shows it; null on timeout. */
suspend fun awaitListRow(timeoutMs: Long = 5_000, row: () -> Int): Int? = withTimeoutOrNull(timeoutMs) {
    while (true) {
        val r = row()
        if (r >= 0) return@withTimeoutOrNull r
        withFrameNanos { }
    }
    @Suppress("UNREACHABLE_CODE")
    null
}

/** A LazyColumn's rows, each recorded in [RowKeys] as it is emitted. A row without a key gets a unique one. */
class KeyedRows internal constructor(private val scope: LazyListScope?, private val keys: RowKeys) {
    // Each takes the content type too: a call with an argument these lacked would resolve to the
    // outer LazyListScope's and emit a row no jump can find.
    fun item(key: Any? = null, contentType: Any? = null, content: @Composable LazyItemScope.() -> Unit) {
        keys.record(key ?: Any())
        scope?.item(key = key, contentType = contentType, content = content)
    }

    fun items(
        count: Int,
        key: (Int) -> Any,
        contentType: (Int) -> Any? = { null },
        itemContent: @Composable LazyItemScope.(Int) -> Unit,
    ) {
        for (i in 0 until count) keys.record(key(i))
        scope?.items(count, key = key, contentType = contentType, itemContent = itemContent)
    }
}

/** The LazyColumn's rows through [block], recording their keys in [keys] so jumps find rows by key. */
fun LazyListScope.keyedRows(keys: RowKeys, block: KeyedRows.() -> Unit) = keys.rows(this, block)
