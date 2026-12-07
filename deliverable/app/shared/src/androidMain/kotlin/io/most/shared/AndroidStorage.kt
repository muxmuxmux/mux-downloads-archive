package io.most.shared

import android.content.Context
import android.os.FileObserver
import android.system.ErrnoException
import android.system.Os
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import java.io.File
import java.nio.file.Path

internal enum class StorageGroup(val label: String) {
    Reclaimable("Reclaimable cache"),
    App("Installed app"),
    Retained("Retained and other files"),
    Models("On-device models"),
}

internal enum class StorageCategory(val label: String, val detail: String = "", val group: StorageGroup = StorageGroup.Retained) {
    App("App package and native files", group = StorageGroup.App),
    Database("Messages and app databases", "SQLite files, including journals"),
    Graph("Graph", "SQLite files shared by Graph sources"),
    Media("Retained media and blobs", "Attachments, photos, and avatars in the app store"),
    Tiles("Map tiles", group = StorageGroup.Reclaimable),
    Previews("Link-preview text", group = StorageGroup.Reclaimable),
    LinkImages("Link-preview images", group = StorageGroup.Reclaimable),
    EmailAttachments("Recoverable email attachments", group = StorageGroup.Reclaimable),
    Thumbnails("Notification thumbnails"),
    Models("On-device models", group = StorageGroup.Models),
    ClosedLogs("Closed diagnostic logs", group = StorageGroup.Reclaimable),
    ActiveLogs("Active and other logs"),
    Staging("Picked and staged files"),
    Temporary("Other temporary files"),
    Other("Other private app files"),
}

internal data class StorageUsage(val category: StorageCategory, val count: Int, val bytes: Long)
internal data class StorageInventory(val usage: List<StorageUsage>, val complete: Boolean)

fun startStorageCache(context: Context) {
    runCatching { AndroidStorage.get(context).watchLogs() }
}

internal class AndroidStorage private constructor(context: Context) {
    private val cacheDir = context.cacheDir.toPath().toAbsolutePath().normalize()
    private val dataDir = context.dataDir.toPath().toAbsolutePath().normalize()
    private val coreDir = context.filesDir.toPath().toAbsolutePath().normalize().resolve("most")
    private val prefs = context.getSharedPreferences("storage", Context.MODE_PRIVATE)
    private val appPaths = context.applicationInfo.let { info ->
        (listOfNotNull(info.sourceDir, info.nativeLibraryDir) + info.splitSourceDirs.orEmpty())
            .map { File(it).toPath().toAbsolutePath().normalize() }.distinct()
    }
    private val logsDir = coreDir.resolve("logs")
    private val storageScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val refreshes = Channel<Unit>(Channel.CONFLATED)
    private var observer: FileObserver? = null

    val tiles = CacheBucket(cacheDir.resolve("tiles"), Regex("[0-9]+/[0-9]+/[0-9]+\\.png"))
    val previews = CacheBucket(cacheDir.resolve("linkpreviews"), Regex("og-[0-9a-f]{1,8}"))
    val linkImages = CacheBucket(cacheDir.resolve("linkimages"), Regex("[0-9a-f]{1,8}-[0-9]+"))
    val emailAttachments = CacheBucket(cacheDir.resolve("email-attachments"), emailAttachmentKey, temporary = false)
    val emailAttachmentExtraction = coreDir.resolve("email-attachment-stage")
    val emailAttachmentShares = AttachmentShareStore(cacheDir.resolve("email-attachment-shares"))
    private class AttachmentOperation(val lock: Mutex = Mutex(), var holders: Int = 0)
    private val attachmentOperations = mutableMapOf<Pair<Long, String>, AttachmentOperation>()
    private val closedLogs = CacheBucket(logsDir, Regex("most\\.log\\.(1|closed-[0-9]+)"), temporary = false)

    val budget = CacheBudget(
        listOf(tiles, previews, linkImages, emailAttachments, closedLogs),
        load = {
            initialCacheLimit(
                prefs.getInt("unified.limit", 0),
                listOf("tiles", "linkpreviews", "linkimages").map { prefs.getInt("$it.limit", 0) },
            )
        },
        save = { prefs.edit().putInt("unified.limit", it).commit() },
    )

    @Synchronized fun watchLogs() {
        if (observer != null) return
        observer = object : FileObserver(logsDir.toFile(), MOVED_TO) {
            override fun onEvent(event: Int, path: String?) {
                if (path != null && closedLogs.isOwned(logsDir.resolve(path))) refreshes.trySend(Unit)
            }
        }.also { it.startWatching() }
        storageScope.launch {
            runCatching { clearInterruptedAttachmentExtractions(emailAttachmentExtraction) }
            runCatching { emailAttachmentShares.cleanup() }
            budget.refresh()
            for (request in refreshes) budget.refresh()
        }
    }

