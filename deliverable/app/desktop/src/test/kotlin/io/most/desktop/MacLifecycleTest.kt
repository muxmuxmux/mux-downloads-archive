package io.most.desktop

import kotlin.test.Test
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class MacLifecycleTest {
    @Test
    fun quittingStopsTheHostUnlessItLaunchesAtLogin() {
        assertTrue(MacLifecycle.stopsHostOnQuit(launchAtLogin = false, synthetic = false))
        assertFalse(MacLifecycle.stopsHostOnQuit(launchAtLogin = true, synthetic = false))
        // Synthetic test hosts are owned by their harness.
        assertFalse(MacLifecycle.stopsHostOnQuit(launchAtLogin = false, synthetic = true))
    }

    @Test
    fun theWindowKeepsStartingAnUnreachableHostUntilPaused() {
        assertTrue(MacLifecycle.relaunchDue(lastLaunchMs = 0, nowMs = 1_000, paused = false))
        assertFalse(MacLifecycle.relaunchDue(lastLaunchMs = 1_000, nowMs = 5_000, paused = false))
        assertTrue(MacLifecycle.relaunchDue(lastLaunchMs = 1_000, nowMs = 1_000 + MacLifecycle.RELAUNCH_INTERVAL_MS, paused = false))
        assertFalse(MacLifecycle.relaunchDue(lastLaunchMs = 0, nowMs = 1_000, paused = true))
    }

    @Test
    fun aQuittingWindowNeverStartsAnotherHost() {
        // The quit stops the host, which drops the window's connection: that must not respawn it.
        assertFalse(MacLifecycle.relaunchDue(lastLaunchMs = 0, nowMs = 60_000, paused = false, quitting = true))
    }

    @Test
    fun aQuitNeverWaitsLongEnoughToHoldUpLogout() {
        // macOS gives apps several seconds at logout; the stop wait stays well inside that.
        assertTrue(MacLifecycle.STOP_WAIT_MS <= 2_000)
    }
}
