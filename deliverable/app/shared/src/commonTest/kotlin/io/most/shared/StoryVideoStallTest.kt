package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

class StoryVideoStallTest {
    @Test
    fun aSilentStallRestartsThePlayerOnce() {
        assertEquals(StoryVideoStall.Retry, storyVideoStall(attempt = 0, playerError = false))
        assertEquals(StoryVideoStall.Unavailable, storyVideoStall(attempt = 1, playerError = false))
    }

    @Test
    fun aPlayerErrorIsFinalAtOnce() {
        assertEquals(StoryVideoStall.Unavailable, storyVideoStall(attempt = 0, playerError = true))
        assertEquals(StoryVideoStall.Unavailable, storyVideoStall(attempt = 1, playerError = true))
    }

    @Test
    fun aPortraitVideoFillsTheHeightOfAPortraitViewAndCentres() {
        // 1080x1920 view, 720x1280 video: same aspect, fills exactly.
        assertEquals(1f to 1f, storyVideoFitScale(1080, 1920, 720, 1280))
        // A square video in a portrait view keeps the full width and shrinks the height.
        val (sx, sy) = storyVideoFitScale(1080, 1920, 640, 640)
        assertEquals(1f, sx)
        assertEquals(1080f / 1920f, sy)
        // A landscape video letterboxes vertically.
        val (lx, ly) = storyVideoFitScale(1080, 1920, 1280, 720)
        assertEquals(1f, lx)
        assertEquals((1080f * 720f / 1280f) / 1920f, ly)
        // Unknown sizes leave the view untouched.
        assertEquals(1f to 1f, storyVideoFitScale(0, 0, 640, 640))
    }
}
