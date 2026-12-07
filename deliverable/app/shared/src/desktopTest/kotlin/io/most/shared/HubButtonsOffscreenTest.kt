package io.most.shared

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.unit.Density
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** The hub's floating buttons and pull-to-refresh (views.md "Hub buttons"). */
@OptIn(ExperimentalComposeUiApi::class)
class HubButtonsOffscreenTest {
    private fun place(width: Int, buttons: List<HubButton>): Map<HubButton, Rect> {
        val placed = mutableMapOf<HubButton, Rect>()
        val scene = ImageComposeScene(width, 760, Density(1f)) {
            MaterialTheme {
                Scaffold(floatingActionButton = {
                    HubButtonStack(buttons, visible = true, onClick = {}, mux = {}, onPlaced = { b, r -> placed[b] = r })
                }) { Box(Modifier.fillMaxSize()) }
            }
        }
        try {
            scene.render(0).close()
            scene.render(1_000_000_000).close()
        } finally {
            scene.close()
        }
        return placed
    }

    @Test
    fun stackRisesFromTheCornerInOrderWithEqualSizesAndNoOverlap() {
        val all = hubButtons(canDial = true, floating = FloatingMux.Chat)
        assertEquals(listOf(HubButton.Search, HubButton.New, HubButton.DialPad, HubButton.Mux), all)
        for (width in listOf(360, 412)) {
            val placed = place(width, all)
            assertEquals(all.toSet(), placed.keys, "every button is placed at $width dp")
            val rects = all.map { placed.getValue(it) }
            for (r in rects) {
                assertEquals(HubButtonSize.value, r.width, "width of $r at $width dp")
                assertEquals(HubButtonSize.value, r.height, "height of $r at $width dp")
                assertEquals(width - HubButtonMargin.value, r.right, "$r sits at the right edge at $width dp")
            }
            assertEquals(760 - HubButtonMargin.value, rects.first().bottom, "Search is in the bottom-right corner at $width dp")
            for ((lower, upper) in rects.zipWithNext()) {
                assertEquals(HubButtonGap.value, lower.top - upper.bottom, "the gap above $lower at $width dp")
                assertFalse(lower.overlaps(upper), "$lower and $upper overlap at $width dp")
            }
        }
    }

    @Test
    fun absentButtonsCollapseTheStack() {
        assertEquals(listOf(HubButton.Search, HubButton.New), hubButtons(canDial = false, floating = FloatingMux.Off))
        assertEquals(listOf(HubButton.Search, HubButton.New, HubButton.Mux), hubButtons(canDial = false, floating = FloatingMux.Talk))
        val placed = place(360, listOf(HubButton.Search, HubButton.New, HubButton.Mux))
        assertEquals(HubButtonGap.value, placed.getValue(HubButton.New).top - placed.getValue(HubButton.Mux).bottom,
            "the mux button sits right above + with no gap for the dial pad")
    }

    @Test
    fun theStackStaysAwayWhileSearchOrTheDialPadIsOpen() {
        assertTrue(hubButtonsShown(available = true, searching = false, scrolledUp = true))
        assertFalse(hubButtonsShown(available = true, searching = true, scrolledUp = true), "search and the dial pad hide the stack")
        assertFalse(hubButtonsShown(available = true, searching = false, scrolledUp = false), "scrolling down hides it")
        assertFalse(hubButtonsShown(available = false, searching = false, scrolledUp = true), "selection and other views hide it")
    }

    @Test
    fun aHiddenStackPlacesNoButtonOverTheDialPad() {
        val placed = mutableMapOf<HubButton, Rect>()
        val scene = ImageComposeScene(360, 760, Density(1f)) {
            MaterialTheme {
                Scaffold(floatingActionButton = {
                    HubButtonStack(hubButtons(canDial = true, floating = FloatingMux.Chat),
                        visible = hubButtonsShown(available = true, searching = true, scrolledUp = true),
                        onClick = {}, mux = {}, onPlaced = { b, r -> placed[b] = r })
                }) { Box(Modifier.fillMaxSize()) }
            }
        }
        try {
            scene.render(0).close()
            scene.render(1_000_000_000).close()
        } finally {
            scene.close()
        }
        assertTrue(placed.isEmpty(), "no button is placed while the dial pad is open: $placed")
    }

