package io.most.app

/** Durable receipts and files verified during this deliberate attempt have separate lifetimes. */
internal class MetaArchiveAttemptProgress(private val reimport: Boolean) {
    private var durable: Set<Int> = emptySet()
    private var visited: Set<Int> = emptySet()
    val completed: Set<Int> get() = if (reimport) visited else durable

    fun refresh(receipts: Set<Int>) {
        durable = receipts.toSet()
        visited = visited.intersect(durable)
    }

    /** Called only after a real Core import succeeds and its durable receipt is refreshed. */
    fun confirmImported(index: Int): Boolean {
        if (index !in durable) return false
        visited = visited + index
        return true
    }
}