    suspend fun <T> withEmailAttachment(itemId: Long, part: String, action: suspend () -> T): T {
        val key = itemId to part
        val operation = synchronized(attachmentOperations) {
            attachmentOperations.getOrPut(key) { AttachmentOperation() }.also { it.holders++ }
        }
        try {
            return operation.lock.withLock { action() }
        } finally {
            synchronized(attachmentOperations) {
                if (--operation.holders == 0) attachmentOperations.remove(key)
            }
        }
    }

    fun releaseAttachment(action: () -> Unit) {
        storageScope.launch { runCatching { action() } }
    }

    suspend fun inventory(): StorageInventory = withContext(Dispatchers.IO) {
        val counts = IntArray(StorageCategory.entries.size)
        val sizes = LongArray(StorageCategory.entries.size)
        val seen = HashSet<Any>()
        var statComplete = true
        fun record(file: StorageFile, category: StorageCategory) {
            val stat = try {
                Os.lstat(file.path.toString())
            } catch (error: ErrnoException) {
                if (error.errno != android.system.OsConstants.ENOENT) statComplete = false
                return
            }
            if (stat.st_nlink > 1 && !seen.add(stat.st_dev to stat.st_ino)) return
            counts[category.ordinal]++
            sizes[category.ordinal] += file.size
        }
        var complete = walkStorage(dataDir, { ensureActive() }) { record(it, category(it.path)) }
        for (path in appPaths.filterNot { it.startsWith(dataDir) }) {
            if (!walkStorage(path, { ensureActive() }) { record(it, StorageCategory.App) }) complete = false
        }
        val usage = StorageCategory.entries.map { StorageUsage(it, counts[it.ordinal], sizes[it.ordinal]) }
            .sortedWith(compareByDescending<StorageUsage> { it.bytes }.thenBy { it.category.ordinal })
        StorageInventory(usage, complete && statComplete)
    }

    private fun category(path: Path): StorageCategory {
        if (appPaths.any { path.startsWith(it) }) return StorageCategory.App
        if (path.startsWith(coreDir) && path != coreDir) {
            val top = coreDir.relativize(path).getName(0).toString()
            return when {
                top in graphFiles -> StorageCategory.Graph
                top in mainDbFiles -> StorageCategory.Database
                top == "blobs" -> StorageCategory.Media
                top == "models" -> StorageCategory.Models
                top == "logs" -> if (closedLogs.isOwned(path)) StorageCategory.ClosedLogs else StorageCategory.ActiveLogs
                top == "email-attachment-stage" -> StorageCategory.Staging
                top == "cache" -> StorageCategory.Temporary
                else -> StorageCategory.Other
            }
        }
        if (path.startsWith(cacheDir) && path != cacheDir) {
            return when (cacheDir.relativize(path).getName(0).toString()) {
                "tiles" -> if (tiles.isOwned(path)) StorageCategory.Tiles else StorageCategory.Temporary
                "linkpreviews" -> if (previews.isOwned(path)) StorageCategory.Previews else StorageCategory.Temporary
                "linkimages" -> if (linkImages.isOwned(path)) StorageCategory.LinkImages else StorageCategory.Temporary
                "email-attachments" -> if (emailAttachments.isOwned(path)) StorageCategory.EmailAttachments else StorageCategory.Temporary
                "email-attachment-shares" -> StorageCategory.Staging
                "notif" -> StorageCategory.Thumbnails
                "picked" -> StorageCategory.Staging
                else -> StorageCategory.Temporary
            }
        }
        return when (dataDir.relativize(path).getName(0).toString()) {
            "databases" -> StorageCategory.Database
            "code_cache" -> StorageCategory.Temporary
            else -> if (path.startsWith(coreDir.resolveSibling("speech")) || path.startsWith(coreDir.resolveSibling("opus")) ||
                path.startsWith(coreDir.resolveSibling("voiceclone-model")) ||
                // The mux voices (talk-mode.md "mux voices").
                path.startsWith(coreDir.resolveSibling("voices"))) {
                StorageCategory.Models
            } else StorageCategory.Other
        }
    }

    companion object {
        private val graphFiles = sqliteFiles("graph.db")
        // The MCP server's own database (mcp-server.md) counts with the main database.
        private val mainDbFiles = sqliteFiles("most.db") + sqliteFiles("mcp.db")
        private fun sqliteFiles(name: String) = setOf(name, "$name-wal", "$name-shm", "$name-journal")

        @Volatile private var instance: AndroidStorage? = null
        fun get(context: Context): AndroidStorage = instance ?: synchronized(this) {
            instance ?: AndroidStorage(context.applicationContext).also { instance = it }
        }
    }
}
