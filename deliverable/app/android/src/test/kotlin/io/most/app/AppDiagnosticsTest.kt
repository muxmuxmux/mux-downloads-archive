package io.most.app

import android.app.ApplicationExitInfo
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AppDiagnosticsTest {
    @Test
    fun slowFramesAreReportedPerMinuteWithTheWorstScreen() {
        var now = 0L
        val stats = FrameStats { now }
        assertNull(stats.add(16, "Hub"))
        assertNull(stats.add(120, "Channel"))
        assertNull(stats.add(800, "CalendarDate"))
        now = FrameStats.WINDOW_MS
        val r = stats.add(16, "Hub")!!
        assertEquals(FrameStats.Report("CalendarDate", total = 4, slow = 2, frozen = 1, worstMs = 800), r)
        // A minute of smooth frames reports nothing.
        assertNull(stats.add(16, "Hub"))
        assertNull(stats.flush())
    }

    @Test
    fun aCrashKeepsItsClassesAndFramesButNotItsMessage() {
        val cause = IllegalStateException("message with alice@example.com")
        val error = RuntimeException("wrapper +1 613 555 0100", cause)
        val (cls, frames) = crashSummary(error)
        assertEquals("java.lang.RuntimeException caused by java.lang.IllegalStateException", cls)
        assertTrue(frames, frames.contains("AppDiagnosticsTest.aCrashKeepsItsClassesAndFramesButNotItsMessage"))
        assertFalse(cls + frames, (cls + frames).contains("example.com") || (cls + frames).contains("555"))
    }

    @Test
    fun onlyAbnormalExitsAreRecorded() {
        assertEquals("ANR", exitReasonLabel(ApplicationExitInfo.REASON_ANR))
        assertEquals("low memory", exitReasonLabel(ApplicationExitInfo.REASON_LOW_MEMORY))
        assertNull(exitReasonLabel(ApplicationExitInfo.REASON_USER_REQUESTED))
        assertNull(exitReasonLabel(ApplicationExitInfo.REASON_EXIT_SELF))
    }

    @Test
    fun startupDetailNamesEachPhase() {
        assertEquals("process to core open 310 ms, core open 120 ms, first hub rows at 280 ms (snapshot)",
            startupDetail(coreOpenMs = 120, coreStartAtMs = 310, hubAtMs = 280, fromSnapshot = true))
    }
}
