package io.most.shared

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.Channel.Factory.CONFLATED
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlin.concurrent.Volatile

/**
 * The last hub list shown, kept so that opening the app draws the hub at once from it while the
 * core answers (views.md "Opening the app"). It lives in memory for the life of the process, so a
 * reopened screen needs no file, and in one file in the app's private storage for a cold start.
 */
object HubSnapshot {
    /** One shown hub: the rows, the unfiltered rows the rail counts from, and the rail's accounts and labels. */
    @Serializable
    data class Entry(
        val threads: List<Thread> = emptyList(),
        val allThreads: List<Thread> = emptyList(),
        val accounts: List<Account> = emptyList(),
        val labels: List<Label> = emptyList(),
    ) {
        companion object {
            /** Keeps only the first screen of each list: a start needs no more, and the file stays small. */
            fun firstScreen(threads: List<Thread>, allThreads: List<Thread>, accounts: List<Account>, labels: List<Label>) =
                Entry(threads.take(FIRST_SCREEN_ROWS), allThreads.take(FIRST_SCREEN_ROWS), accounts, labels)
        }
    }

    /** How many rows a start shows from the snapshot and asks the core for first: more than a tall screen holds. */
    const val FIRST_SCREEN_ROWS = 40

    /** Reads and writes the snapshot file; set by the platform. Null keeps the snapshot in memory only. */
    interface Storage {
        fun read(): String?
        fun write(text: String)
    }

    @Volatile
    var storage: Storage? = null

    /** The snapshot, once loaded; observable from composition. */
    var entry by mutableStateOf<Entry?>(null)
        private set

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    private val pending = Channel<Entry>(CONFLATED)
    @Volatile
    private var started = false

    /** Loads the file in the background, at process start, so it is ready before the first frame. */
    fun preload() {
        if (started) return
        started = true
        scope.launch {
            val text = runCatching { storage?.read() }.getOrNull()
            val loaded = text?.let { runCatching { MostJson.decodeFromString(Entry.serializer(), it) }.getOrNull() }
            if (entry == null && loaded != null) entry = loaded
            // Writes go to the file at most every few seconds; the hub refreshes up to twice a second
            // while history syncs, and the latest list is all a start needs.
            for (e in pending) {
                runCatching { storage?.write(MostJson.encodeToString(Entry.serializer(), e)) }
                delay(WRITE_INTERVAL_MS)
            }
        }
    }

    /** Records the hub just shown, from a fresh answer of the core. */
    fun save(e: Entry) {
        entry = e
        pending.trySend(e)
    }

    private const val WRITE_INTERVAL_MS = 5_000L
}

/** The hub's start-up timing, for the platform's log (counts only, never content). */
object HubTiming {
    /** Called once per process when the hub first shows rows: how many, and whether from the snapshot. */
    @Volatile
    var report: (rows: Int, fromSnapshot: Boolean) -> Unit = { _, _ -> }
    @Volatile
    private var reportedSnapshot = false
    @Volatile
    private var reportedFresh = false

    internal fun shown(rows: Int, fromSnapshot: Boolean) {
        if (fromSnapshot) {
            if (reportedSnapshot || reportedFresh) return
            reportedSnapshot = true
        } else {
            if (reportedFresh) return
            reportedFresh = true
        }
        report(rows, fromSnapshot)
    }
}
