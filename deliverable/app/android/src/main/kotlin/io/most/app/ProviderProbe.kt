package io.most.app

import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeoutOrNull
import kotlin.coroutines.resume

/** A missing renderer callback is unavailable evidence, never an empty provider page. */
internal suspend fun providerProbeValue(
    timeoutMs: Long = 2_000L,
    evaluate: ((String?) -> Unit) -> Unit,
): String? = withTimeoutOrNull(timeoutMs) {
    suspendCancellableCoroutine { continuation ->
        evaluate { value -> if (continuation.isActive) continuation.resume(value.orEmpty()) }
    }
}
