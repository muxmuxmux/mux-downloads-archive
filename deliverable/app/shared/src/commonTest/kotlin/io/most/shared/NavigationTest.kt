package io.most.shared

import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.AbstractApplier
import androidx.compose.runtime.BroadcastFrameClock
import androidx.compose.runtime.Composition
import androidx.compose.runtime.Recomposer
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withContext
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotSame
import kotlin.test.assertNull
import kotlin.test.assertSame
import kotlin.test.assertTrue

class NavigationTest {
    @Test
    fun conversationBackIsRedundantOnlyBesideTheHub() {
        assertTrue(showConversationBack(false, Screen.Hub))
        assertEquals(false, showConversationBack(true, Screen.Hub))
        assertTrue(showConversationBack(true, Screen.Person(7)))
        assertTrue(showConversationBack(true, null))
    }

    @Test
    fun choosingAnotherConversationBesideTheHubReplacesOnlyTheDetailStack() {
        val channel = Screen.Channel(4, "Alice")
        val split = BackStack(Screen.Hub, Screen.Person(7), Screen.Profile(7))
        split.openHubConversation(channel, split = true)
        assertEquals(listOf(Screen.Hub, channel), split.screens)
        assertTrue(split.pop())
        assertEquals(Screen.Hub, split.top.screen)
        val narrow = BackStack(Screen.Hub, Screen.Person(7))
        narrow.openHubConversation(channel, split = false)
        assertEquals(listOf(Screen.Hub, Screen.Person(7), channel), narrow.screens)
    }

    @Test
    fun desktopRailConvertsOldWidthsIntoTwoVisibleModes() {
        assertFalse(desktopRailExpanded(0f))
        assertFalse(desktopRailExpanded(56f))
        assertFalse(desktopRailExpanded(80f))
        assertTrue(desktopRailExpanded(120f))
        assertTrue(desktopRailExpanded(220f))
        assertEquals(64.dp, desktopRailWidth(expanded = false))
        assertEquals(176.dp, desktopRailWidth(expanded = true))
        assertTrue(desktopRailExpanded(DesktopExpandedRailWidth.value))
    }

    @Test
    fun desktopSplitFitsTheFullRailBeforeOpeningAConversationPane() {
        assertNull(hubPaneWidth(735.dp, desktop = true))
        assertEquals(376.dp, hubPaneWidth(736.dp, desktop = true))
        assertEquals(520.dp, hubPaneWidth(1600.dp, desktop = true))
    }

    @Test
    fun wideNavigationFitsBothPanes() {
        assertNull(hubPaneWidth(390.dp))
        assertNull(hubPaneWidth(659.dp))
        assertEquals(300.dp, hubPaneWidth(660.dp))
        val landscape = hubPaneWidth(780.dp)!!
        assertTrue(landscape >= 300.dp && 780.dp - landscape >= 360.dp)
        assertEquals(520.dp, hubPaneWidth(1600.dp))
    }

    @Test
    fun stackEntryIdsAreUnique() {
        val stack = BackStack(Screen.Hub, Screen.Person(7))
        stack.push(Screen.Person(7)) // the same screen twice is two entries
        stack.pop()
        stack.push(Screen.Profile(7))
        stack.replace(Screen.Channel(42, "Alice"))
        stack.push(Screen.Person(7))
        val ids = stack.entries.map { it.id }
        assertEquals(ids.size, ids.toSet().size)
        // A popped entry's id is never handed out again, so its saved state cannot leak into a new one.
        val seen = ids.toMutableSet()
        repeat(3) { stack.pop(); stack.push(Screen.Person(7)); assertTrue(seen.add(stack.top.id)) }
    }

    @Test
    fun theStackSurvivesBeingSavedAsText() {
        val stack = BackStack(Screen.Hub, Screen.Person(7, listOf("signal")), Screen.SettingsPage(SettingsSection.Accounts), Screen.GraphMap("Ottawa"))
        val back = BackStack.restore(stack.save())!!
        assertEquals(stack.entries.toList(), back.entries.toList())
        back.push(Screen.Logs)
        assertTrue(back.top.id !in stack.entries.map { it.id })
        assertNull(BackStack.restore("not a stack"))
    }

    @Test
    fun pushPopAndReplaceMapToTheirDirection() {
        val hub = StackEntry(0, Screen.Hub)
        val person = StackEntry(1, Screen.Person(7))
        val profile = StackEntry(2, Screen.Profile(7))
        val chat = StackEntry(3, Screen.Channel(42, "Alice"))
        assertEquals(NavDirection.Push, navDirection(listOf(hub, person), listOf(hub, person, profile)))
        assertEquals(NavDirection.Pop, navDirection(listOf(hub, person, profile), listOf(hub, person)))
        assertEquals(NavDirection.Pop, navDirection(listOf(hub, person, profile), listOf(hub)))
        assertEquals(NavDirection.Replace, navDirection(listOf(hub, person), listOf(hub, chat)))
        assertNull(navDirection(listOf(hub, person), listOf(hub, person)))
        // Push and Replace slide the new screen in; Pop slides the top one out.
        assertEquals(0f to 1f, NavDirection.Push.from to NavDirection.Push.to)
        assertEquals(0f to 1f, NavDirection.Replace.from to NavDirection.Replace.to)
        assertEquals(1f to 0f, NavDirection.Pop.from to NavDirection.Pop.to)
        // The front of a transition is always the higher screen.
        assertEquals(NavTransition(person, profile, NavDirection.Push), navTransition(listOf(hub, person), listOf(hub, person, profile)))
        assertEquals(NavTransition(person, profile, NavDirection.Pop), navTransition(listOf(hub, person, profile), listOf(hub, person)))
        assertEquals(NavTransition(person, chat, NavDirection.Replace), navTransition(listOf(hub, person), listOf(hub, chat)))
    }

