package io.most.app

/** Only the already-selected file can receive a trusted retry after a missed assisted handoff. */
internal class MetaFileGestureRecovery {
    private var startedAt: Long? = null
    var offered: Boolean = false
        private set
    var retried: Boolean = false
        private set

    fun started(now: Long) {
        startedAt = now
        offered = false
        retried = false
    }

    fun offerIfDue(now: Long): Boolean {
        val started = startedAt ?: return false
        if (offered || retried || now - started < 2_000L) return false
        offered = true
        return true
    }

    fun permitsSelectedRetry(selected: Int?, candidate: Int): Boolean =
        selected == candidate && offered && !retried

    fun trustedRetry() {
        offered = false
        retried = true
    }

    fun clear() {
        startedAt = null
        offered = false
        retried = false
    }
}

internal fun metaFileGestureGuidance(index: Int, total: Int, completed: Int): String =
    "$completed of $total files imported. The provider hasn’t delivered file $index."