    @Test
    fun floatingMuxSettingGatesTheMuxButton() {
        assertFalse(HubButton.Mux in hubButtons(canDial = true, floating = FloatingMux.Off))
        assertTrue(HubButton.Mux in hubButtons(canDial = true, floating = FloatingMux.Chat))
        assertTrue(HubButton.Mux in hubButtons(canDial = true, floating = FloatingMux.Talk))
    }

    @Test
    fun listKeepsRoomForTheWholeStack() {
        assertEquals(0f, hubButtonsClearance(0).value)
        assertEquals(56f * 4 + 12f * 3 + 16f * 2, hubButtonsClearance(4).value)
    }

    @Test
    fun stackHidesOnScrollDownAndReturnsOnScrollUp() {
        val hide = HubButtonsScrollHide()
        hide.onPostScroll(Offset(0f, -2f), Offset.Zero, NestedScrollSource.UserInput)
        assertTrue(hide.visible, "a small movement keeps the stack")
        hide.onPostScroll(Offset(0f, -40f), Offset.Zero, NestedScrollSource.UserInput)
        assertFalse(hide.visible, "scrolling down hides the stack")
        hide.onPostScroll(Offset(0f, 40f), Offset.Zero, NestedScrollSource.UserInput)
        assertTrue(hide.visible, "scrolling up shows it again")
    }

    @Test
    fun refreshRunsOnceAndEndsWhenDone() = runBlocking {
        val refresher = HubRefresher()
        val release = CompletableDeferred<Unit>()
        var runs = 0
        var reloads = 0
        refresher.start(this, refresh = { runs++; release.await() }, done = { reloads++ })
        assertTrue(refresher.refreshing)
        refresher.start(this, refresh = { runs++ }, done = { reloads++ })
        delay(20)
        assertEquals(1, runs, "a second pull while refreshing starts nothing")
        release.complete(Unit)
        withTimeout(2_000) { while (refresher.refreshing) delay(5) }
        assertEquals(1, reloads, "the hub reloads once the refresh ends")
    }

    @Test
    fun anIgnoredPullStillShowsTheSpinnerBriefly() = runBlocking {
        val refresher = HubRefresher(minimumMs = 200)
        val started = System.currentTimeMillis()
        refresher.start(this, refresh = { HubRefreshResult(debounced = true) }, done = {})
        withTimeout(2_000) { while (refresher.refreshing) delay(5) }
        assertTrue(System.currentTimeMillis() - started >= 190, "the spinner shows for its minimum")
    }

    @Test
    fun failedNetworksAreNamedOnce() {
        assertEquals(null, refreshFailureNote(null))
        assertEquals(null, refreshFailureNote(HubRefreshResult(results = listOf(RefreshResult("telegram", status = "ok"),
            RefreshResult("messenger", status = "skipped"), RefreshResult("signal", status = "running")))))
        assertEquals("${networkLabel("messenger")} couldn't refresh", refreshFailureNote(HubRefreshResult(results = listOf(
            RefreshResult("messenger", "a", "failed"), RefreshResult("messenger", "b", "failed"), RefreshResult("telegram", status = "ok")))))
        assertEquals("${networkLabel("messenger")} and ${networkLabel("signal")} couldn't refresh", refreshFailureNote(HubRefreshResult(
            results = listOf(RefreshResult("messenger", status = "failed"), RefreshResult("signal", status = "failed")))))
    }

    @Test
    fun deviceSourcesAreReadAtMostEvery30Seconds() {
        var reads = 0
        DeviceRefreshHook.refresh = { reads++ }
        try {
            DeviceRefreshHook.run(1_000_000)
            DeviceRefreshHook.run(1_010_000)
            assertEquals(1, reads, "a second pull within 30 s skips the device providers")
            DeviceRefreshHook.run(1_031_000)
            assertEquals(2, reads)
        } finally {
            DeviceRefreshHook.refresh = null
        }
    }

    @Test
    fun refreshEndsAfterItsTimeoutAndOnFailure() = runBlocking {
        val slow = HubRefresher(timeoutMs = 50)
        var reloads = 0
        slow.start(this, refresh = { awaitCancellation() }, done = { reloads++ })
        withTimeout(2_000) { while (slow.refreshing) delay(5) }
        assertEquals(1, reloads, "a refresh that never answers ends at its timeout")

        val failing = HubRefresher()
        failing.start(this, refresh = { error("offline") }, done = { reloads++ })
        withTimeout(2_000) { while (failing.refreshing) delay(5) }
        assertEquals(2, reloads, "a failed refresh ends and still reloads")
    }
}