    @Test
    fun theHubStaysComposedUnderEveryScreen() {
        val hub = StackEntry(0, Screen.Hub)
        val person = StackEntry(1, Screen.Person(7))
        val profile = StackEntry(2, Screen.Profile(7))
        assertEquals(listOf(hub), composedEntries(listOf(hub), null))
        assertEquals(listOf(hub, profile), composedEntries(listOf(hub, person, profile), null))
        assertEquals(listOf(hub, person, profile), composedEntries(listOf(hub, person, profile), NavTransition(person, profile, NavDirection.Push)))
        assertEquals(listOf(hub, person), composedEntries(listOf(hub, person), NavTransition(hub, person, NavDirection.Pop)))
        assertEquals(listOf(hub, person, profile),
            composedEntries(listOf(hub, profile), NavTransition(person, profile, NavDirection.Replace)))
    }

    @Test
    fun aCoveredMapKeepsItsEntryUntilItIsClosed() {
        val hub = StackEntry(0, Screen.Hub)
        val map = StackEntry(1, Screen.GraphMap(focusPerson = 7))
        val profile = StackEntry(2, Screen.Profile(7))
        val covered = listOf(hub, map, profile)
        assertEquals(covered, composedEntries(covered, NavTransition(map, profile, NavDirection.Push)))
        assertEquals(covered, composedEntries(covered, null))
        assertEquals(covered, composedEntries(listOf(hub, map), NavTransition(map, profile, NavDirection.Pop)))
        assertEquals(listOf(hub, map), composedEntries(listOf(hub, map), null))
        assertEquals(listOf(hub), composedEntries(listOf(hub), null))
    }

    @Test
    fun screensSlideFromTheRightOrCrossFadeWithReducedMotion() {
        // Fully open: the front covers, the back sits a quarter to the left under a veil.
        assertEquals(NavLayers(0f, 1f, -NavBackShift, NavBackDim), navLayers(1f, reducedMotion = false))
        // Closed: the front is off to the right, the back in place and clear.
        assertEquals(NavLayers(1f, 1f, -0f, 0f), navLayers(0f, reducedMotion = false))
        val half = navLayers(0.5f, reducedMotion = false)
        assertEquals(0.5f, half.frontShift)
        assertEquals(-NavBackShift / 2, half.backShift)
        // Reduced motion: nothing moves or dims; the front fades.
        assertEquals(NavLayers(0f, 0.5f, 0f, 0f), navLayers(0.5f, reducedMotion = true))
        assertEquals(NavLayers(0f, 1f, 0f, 0f), navLayers(1f, reducedMotion = true))
        // Out of range values (a spring's overshoot) are clamped.
        assertEquals(navLayers(1f, false), navLayers(1.2f, false))
    }

    @Test
    fun aListsScrollPositionSurvivesPushAndPop() = runHeadless {
        val stack = BackStack(Screen.Hub, Screen.Person(7))
        var hubList: LazyListState? = null
        var hubToken: Any? = null
        var personList: LazyListState? = null
        var shown by mutableStateOf(composedEntries(stack.entries, null))
        setContent {
            val holder = rememberSaveableStateHolder()
            NavEntries(shown, holder) { e ->
                val list = rememberLazyListState()
                when (e.screen) {
                    Screen.Hub -> { hubList = list; hubToken = remember { Any() } }
                    is Screen.Person -> personList = list
                    else -> {}
                }
            }
        }
        val hubBefore = hubList!!
        val token = hubToken
        hubBefore.requestScrollToItem(30, 12)
        personList!!.requestScrollToItem(18, 4)
        val personBefore = personList

        // Push a profile: the person view leaves composition, the hub stays.
        stack.push(Screen.Profile(7))
        shown = composedEntries(stack.entries, null)
        frame()
        personList = null
        // Pop back: the hub is the very same, the person view comes back where it was.
        stack.pop()
        shown = composedEntries(stack.entries, null)
        frame()
        assertSame(hubBefore, hubList)
        assertSame(token, hubToken)
        assertEquals(30, hubList!!.firstVisibleItemIndex)
        assertEquals(12, hubList!!.firstVisibleItemScrollOffset)
        assertNotSame(personBefore, personList)
        assertEquals(18, personList!!.firstVisibleItemIndex)
        assertEquals(4, personList!!.firstVisibleItemScrollOffset)
    }

