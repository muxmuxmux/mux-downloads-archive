package io.most.app

import android.app.job.JobInfo
import android.app.job.JobScheduler
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.PersistableBundle
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import android.system.ErrnoException
import android.system.OsConstants
import androidx.activity.ComponentActivity
import androidx.activity.result.contract.ActivityResultContracts
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.lifecycleScope
import io.most.shared.*
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File
import java.io.InputStream

private const val Access = Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION

internal class AndroidArchiveSchedules(private val activity: ComponentActivity) {
    // Register the picker during construction, but resolve the scheduler after Android attaches the Activity.
    private val scheduler by lazy(LazyThreadSafetyMode.NONE) { AndroidArchiveScheduler.get(activity) }
    private val picker = activity.registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        val intent = result.data ?: return@registerForActivityResult
        val tree = intent.data ?: return@registerForActivityResult
        activity.lifecycleScope.launch {
            runCatching { scheduler.acceptFolder(tree, intent.flags) }
                .onFailure { if (it is CancellationException) throw it else scheduler.folderPickerFailed() }
        }
    }

    fun bind() {
        val controller = object : ArchiveScheduleController by scheduler {
            override fun chooseFolder() {
                runCatching {
                    picker.launch(Intent(Intent.ACTION_OPEN_DOCUMENT_TREE).addFlags(Access or
                        Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION or Intent.FLAG_GRANT_PREFIX_URI_PERMISSION))
                }.onFailure { scheduler.folderPickerFailed() }
            }
        }
        ArchiveScheduleHook.controller = controller
        activity.lifecycle.addObserver(object : DefaultLifecycleObserver {
            override fun onDestroy(owner: LifecycleOwner) {
                if (ArchiveScheduleHook.controller === controller) ArchiveScheduleHook.controller = null
            }
        })
        activity.lifecycleScope.launch { scheduler.refreshOnStartup() }
    }
}

internal class AndroidArchiveScheduler private constructor(private val context: Context) : ArchiveScheduler(AndroidCore) {
    companion object {
        const val JobId = ScheduledBackup.PeriodicJobId
        const val WakeKey = "mux_archive_wake_at"
        @Volatile private var instance: AndroidArchiveScheduler? = null

        fun get(context: Context): AndroidArchiveScheduler = instance ?: synchronized(this) {
            instance ?: AndroidArchiveScheduler(context.applicationContext).also { instance = it }
        }
    }

    private val settings = context.getSharedPreferences("mux_archive_schedules", Context.MODE_PRIVATE)
    private val jobs get() = context.getSystemService(JobScheduler::class.java)
    private var desiredWake: Long? = null
    private var running = false

    override fun load(): ArchiveScheduleRecord {
        settings.getString("record", null)?.let { return MostJson.decodeFromString<ArchiveScheduleRecord>(it) }
        val legacy = ScheduledBackup.get(context) ?: return ArchiveScheduleRecord()
        val now = now()
        val last = legacy.lastSuccess.takeIf { it > 0 }
        val due = if (legacy.firstRunPending) now else
            (last ?: legacy.firstRunFinishedAt.takeIf { it > 0 } ?: now) + ArchiveWeekMillis
        return ArchiveScheduleRecord(
            folder = legacy.tree,
            exporting = ArchiveScheduleSlot(
                due = due.takeIf { legacy.unified && !legacy.needsAttention && !legacy.pendingWrite },
                success = last,
                message = if (legacy.needsAttention || legacy.pendingWrite) "Review the previous folder before enabling the schedule." else "",
            ),
            keep = legacy.keep,
            previousDigests = legacy.copies.map { it.digest }.toSet(),
        ).also(::save)
    }

    override fun hasPreviousExportKey(): Boolean =
        runCatching { !ScheduledBackup.get(context)?.wrappedCode.isNullOrEmpty() }.getOrDefault(false)

    override suspend fun revealPreviousExportKey(): String? =
        if (withContext(kotlinx.coroutines.Dispatchers.IO) { hasPreviousExportKey() }) ScheduledBackup.reveal(context) else null

    override fun save(record: ArchiveScheduleRecord) {
        check(settings.edit().putString("record", MostJson.encodeToString(ArchiveScheduleRecord.serializer(), record)).commit())
    }

    override fun folder(id: String): ArchiveScheduleFolder = AndroidArchiveFolder(context, Uri.parse(id))

    override fun stage(): File = java.nio.file.Files.createTempDirectory(
        context.cacheDir.toPath(), "archive-schedule-",
    ).resolve("stage.mux").toFile()

    override fun chooseFolder() = Unit

