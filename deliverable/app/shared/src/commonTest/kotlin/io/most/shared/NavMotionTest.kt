package io.most.shared

import androidx.compose.runtime.MonotonicFrameClock
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestCoroutineScheduler
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The slide between screens always comes to rest (views.md "Opening screens"). */
@OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
class NavMotionTest {
    private fun stack() = BackStack(Screen.Hub, Screen.Channel(42, "Alice"))

    private fun NavMotion.assertAtRest(stack: BackStack) {
        assertNull(transition(), "a transition is still on screen")
        assertEquals(stack.entries.toList(), settled)
        assertNull(gesture)
        assertFalse(gestureActive)
        assertEquals(1f, openNow())
    }

    @Test
    fun aCancelledGestureSettlesTheScreenBackInPlace() = runFrames {
        val stack = stack()
        val motion = NavMotion(stack)
        motion.gestureProgress(0.05f)
        assertNotNull(motion.gesture)
        assertEquals(0.95f, motion.openNow(), 0.001f)
        motion.gestureCancelled()
        motion.assertAtRest(stack)
        assertEquals(2, stack.size)
    }

    @Test
    fun aGestureCancelWhoseAnimationIsInterruptedStillSettles() = runFrames {
        val stack = stack()
        val motion = NavMotion(stack)
        motion.gestureProgress(0.3f)
        val cancel = launch { motion.gestureCancelled() }
        advanceTimeBy(40)
        // Something else moves the slide mid-way: the cancel's animation is interrupted.
        motion.open.snapTo(0.5f)
        cancel.join()
        motion.assertAtRest(stack)
    }

    @Test
    fun aCommittedGesturePopsAndSettles() = runFrames {
        val stack = stack()
        val motion = NavMotion(stack)
        var gone = emptySet<Long>()
        motion.onGone = { gone = it }
        val chat = stack.top.id
        motion.gestureProgress(0.4f)
        motion.gestureCommitted()
        motion.play(motion.pending()!!, stack.entries.toList())
        motion.assertAtRest(stack)
        assertEquals(1, stack.size)
        assertEquals(setOf(chat), gone)
    }

    @Test
    fun anInterruptedSlideStillComesToRest() = runFrames {
        val stack = stack()
        val motion = NavMotion(stack)
        stack.pop()
        val play = launch { motion.play(motion.pending()!!, stack.entries.toList()) }
        advanceTimeBy(60)
        // The interruption that used to leave the screen part-way, forever.
        motion.open.snapTo(0.95f)
        play.join()
        motion.assertAtRest(stack)
    }

    @Test
    fun aCancelledSlideCoroutineStillComesToRest() = runFrames {
        val stack = stack()
        val motion = NavMotion(stack)
        stack.push(Screen.Profile(7))
        val play = launch { motion.play(motion.pending()!!, stack.entries.toList()) }
        advanceTimeBy(100)
        assertNotNull(motion.transition())
        play.cancel()
        play.join()
        motion.assertAtRest(stack)
    }

    @Test
    fun aSecondBackGestureDuringTheSlideDoesNotTakeItOver() = runFrames {
        val stack = stack()
        val motion = NavMotion(stack)
        motion.gestureProgress(0.2f)
        motion.gestureCommitted()
        val play = launch { motion.play(motion.pending()!!, stack.entries.toList()) }
        advanceTimeBy(100)
        val before = motion.open.value
        // A second swipe right away: it neither moves nor freezes the closing screen.
        motion.gestureProgress(0.05f)
        assertTrue(motion.open.isRunning)
        assertTrue(motion.open.value != 0.95f && motion.open.value <= before)
        play.join()
        // Its end has nothing left to close.
        motion.gestureCommitted()
        motion.assertAtRest(stack)
        assertEquals(1, stack.size)
    }

    @Test
    fun theWatchdogSettlesAGestureThatNeverFinishes() = runFrames {
        val stack = stack()
        val motion = NavMotion(stack)
        motion.gestureProgress(0.05f)
        val watch = launch { motion.watch() }
        advanceTimeBy(NavGestureStaleMs - 100)
        runCurrent()
        assertNotNull(motion.gesture, "a gesture held still is left alone for a while")
        advanceTimeBy(200)
        runCurrent()
        motion.assertAtRest(stack)
        assertEquals(2, stack.size)
        watch.cancel()
    }

    @Test
    fun theWatchdogSettlesASlideThatNeverPlays() = runFrames {
        val stack = stack()
        val motion = NavMotion(stack)
        var gone = emptySet<Long>()
        motion.onGone = { gone = it }
        val chat = stack.top.id
        stack.pop()
        val watch = launch { motion.watch() }
        advanceTimeBy(NavSettleTimeoutMs - 100)
        runCurrent()
        assertNotNull(motion.transition())
        advanceTimeBy(200)
        runCurrent()
        motion.assertAtRest(stack)
        assertEquals(setOf(chat), gone)
        watch.cancel()
    }

    @Test
    fun runPlaysEveryChangeToRest() = runFrames {
        val stack = stack()
        val motion = NavMotion(stack)
        val run = launch { motion.run() }
        runCurrent()
        stack.push(Screen.Profile(7))
        androidx.compose.runtime.snapshots.Snapshot.sendApplyNotifications()
        advanceTimeBy(100)
        // Back while the profile is still sliding in: both changes end at rest.
        stack.pop()
        stack.pop()
        androidx.compose.runtime.snapshots.Snapshot.sendApplyNotifications()
        advanceTimeBy(1000)
        motion.assertAtRest(stack)
        run.cancel()
    }
}

/** Frames every 16 ms of the test's virtual time, so animations run in [runTest]. */
@OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
private class TestFrames(private val scheduler: TestCoroutineScheduler) : MonotonicFrameClock {
    override suspend fun <R> withFrameNanos(onFrame: (Long) -> R): R {
        delay(16)
        return onFrame(scheduler.currentTime * 1_000_000)
    }
}

/** A test whose coroutines, launched ones included, have [TestFrames] as their frame clock. */
@OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
private fun runFrames(block: suspend TestScope.() -> Unit) {
    val scheduler = TestCoroutineScheduler()
    runTest(StandardTestDispatcher(scheduler) + TestFrames(scheduler)) {
        block()
        advanceUntilIdle()
    }
}
