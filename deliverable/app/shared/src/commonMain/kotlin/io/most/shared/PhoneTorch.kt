package io.most.shared

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/**
 * Turns the torch off [autoOffMs] after it was last turned on (phone-tools.md "Tool catalog").
 * It shows no UI. Call it from one thread, the one [scope] runs on.
 */
class PhoneTorchAutoOff(
    private val scope: CoroutineScope,
    private val autoOffMs: Long,
    private val turnOff: (cameraId: String) -> Unit,
) {
    private var running: Pair<String, Job>? = null

    /** The torch on [cameraId] was just turned on; restarts the countdown. */
    fun started(cameraId: String) {
        val previous = running
        val job = scope.launch(start = kotlinx.coroutines.CoroutineStart.LAZY) {
            try {
                delay(autoOffMs)
            } finally {
                // A replaced countdown leaves the torch alone; only the current one turns it off.
                val current = running
                if (current != null && current.second === currentCoroutineContext()[Job]) {
                    running = null
                    turnOff(current.first)
                }
            }
        }
        running = cameraId to job
        previous?.second?.cancel()
        job.start()
    }

    /** Turns the torch off now, if this turned it on. */
    fun stop() {
        val current = running ?: return
        running = null
        current.second.cancel()
        turnOff(current.first)
    }

    val on: Boolean get() = running != null
}
