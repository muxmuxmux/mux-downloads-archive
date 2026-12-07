package io.most.shared

import androidx.compose.foundation.interaction.DragInteraction
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull

// Opening a timeline at its unread divider (views.md "Message bubbles"): the channel view, the
// person view and merged groups.

/**
 * Where the unread messages start in a timeline that may mix conversations: the oldest of the last
 * [unreadBy] incoming messages of each conversation. Null when nothing is unread.
 */
fun unreadMarkOf(items: List<Item>, unreadBy: Map<Long, Int>, anchors: Map<Long, String> = emptyMap()): UnreadMark? {
    var first: Item? = null
    var total = 0
    for ((conv, n) in unreadBy) {
        if (n <= 0) continue
        total += n
        val start = anchors[conv]?.let { anchor -> items.firstOrNull { it.conversationId == conv && it.nativeId == anchor } }
            ?: items.filter { it.conversationId == conv && !it.fromMe }.takeLast(n).firstOrNull() ?: continue
        if (first == null || start.ts < first.ts || (start.ts == first.ts && start.id < first.id)) first = start
    }
    return first?.let { UnreadMark(it.id, total) }
}

/** Whether the loaded items hold fewer incoming messages of some conversation than it has unread. */
fun unreadBeyondPage(items: List<Item>, unreadBy: Map<Long, Int>): Boolean =
    unreadBy.any { (conv, n) -> n > 0 && items.count { it.conversationId == conv && !it.fromMe } < n }

/**
 * The unread divider of one opening of a screen. The first load with unread counts fixes it: it
 * pages back until the first unread message is loaded, then scrolls so the divider sits at the top.
 * The mark stays while the screen stays open, even after the chat is marked read.
 */
class UnreadOpener internal constructor(private val scope: CoroutineScope) {
    var mark by mutableStateOf<UnreadMark?>(null)
        private set
    private var opened = false
    private var manuallyMoved = false
    private var placement: kotlinx.coroutines.Job? = null

    /**
     * Call after every load, before marking read. [loadOlder] loads one older page and returns false
     * when there is none; [rowOf] is the list row of the divider (or of the row that holds it), found
     * by its key, or -1 until the list shows it.
     */
    suspend fun onLoaded(
        listState: LazyListState,
        unreadBy: Map<Long, Int>,
        items: () -> List<Item>,
        loadOlder: suspend () -> Boolean,
        rowOf: (UnreadMark) -> Int,
        /** Explicit unread anchors, loaded only on the first snapshot of this view. */
        loadAnchors: suspend () -> Map<Long, String> = { emptyMap() },
    ) {
        if (opened) return
        opened = true
        var pages = 0
        val anchors = loadAnchors()
        fun missingAnchor(): Boolean = anchors.any { (conv, id) ->
            items().none { it.conversationId == conv && it.nativeId == id }
        }
        while (!manuallyMoved && (missingAnchor() || unreadBeyondPage(items(), unreadBy)) && pages < 20 && loadOlder()) pages++
        if (manuallyMoved) return
        val m = unreadMarkOf(items(), unreadBy, anchors) ?: return
        mark = m
        placement = scope.launch { awaitListRow { rowOf(m) }?.let { listState.openAtRow(it) } }
    }

    /** Moves the divider to a message the user just marked the chat unread from. */
    fun moveTo(itemId: Long, count: Int) {
        opened = true
        manuallyMoved = true
        placement?.cancel()
        mark = UnreadMark(itemId, count)
    }

    fun apply(action: UnreadAction) {
        if (action.itemId != 0L && action.count > 0) moveTo(action.itemId, action.count)
    }
}

internal suspend fun Api.loadUnreadAnchors(counts: Map<Long, Int>): Map<Long, String> = buildMap {
    for ((conversation, count) in counts) {
        if (count <= 0) continue
        val start = try { features(conversation).unreadFrom } catch (e: Exception) { e.rethrowCancellation(); "" }
        if (start.isNotBlank()) put(conversation, start)
    }
}

@Composable
fun rememberUnreadOpener(key: Any?, scope: CoroutineScope): UnreadOpener = remember(key) { UnreadOpener(scope) }

/** Where a reverse-layout list should rest: its bottom-most visible row and how far that row hangs below the edge. */
data class ListAnchor(val index: Int, val offset: Int)

/**
 * The position that puts the top of row [row] at the top of a reverse-layout viewport [viewport]
 * pixels tall, with the rows below it (0 until row, newest at 0) filling the screen. [height] gives a
 * row's height: measured, or an estimate for rows not laid out yet. When everything from row 0 up to
 * [row] fits, the list rests at the bottom, the newest message in view.
 *
 * Pure, so the result never depends on a layout that is a frame behind; openAtRow applies it in one
 * scrollToItem call and plans again once the rows below the divider have their real heights.
 */
fun planDividerAtTop(row: Int, viewport: Int, height: (Int) -> Int): ListAnchor {
    if (row <= 0 || viewport <= 0) return ListAnchor(0, 0)
    var covered = 0
    for (j in row downTo 0) {
        covered += height(j).coerceAtLeast(0)
        if (covered >= viewport) return ListAnchor(j, covered - viewport)
    }
    return ListAnchor(0, 0)
}

/**
 * Scrolls a reverse-layout list so row [row] sits at the top of the viewport with newer rows below
 * it, or rests at the newest message when they all fit. It waits for the row to exist, plans with the
 * heights it can measure, applies the plan in one scrollToItem, waits for that layout, and plans
 * again until the plan holds. It keeps doing so while rows take their final size (pictures, emails),
 * until nothing has changed for [settleMs] or the user drags the list.
 */
suspend fun LazyListState.openAtRow(row: Int, settleMs: Long = 2_500, maxMs: Long = 15_000) {
    withTimeoutOrNull(5_000) { snapshotFlow { layoutInfo.totalItemsCount }.first { it > row } } ?: return
    val known = HashMap<Int, Int>()
    fun learn() {
        for (it in layoutInfo.visibleItemsInfo) known[it.index] = it.size
    }
    fun estimate(): Int = if (known.isEmpty()) 160 else known.values.sum() / known.size

    /** Plans with what is measured and applies it; true when the list already rests there. */
    suspend fun place(): Boolean {
        learn()
        val info = layoutInfo
        val viewport = info.viewportEndOffset - info.viewportStartOffset
        if (viewport <= 0) return false
        val avg = estimate()
        val plan = planDividerAtTop(row, viewport) { known[it] ?: avg }
        if (firstVisibleItemIndex == plan.index && firstVisibleItemScrollOffset == plan.offset) return true
        scrollToItem(plan.index, plan.offset)
        // Wait for the layout of that position before reading heights again.
        withTimeoutOrNull(1_000) { snapshotFlow { layoutInfo.visibleItemsInfo.firstOrNull()?.index }.first { it == plan.index } }
        return false
    }

    coroutineScope {
        var userMoved = false
        val watcher = launch {
            interactionSource.interactions.first { it is DragInteraction.Start }
            userMoved = true
        }
        withTimeoutOrNull(maxMs) {
            // Converge: each pass measures the rows the last one brought into view.
            var passes = 0
            while (passes++ < 6 && !userMoved && !place()) Unit
            while (!userMoved) {
                val changed = withTimeoutOrNull(settleMs) {
                    snapshotFlow { layoutInfo.visibleItemsInfo.map { it.key to it.size } }.drop(1).first()
                } ?: break
                if (userMoved) break
                var again = 0
                if (changed.isNotEmpty()) while (again++ < 3 && !userMoved && !place()) Unit
            }
        }
        watcher.cancel()
    }
}
