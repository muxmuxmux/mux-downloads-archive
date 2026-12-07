package io.most.app.steam

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.withTimeoutOrNull
import java.io.IOException

// An expired request can be handled by the connection worker. Cancellation of the worker still propagates.
internal suspend fun <T : Any> awaitSteamRequest(
    operation: String,
    timeoutMs: Long,
    block: suspend CoroutineScope.() -> T,
): T = withTimeoutOrNull(timeoutMs, block) ?: throw IOException("Steam $operation timed out")
