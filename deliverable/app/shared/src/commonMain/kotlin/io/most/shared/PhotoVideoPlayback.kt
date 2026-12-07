package io.most.shared

/** Owns the single platform player for one Photos viewer session. Used on the UI thread. */
internal class PhotoVideoPlayback {
    private var current: Lease? = null

    fun acquire(stop: () -> Unit): Lease {
        close()
        return Lease(stop).also { current = it }
    }

    fun close() {
        current?.close()
    }

    inner class Lease internal constructor(private val stop: () -> Unit) {
        val active: Boolean get() = current === this

        fun close() {
            if (!active) return
            current = null
            stop()
        }
    }
}
