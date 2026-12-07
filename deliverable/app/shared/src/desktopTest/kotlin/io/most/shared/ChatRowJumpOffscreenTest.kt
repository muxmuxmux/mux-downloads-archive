package io.most.shared

import androidx.compose.foundation.layout.height
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.material3.Text
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import kotlin.test.Test
import kotlin.test.assertNotNull
import kotlin.test.assertTrue

/**
 * A chat's rows carry a content type and still jump by key (views.md "Network filter and search"):
 * a search hit or a quoted message far up the reversed timeline scrolls into view.
 */
@OptIn(ExperimentalComposeUiApi::class)
class ChatRowJumpOffscreenTest {
    private val ids = (1L..200L).toList()

    private fun jumpTo(target: Long): LazyListState {
        val keys = RowKeys()
        var state: LazyListState? = null
        val scene = ImageComposeScene(400, 600, Density(1f)) {
            val listState = rememberLazyListState()
            state = listState
            LazyColumn(state = listState, reverseLayout = true) {
                keyedRows(keys) {
                    item(key = "typing") { Text("") }
                    ids.asReversed().forEach { id ->
                        item(key = id, contentType = if (id % 7 == 0L) "email" else "message") {
                            Text("Message $id", Modifier.height(40.dp))
                        }
                    }
                }
            }
            // The jump, as the chat does it: the row's index by its key.
            LaunchedEffect(target) {
                val row = keys.awaitIndex(target, since = -1)
                if (row != null) listState.scrollToItem(row)
            }
        }
        try {
            repeat(6) { scene.render(it * 16_000_000L).close() }
        } finally {
            scene.close()
        }
        return assertNotNull(state)
    }

    private fun assertShown(state: LazyListState, target: Long) {
        val shown = state.layoutInfo.visibleItemsInfo.map { it.key }
        assertTrue(target in shown, "row $target not on screen; shown $shown")
    }

    @Test
    fun aSearchHitFarUpTheChatScrollsIntoView() {
        // Near the oldest end the list stops at its edge, so the row shows without being the first.
        assertShown(jumpTo(target = 12L), 12L)
    }

    @Test
    fun aQuotedEmailRowIsFoundAndShown() {
        assertShown(jumpTo(target = 70L), 70L)
    }

    @Test
    fun withoutAJumpTheOldRowsAreOffScreen() {
        // The check above means something: a list that never jumped shows the newest rows only.
        assertTrue(12L !in jumpTo(target = -1L).layoutInfo.visibleItemsInfo.map { it.key })
    }
}