    suspend fun acceptFolder(tree: Uri, flags: Int) {
        withContext(kotlinx.coroutines.Dispatchers.IO) {
            val resolver = context.contentResolver
            if (!resolver.persistedUriPermissions.any { it.uri == tree && it.isReadPermission && it.isWritePermission }) {
                check(flags and Access == Access)
                resolver.takePersistableUriPermission(tree, Access)
            }
            setFolder(tree.toString())
        }
    }

    fun folderPickerFailed() = folderSelectionFailed("Choose a folder that grants persistent read and write access.")

    suspend fun refreshOnStartup() {
        try {
            rearm()
            refresh()
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (_: Exception) {
            folderSelectionFailed("Schedule settings could not be refreshed. Open the settings again to retry.")
        }
    }

    @Synchronized override fun wake(at: Long?) {
        desiredWake = at
        if (!running) arm()
    }

    @Synchronized fun started() { running = true }

    @Synchronized fun finished() {
        running = false
        runCatching { arm(replaceCompleted = true) }.onFailure {
            folderSelectionFailed("Android could not queue the next archive check. Open schedule settings to retry.")
        }
    }

    @Synchronized fun stopped() { running = false }

    private fun arm(replaceCompleted: Boolean = false) {
        val target = ComponentName(context, ScheduledBackupJob::class.java)
        jobs.getPendingJob(ScheduledBackup.FirstJobId)?.takeIf { it.service == target }?.let { jobs.cancel(it.id) }
        val pending = jobs.getPendingJob(JobId)
        check(pending == null || pending.service == target)
        val at = desiredWake
        if (at == null) {
            if (pending != null) jobs.cancel(JobId)
        } else if (replaceCompleted || pending == null || pending.isPeriodic || pending.extras.getLong(WakeKey, -1) != at) {
            val job = JobInfo.Builder(JobId, target).setPersisted(true)
                .setMinimumLatency((at - now()).coerceAtLeast(0))
                .setExtras(PersistableBundle().apply { putLong(WakeKey, at) }).build()
            check(jobs.schedule(job) == JobScheduler.RESULT_SUCCESS) { "Android could not queue the archive schedule." }
        }
    }
}

internal class AndroidArchiveFolder(
    private val context: Context,
    private val tree: Uri,
    transientGrant: Boolean = false,
) : ArchiveScheduleFolder {
    private val resolver = context.contentResolver
    private val folder = if (transientGrant) ScheduledBackup.writableFolder(context, tree) else ScheduledBackup.folder(context, tree)
    override val label = ScheduledBackup.identity(folder, tree)?.let {
        ScheduledBackup.documentName(context, folder, it)
    } ?: "Selected Android folder"

    private suspend fun <T> listed(block: suspend () -> T): T =
        retryFolderLoading({ (it as? ScheduledBackup.UncertainDestination)?.reason == FolderListingFailure.Loading }, block)

    override suspend fun entries(): List<ArchiveFolderEntry> = listed {
        val columns = arrayOf(Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME, Document.COLUMN_MIME_TYPE,
            Document.COLUMN_SIZE, Document.COLUMN_LAST_MODIFIED, Document.COLUMN_FLAGS)
        val child = DocumentsContract.buildChildDocumentsUriUsingTree(tree, DocumentsContract.getTreeDocumentId(tree))
        checkNotNull(resolver.query(child, columns, null, null, null)).use { rows ->
            check(!rows.extras.containsKey(DocumentsContract.EXTRA_ERROR))
            if (rows.extras.getBoolean(DocumentsContract.EXTRA_LOADING, false)) {
                throw ScheduledBackup.UncertainDestination(FolderListingFailure.Loading)
            }
            val entries = mutableListOf<ArchiveFolderEntry>()
            val ids = mutableSetOf<String>()
            while (rows.moveToNext()) {
                check(ids.size < 4096)
                val id = checkNotNull(rows.getString(0))
                check(ids.add(id))
                if (rows.getString(2) == Document.MIME_TYPE_DIR) continue
                val uri = DocumentsContract.buildDocumentUriUsingTree(tree, id)
                val entry = ArchiveFolderEntry(uri.toString(), checkNotNull(rows.getString(1)),
                    rows.getLong(3).takeIf { !rows.isNull(3) && it >= 0 }, rows.getLong(4),
                    readable = rows.getInt(5) and Document.FLAG_VIRTUAL_DOCUMENT == 0)
                entries += entry
            }
            entries
        }
    }

    private fun checked(entry: ArchiveFolderEntry): Uri {
        val uri = Uri.parse(entry.id)
        ScheduledBackup.checkChild(context, tree, folder, uri)
        val identity = checkNotNull(ScheduledBackup.identity(uri, tree))
        check(ScheduledBackup.documentName(context, uri, identity) == entry.name)
        return uri
    }

    override fun open(entry: ArchiveFolderEntry): InputStream =
        checkNotNull(resolver.openInputStream(checked(entry)))

    override suspend fun publish(
        name: String, draft: File, fingerprint: ArchiveFingerprint,
        verify: suspend (ArchiveFolderEntry) -> Unit,
    ): ArchiveFolderEntry {
        val known = listed { ScheduledBackup.queryChildren(context, tree) }
        val parent = checkNotNull(ScheduledBackup.identity(folder, tree))
        val pendingName = "pending-$name.part"
        var cleanup: ArchiveFolderEntry? = null
        var writeStarted = false
        suspend fun identify(uri: Uri, expected: String): ArchiveFolderEntry {
            val id = checkNotNull(ScheduledBackup.identity(uri, tree))
            check(isNewBackupDestination(id, parent, known, emptySet(), expected,
                ScheduledBackup.documentName(context, uri, id)))
            ScheduledBackup.checkChild(context, tree, folder, uri)
            return entries().single {
                ScheduledBackup.identity(Uri.parse(it.id), tree) == id && it.name == expected
            }
        }
        try {
            val uri = checkNotNull(DocumentsContract.createDocument(resolver, folder, "application/octet-stream", pendingName))
            val pending = identify(uri, pendingName)
            cleanup = pending
            val canRename = ScheduledBackup.flags(context, uri) and Document.FLAG_SUPPORTS_RENAME != 0
            val target = if (canRename) pending else {
                check(removeEmpty(pending))
                cleanup = null
                identify(checkNotNull(DocumentsContract.createDocument(resolver, folder, "application/octet-stream", name)), name)
                    .also { cleanup = it }
            }
            val targetUri = checked(target)
            checkNotNull(resolver.openOutputStream(targetUri, "w")).use { output ->
                writeStarted = true
                check(draft.inputStream().use { it.copyArchiveTo(output) } == fingerprint)
            }
            if (!canRename) {
                val finished = identify(targetUri, name)
                verify(finished)
                return finished
            }
            verify(target)
            val renamed = checkNotNull(DocumentsContract.renameDocument(resolver, targetUri, name))
            cleanup = null
            val finished = identify(renamed, name)
            cleanup = finished
            verify(finished)
            return finished
        } catch (error: Exception) {
            withContext(NonCancellable) {
                cleanup?.let {
                    if (!writeStarted || !deleteOwned(OwnedArchive(it, fingerprint))) removeEmpty(it)
                }
            }
            val errno = ((error as? ErrnoException) ?: (error.cause as? ErrnoException))?.errno
            if (errno == OsConstants.ENOSPC || errno == OsConstants.EDQUOT) {
                throw CoreError("", "archive_disk_full")
            }
            if (errno == OsConstants.EFBIG) throw CoreError("", "destination_file_too_large")
            throw error
        }
    }

    override suspend fun confirmedMissing(entry: ArchiveFolderEntry): Boolean =
        ScheduledBackup.documentPresence(context, tree, Uri.parse(entry.id)) == BackupDocumentPresence.ConfirmedMissing

    private suspend fun removeEmpty(entry: ArchiveFolderEntry): Boolean = safely {
        val uri = checked(entry)
        val id = checkNotNull(ScheduledBackup.identity(uri, tree))
        check(id in listed { ScheduledBackup.queryChildren(context, tree) })
        check(ScheduledBackup.flags(context, uri) and Document.FLAG_SUPPORTS_DELETE != 0)
        check(open(entry).use { it.read() } == -1)
        check(DocumentsContract.deleteDocument(resolver, uri))
        check(id !in listed { ScheduledBackup.queryChildren(context, tree) })
        true
    }

    override suspend fun deleteOwned(archive: OwnedArchive): Boolean = safely {
        val entry = archive.entry
        val uri = checked(entry)
        check(entries().any {
            it.id == entry.id && it.name == entry.name &&
                (entry.modified == 0L || it.modified == entry.modified) &&
                (entry.bytes == null || it.bytes == entry.bytes)
        })
        check(ScheduledBackup.flags(context, uri) and Document.FLAG_SUPPORTS_DELETE != 0)
        check(open(entry).use { it.copyArchive() } == archive.fingerprint)
        check(DocumentsContract.deleteDocument(resolver, uri))
        true
    }

    private suspend fun safely(action: suspend () -> Boolean): Boolean = try {
        action()
    } catch (cancelled: CancellationException) {
        throw cancelled
    } catch (_: Exception) {
        false
    }
}
