package io.most.shared

import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.unit.Density
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals

@OptIn(ExperimentalComposeUiApi::class, ExperimentalCoroutinesApi::class)
class StoryPagerOffscreenTest {
    @Test
    fun aGrowingAndShrinkingFeedKeepsTheSelectedStoryKey() = runTest {
        val original = GraphStory(key = "story-original")
        val inserted = GraphStory(key = "story-inserted")
        val stories = mutableStateOf(listOf(original))
        var selected: String? = null
        val scene = ImageComposeScene(240, 280, Density(1f), coroutineContext = coroutineContext) {
            val pager = rememberPagerState { stories.value.size }
            StoryPager(pager, stories) { page, story ->
                if (page == pager.currentPage) SideEffect { selected = story.key }
            }
        }
        var frameTime = 0L
        fun frames() {
            repeat(3) {
                scene.render(frameTime).close()
                frameTime += 16_000_000L
                runCurrent()
            }
        }
        try {
            frames()
            assertEquals(original.key, selected)
            stories.value = listOf(inserted, original)
            frames()
            assertEquals(original.key, selected)
            stories.value = listOf(original)
            frames()
            assertEquals(original.key, selected)
        } finally {
            scene.close()
        }
    }
}