    @Test
    fun returningFromProfileRetainsTheExactGraphSimulationAndCamera() = runHeadless {
        val stack = BackStack(Screen.Hub, Screen.GraphNetwork())
        var shown by mutableStateOf(composedEntries(stack.entries, null))
        var camera: ForceGraphController? = null
        var layout: ForceSim? = null
        setContent {
            NavEntries(shown, rememberSaveableStateHolder()) { entry ->
                if (entry.screen is Screen.GraphNetwork) {
                    camera = remember { ForceGraphController() }
                    layout = remember { ForceSim(listOf(ForceNode(7, "Alice")), emptyList()) }
                }
            }
        }
        val expectedCamera = checkNotNull(camera)
        val expectedLayout = checkNotNull(layout)
        expectedCamera.pan = Offset(32f, -14f)
        expectedCamera.scale = 0.3f
        repeat(8) { expectedLayout.tick() }
        val x = expectedLayout.x.single()
        val y = expectedLayout.y.single()
        val alpha = expectedLayout.alpha

        for (destination in listOf(Screen.Profile(7), Screen.Group(42), Screen.Channel(43, "Book club"))) {
            stack.push(destination)
            shown = composedEntries(stack.entries, null)
            frame()
            stack.pop()
            shown = composedEntries(stack.entries, null)
            frame()
            assertSame(expectedLayout, layout)
        }
        assertSame(expectedCamera, camera)
        assertSame(expectedLayout, layout)
        assertEquals(Offset(32f, -14f), camera!!.pan)
        assertEquals(0.3f, camera!!.scale)
        assertEquals(x, layout!!.x.single())
        assertEquals(y, layout!!.y.single())
        assertEquals(alpha, layout!!.alpha)

        stack.pop()
        shown = composedEntries(stack.entries, null)
        frame()
        stack.push(Screen.GraphNetwork())
        shown = composedEntries(stack.entries, null)
        frame()
        assertNotSame(expectedLayout, layout)
    }

    @Test
    fun aClosedScreensStateIsForgotten() = runHeadless {
        val stack = BackStack(Screen.Hub, Screen.GraphMap())
        var mapList: LazyListState? = null
        var shown by mutableStateOf(composedEntries(stack.entries, null))
        val holder = mutableStateOf<androidx.compose.runtime.saveable.SaveableStateHolder?>(null)
        setContent {
            val h = rememberSaveableStateHolder()
            holder.value = h
            NavEntries(shown, h) { e -> if (e.screen is Screen.GraphMap) mapList = rememberLazyListState() }
        }
        mapList!!.requestScrollToItem(9)
        val closed = stack.top.id
        stack.pop()
        holder.value!!.removeState(closed)
        shown = composedEntries(stack.entries, null)
        frame()
        // Opened again from the rail: a new entry, so a fresh map.
        stack.push(Screen.GraphMap())
        shown = composedEntries(stack.entries, null)
        frame()
        assertEquals(0, mapList!!.firstVisibleItemIndex)
    }
}

/** No UI nodes: these tests compose state only. */
private object NoNodes : AbstractApplier<Unit>(Unit) {
    override fun insertTopDown(index: Int, instance: Unit) {}
    override fun insertBottomUp(index: Int, instance: Unit) {}
    override fun remove(index: Int, count: Int) {}
    override fun move(from: Int, to: Int, count: Int) {}
    override fun onClear() {}
}

@OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
private class Headless(
    val test: TestScope, val clock: BroadcastFrameClock, val composition: Composition, val recomposer: Recomposer,
) {
    fun setContent(content: @androidx.compose.runtime.Composable () -> Unit) = composition.setContent(content)

    /**
     * Applies the state changes and runs recomposition until the recomposer is idle. Other desktop
     * tests start Compose's global snapshot manager, which can deliver this test's apply
     * notification from its own thread a moment later, so one pass is not always enough: the
     * frame repeats while the recomposer has work, and waits briefly for a late notification.
     */
    fun frame() {
        Snapshot.sendApplyNotifications()
        test.advanceUntilIdle()
        clock.sendFrame(0L)
        test.advanceUntilIdle()
        val start = kotlin.time.TimeSource.Monotonic.markNow()
        var quiet = 0
        // Settle: at least 20 ms and 200 quiet passes in a row, at most 2 s.
        while (start.elapsedNow() < kotlin.time.Duration.parse("2s") &&
            (quiet < 200 || start.elapsedNow() < kotlin.time.Duration.parse("20ms"))) {
            Snapshot.sendApplyNotifications()
            test.advanceUntilIdle()
            if (recomposer.hasPendingWork) {
                clock.sendFrame(0L)
                test.advanceUntilIdle()
                quiet = 0
            } else {
                quiet++
            }
        }
    }
}

private fun runHeadless(block: Headless.() -> Unit) = runTest {
    val clock = BroadcastFrameClock()
    withContext(clock) {
        val recomposer = Recomposer(coroutineContext)
        val job = launch { recomposer.runRecomposeAndApplyChanges() }
        val composition = Composition(NoNodes, recomposer)
        try {
            Headless(this@runTest, clock, composition, recomposer).block()
        } finally {
            composition.dispose()
            recomposer.cancel()
            job.cancel()
        }
    }
}
