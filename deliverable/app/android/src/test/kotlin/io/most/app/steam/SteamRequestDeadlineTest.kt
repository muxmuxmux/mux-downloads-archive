package io.most.app.steam

import kotlinx.coroutines.TimeoutCancellationException
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.IOException

class SteamRequestDeadlineTest {
    @Test
    fun connectionAndHistoryDeadlinesReachTheRecoverableErrorPath() = runBlocking {
        for (operation in listOf("connect", "logon", "conversation list", "history")) {
            val failure = runCatching {
                awaitSteamRequest(operation, 20) { awaitCancellation() }
            }.exceptionOrNull()
            assertTrue(failure is IOException)
            assertEquals("Steam $operation timed out", failure?.message)
        }
        assertEquals("next attempt", awaitSteamRequest("connect", 5_000) { "next attempt" })
    }

    @Test
    fun enclosingCancellationStillStopsTheWorker() = runBlocking {
        val failure = runCatching {
            withTimeout(20) {
                awaitSteamRequest("connect", 5_000) { awaitCancellation() }
            }
        }.exceptionOrNull()
        assertTrue(failure is TimeoutCancellationException)
    }
}
