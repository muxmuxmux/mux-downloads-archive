package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

/** A one-person chat header opens the contact profile, story or not (views.md "Header"). */
class ChatHeaderTapTest {
    @Test
    fun theHeaderOpensTheProfileWhileThePersonHasAStory() {
        assertEquals(ChatHeaderTap.Profile, chatHeaderTap(hasStory = true))
    }

    @Test
    fun theHeaderOpensTheProfileWithoutAStory() {
        assertEquals(ChatHeaderTap.Profile, chatHeaderTap(hasStory = false))
    }
}
