package io.most.shared

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull

/** Switching profile puts per-profile lists back at the top (views.md "Switching profile"). */
@OptIn(ExperimentalComposeUiApi::class)
class ProfileSwitchScrollOffscreenTest {
    @Test
    fun aSwitchScrollsTheListAndTheStripBackToTheTop() {
        var switches by mutableIntStateOf(0)
        var list: LazyListState? = null
        var strip: LazyListState? = null
        val scene = ImageComposeScene(200, 300, Density(1f)) {
            val listState = rememberScopedListState(switches).also { list = it }
            LazyColumn(Modifier.fillMaxSize(), state = listState) {
                // The strip is a lazy item of the list, as on the hub.
                item(key = "strip") {
                    val stripState = rememberScopedListState(switches).also { strip = it }
                    LazyRow(state = stripState) {
                        items(50) { Box(Modifier.size(40.dp)) }
                    }
                }
                items(100, key = { it }) { Box(Modifier.height(40.dp)) }
            }
        }
        try {
            scene.render(0).close()
            assertNotNull(strip).requestScrollToItem(20)
            scene.render(16_000_000).close()
            assertEquals(20, strip!!.firstVisibleItemIndex)
            assertNotNull(list).requestScrollToItem(60)
            scene.render(32_000_000).close()
            assertEquals(60, list!!.firstVisibleItemIndex)

            // Starting the app again keeps a position; only a switch resets it.
            scene.render(48_000_000).close()
            assertEquals(60, list!!.firstVisibleItemIndex)

            switches++
            scene.render(64_000_000).close()
            assertEquals(0, list!!.firstVisibleItemIndex)
            assertEquals(0, strip!!.firstVisibleItemIndex)
        } finally {
            scene.close()
        }
    }
}
