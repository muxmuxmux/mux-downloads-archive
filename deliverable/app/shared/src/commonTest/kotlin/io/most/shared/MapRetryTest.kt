package io.most.shared

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.currentTime
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

@OptIn(ExperimentalCoroutinesApi::class)
class MapRetryTest {
    @Test
    fun failsAtMostFourTimesWithExponentialBackoff() = runTest {
        val attempts = mutableListOf<Long>()
        val result = retryMapRequest<String> {
            attempts += currentTime
            null
        }
        assertNull(result)
        assertEquals(listOf(0L, 1_000L, 3_000L, 7_000L), attempts)
    }

    @Test
    fun theFirstSuccessfulResponseEndsTheRetries() = runTest {
        var attempts = 0
        val result = retryMapRequest {
            attempts++
            if (attempts == 1) error("Unavailable")
            emptyList<String>()
        }
        assertEquals(emptyList<String>(), result)
        assertEquals(2, attempts)
        assertEquals(1_000L, currentTime)
    }

    @Test
    fun leavingTheViewportCancelsPendingRetries() = runTest {
        var attempts = 0
        val request = launch {
            retryMapRequest<String> {
                attempts++
                null
            }
        }
        runCurrent()
        request.cancelAndJoin()
        advanceUntilIdle()
        assertEquals(1, attempts)
    }
}
