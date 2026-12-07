package io.most.shared

import kotlinx.coroutines.launch
import kotlinx.coroutines.test.runTest
import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class AppForegroundTest {
    @AfterTest
    fun visibleAgain() = AppForeground.set(true)

    @Test
    fun aRefreshLoopWaitsWhileTheAppIsInTheBackground() = runTest {
        AppForeground.await() // visible until the platform reports otherwise
        AppForeground.set(false)
        var resumed = false
        val job = launch { AppForeground.await(); resumed = true }
        testScheduler.advanceUntilIdle()
        assertFalse(resumed)
        AppForeground.set(true)
        job.join()
        assertTrue(resumed)
    }
}
