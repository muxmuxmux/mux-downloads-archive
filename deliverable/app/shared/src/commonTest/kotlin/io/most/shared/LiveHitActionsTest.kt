package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

/** Network result rows (views.md "Search"): the row opens the person, so there is no Message button. */
class LiveHitActionsTest {
    @Test
    fun aNetworkResultHasNoMessageButton() {
        assertEquals(emptyList(), liveHitActions(addTo = false))
    }

    @Test
    fun addToStaysWhereOffered() {
        assertEquals(listOf(LiveHitAction.AddTo), liveHitActions(addTo = true))
    }
}
