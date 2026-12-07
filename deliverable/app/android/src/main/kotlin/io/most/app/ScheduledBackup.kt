package io.most.app

import android.app.job.JobInfo
import android.app.job.JobScheduler
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.database.Cursor
import android.os.PersistableBundle
import android.net.Uri
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import io.most.shared.MostJson
import java.io.File
import java.time.Instant
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable

internal object ScheduledBackup {
    internal const val PeriodicJobId = 117824
    internal const val FirstJobId = 117825
    internal const val PeriodicIntervalKey = "periodic_interval_ms"
    private const val AccessFlags = Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION
    private const val MaxLedger = 20
    private val jobMutex = Mutex()
    private val control = Mutex()
    @Volatile private var writingSchedule: String? = null
    internal class UncertainDestination(val reason: FolderListingFailure = FolderListingFailure.Unconfirmed) :
        IllegalStateException()
    private class LedgerFull : IllegalStateException()
    private class DestinationCollision : IllegalStateException()

    @Serializable
    data class Schedule(
        val id: String,
        val tree: String,
        val wrappedCode: String,
        val keep: Int,
        val copies: List<VerifiedBackup> = emptyList(),
        val lastSuccess: Long = 0,
        val status: String = "",
        val needsAttention: Boolean = false,
        val pendingWrite: Boolean = false,
        val unified: Boolean = false,
        val firstRunPending: Boolean = false,
        val firstRunFinishedAt: Long = 0,
    )

    fun get(context: Context): Schedule? = prefs(context).getString("schedule", null)?.let { encoded ->
        MostJson.decodeFromString<Schedule>(encoded)
    }

    private fun prefs(context: Context) = context.getSharedPreferences("photo_backup_schedule", Context.MODE_PRIVATE)

    private fun save(context: Context, schedule: Schedule?) {
        val editor = prefs(context).edit()
        if (schedule == null) editor.remove("schedule")
        else editor.putString("schedule", MostJson.encodeToString(Schedule.serializer(), schedule))
        check(editor.commit())
    }

    private fun scheduler(context: Context): JobScheduler = context.getSystemService(JobScheduler::class.java)

    suspend fun enable(context: Context, tree: Uri, grantFlags: Int, code: String?, keep: Int) = withContext(Dispatchers.IO) {
        control.withLock {
            val previous = get(context)
            check(previous?.unified != true && keep in 1..10 && grantFlags and AccessFlags == AccessFlags)
            context.contentResolver.takePersistableUriPermission(tree, AccessFlags)
            folder(context, tree)
            val schedule = Schedule(UUID.randomUUID().toString(), tree.toString(),
                code?.let(SecretKey::wrapBackupRecoveryCode).orEmpty(), keep, unified = true, firstRunPending = true,
                status = "First backup queued.")
            save(context, schedule)
            try {
                register(context, schedule.id, PeriodicJobId)
                register(context, schedule.id, FirstJobId)
            } catch (error: Exception) {
                save(context, previous)
                cancelJobs(context, schedule.id)
                throw error
            }
        }
    }

    private fun pendingOwnJob(context: Context, jobId: Int): JobInfo? {
        val pending = scheduler(context).getPendingJob(jobId)
        check(pending == null || pending.service == ComponentName(context, ScheduledBackupJob::class.java))
        return pending
    }

    private fun cancelJobs(context: Context, generation: String? = null) {
        for (jobId in listOf(PeriodicJobId, FirstJobId)) {
            val pending = pendingOwnJob(context, jobId) ?: continue
            if (generation == null || pending.extras.getString("schedule_id") == generation) {
                scheduler(context).cancel(jobId)
            }
        }
    }

    private fun register(context: Context, id: String, jobId: Int) {
        pendingOwnJob(context, jobId)
        val builder = JobInfo.Builder(jobId, ComponentName(context, ScheduledBackupJob::class.java))
            .setExtras(PersistableBundle().apply {
                putString("schedule_id", id)
                if (jobId == PeriodicJobId) putLong(PeriodicIntervalKey, BackupIntervalMillis)
            })
            .setPersisted(true)
        if (jobId == PeriodicJobId) builder.setPeriodic(BackupIntervalMillis, BackupFlexMillis)
        check(scheduler(context).schedule(builder.build()) == JobScheduler.RESULT_SUCCESS)
    }

    // Repair interrupted registration without creating a first run for an existing schedule.
    suspend fun reconcileJob(context: Context) = withContext(Dispatchers.IO) {
        control.withLock {
            var saved = get(context)
            if (saved?.unified != true) {
                cancelJobs(context)
            } else {
                if (saved.pendingWrite && writingSchedule != saved.id) {
                    markInterrupted(context, saved)
                    saved = checkNotNull(get(context))
                }
                if (writingSchedule != saved.id) {
                    val periodic = pendingOwnJob(context, PeriodicJobId)
                    if (needsWeeklyBackupRegistration(
                        saved.id, periodic?.extras?.getString("schedule_id"), periodic?.intervalMillis,
                        periodic?.flexMillis, periodic?.extras?.getLong(PeriodicIntervalKey),
                    )) {
                        register(context, saved.id, PeriodicJobId)
                    }
                }
                if (saved.firstRunPending && !saved.needsAttention && writingSchedule != saved.id &&
                    pendingOwnJob(context, FirstJobId)?.extras?.getString("schedule_id") != saved.id
                ) {
                    register(context, saved.id, FirstJobId)
                }
            }
        }
    }

    suspend fun disable(context: Context) = withContext(Dispatchers.IO) {
        control.withLock {
            writingSchedule = null
            save(context, null)
            cancelJobs(context)
            // The grant belongs to the whole app and may be shared by another feature.
        }
    }

    data class TrackingReview internal constructor(
        val scheduleId: String,
        val candidates: Set<VerifiedBackup>,
        val resume: Boolean,
    )

    suspend fun reviewTracking(context: Context): TrackingReview = withContext(Dispatchers.IO) {
        check(jobMutex.tryLock())
        try {
            control.withLock {
                val saved = checkNotNull(get(context))
                TrackingReview(saved.id, recoveryCandidates(context, saved), saved.needsAttention || saved.pendingWrite)
            }
        } finally {
            jobMutex.unlock()
        }
    }

    suspend fun recoverTracking(context: Context, review: TrackingReview): Int = withContext(Dispatchers.IO) {
        check(jobMutex.tryLock())
        try {
            control.withLock {
                val saved = checkNotNull(get(context))
                check(saved.id == review.scheduleId)
                val forgotten = recoveryCandidates(context, saved).intersect(review.candidates)
                val resume = review.resume && (saved.needsAttention || saved.pendingWrite)
                if (forgotten.isNotEmpty() || resume) {
                    save(context, saved.copy(
                        copies = saved.copies.filterNot { it in forgotten },
                        needsAttention = saved.needsAttention && !resume,
                        pendingWrite = saved.pendingWrite && !resume,
                        status = "Tracking updated locally. Existing backup files were kept.",
                    ))
                }
                forgotten.size
            }
        } finally {
            jobMutex.unlock()
        }
    }

    private fun recoveryCandidates(context: Context, saved: Schedule): Set<VerifiedBackup> {
        val tree = Uri.parse(saved.tree)
        val folder = folder(context, tree)
        return forgettableBackupCopies(saved.copies, children(context, tree),
            identity = { item -> identity(Uri.parse(item.document), tree) },
            verify = { item -> verify(context, tree, folder, item) })
    }

    suspend fun updateKeep(context: Context, keep: Int) = withContext(Dispatchers.IO) {
        require(keep in 1..10)
        control.withLock {
            val current = checkNotNull(get(context))
            save(context, current.copy(keep = keep))
        }
    }

    suspend fun reveal(context: Context): String = withContext(Dispatchers.IO) {
        SecretKey.unwrapBackupRecoveryCode(checkNotNull(get(context)).wrappedCode)
    }

    suspend fun run(context: Context, registeredId: String?, firstJob: Boolean) = withContext(Dispatchers.IO) {
        val requestedAt = System.currentTimeMillis()
        jobMutex.withLock {
            val saved = control.withLock admission@{
                val current = get(context) ?: return@admission null
                if (!current.unified || current.id != registeredId || current.needsAttention) return@admission null
                if (current.pendingWrite) {
                    markInterrupted(context, current)
                    return@admission null
                }
                if (!acceptBackupTrigger(firstJob, current.firstRunPending, current.firstRunFinishedAt, requestedAt)) {
                    return@admission null
                }
                writingSchedule = current.id
                current
            } ?: return@withLock
            try {
                perform(context, saved)
            } finally {
                writingSchedule = null
            }
        }
    }

    private fun Schedule.finishFirstRun(): Schedule =
        if (firstRunPending) copy(firstRunPending = false, firstRunFinishedAt = System.currentTimeMillis()) else this

    private fun markInterrupted(context: Context, saved: Schedule) {
        save(context, saved.copy(needsAttention = true, pendingWrite = false,
            status = "The last write was interrupted. Check the destination, then review backup tracking.").finishFirstRun())
    }

    private data class BackupTarget(
        val uri: Uri,
        val candidate: BackupDocumentId,
        val folder: BackupDocumentId,
        val beforeCreate: Set<BackupDocumentId>,
        val known: Set<BackupDocumentId>,
        val name: String,
    )

    private suspend fun <T> awaitFolderListing(query: suspend () -> T): T =
        retryFolderLoading({ (it as? UncertainDestination)?.reason == FolderListingFailure.Loading }, query)

    private suspend fun perform(context: Context, saved: Schedule) {
        val task = currentCoroutineContext()
        var wroteDocument = false
        var attemptedWrite = false
        var recorded = false
        var draft: File? = null
        var createdTarget: BackupTarget? = null
        try {
            val tree = Uri.parse(saved.tree)
            val folder = folder(context, tree)
            val code = saved.wrappedCode.takeIf(String::isNotEmpty)?.let(SecretKey::unwrapBackupRecoveryCode)
            val initialListing = awaitFolderListing { queryChildren(context, tree) }
            val tracked = reconcileMissingCopies(saved.copies, initialListing,
                identity = { item -> identity(Uri.parse(item.document), tree) },
                presence = { item -> documentPresence(context, tree, Uri.parse(item.document)) })
            control.withLock {
                task.ensureActive()
                val current = checkNotNull(get(context))
                check(current.id == saved.id)
                if (tracked != current.copies) save(context, current.copy(copies = tracked))
            }
            if (tracked.size >= MaxLedger) throw LedgerFull()
            val directory = context.cacheDir.resolve("scheduled-data").apply {
                check(isDirectory || mkdirs())
                listFiles()?.forEach { it.delete() }
            }
            val file = File.createTempFile("backup-", ".tmp", directory)
            draft = file
            val receipt = DataArchive.writeVerified(context, file, encrypted = code != null, code = code)
            val (bytes, digest) = receipt.fingerprint
            val destination = awaitFolderListing {
                control.withLock {
                    task.ensureActive()
                    val current = checkNotNull(get(context))
                    check(current.id == saved.id && writingSchedule == saved.id)
                    val beforeCreate = queryChildren(context, tree)
                    val known = (current.copies + saved.copies).map { item ->
                        identity(Uri.parse(item.document), tree) ?: throw UncertainDestination()
                    }.toSet()
                    save(context, current.copy(pendingWrite = true, status = "Writing and verifying backup…"))
                    wroteDocument = true
                    val name = "mux-data-" + Instant.now().toString().replace(':', '-') + "-" +
                        UUID.randomUUID().toString() + (if (code == null) ".mux" else ".age")
                    val uri = checkNotNull(DocumentsContract.createDocument(context.contentResolver, folder, PortableBackup.Mime, name))
                    val candidate = identity(uri, tree) ?: throw DestinationCollision()
                    val target = checkNotNull(identity(folder, tree))
                    BackupTarget(uri, candidate, target, beforeCreate, known, name).also { createdTarget = it }
                }
            }
            val created = destination.uri
            val descriptor = awaitFolderListing {
                control.withLock {
                    task.ensureActive()
                    val current = checkNotNull(get(context))
                    check(current.id == saved.id && writingSchedule == saved.id && current.pendingWrite)
                    if (destination.candidate !in queryChildren(context, tree) || !isNewBackupDestination(
                            destination.candidate, destination.folder, destination.beforeCreate, destination.known,
                            destination.name, documentName(context, created, destination.candidate),
                        )
                    ) throw DestinationCollision()
                    checkChild(context, tree, folder, created)
                    task.ensureActive()
                    checkNotNull(context.contentResolver.openOutputStream(created, "w"))
                }
            }
            val copy = VerifiedBackup(created.toString(), digest, bytes)
            descriptor.use { output ->
                file.inputStream().use { input ->
                    val buffer = ByteArray(64 * 1024)
                    while (true) {
                        task.ensureActive()
                        check(writingSchedule == saved.id)
                        val n = input.read(buffer)
                        if (n < 0) break
                        attemptedWrite = true
                        output.write(buffer, 0, n)
                    }
                }
            }
            task.ensureActive()
            check(writingSchedule == saved.id)
            check(verify(context, tree, folder, copy))
            val copies = control.withLock {
                task.ensureActive()
                val current = checkNotNull(get(context))
                check(current.id == saved.id && current.copies.none { it.document == copy.document })
                val next = current.copy(copies = current.copies + copy, lastSuccess = System.currentTimeMillis(),
                    status = "Latest backup verified.", pendingWrite = false).finishFirstRun()
                save(context, next)
                recorded = true
                next
            }
            DataArchive.rememberSize(context, bytes, code != null)
            val remaining = pruneVerifiedBackups(copies.copies, copies.keep,
                verify = { item -> task.ensureActive(); verify(context, tree, folder, item) },
                delete = { item ->
                    task.ensureActive()
                    // Disable/reconfiguration is checked again while the same control gate is held.
                    deleteTracked(context, saved.id, tree, folder, item)
                })
            control.withLock {
                val current = get(context)
                if (current?.id == saved.id && remaining.size > copies.keep) {
                    save(context, current.copy(status = "Latest backup verified. Some older copies could not be removed."))
                }
            }
        } catch (failure: Exception) {
            withContext(kotlinx.coroutines.NonCancellable) {
                control.withLock {
                    val current = get(context)
                    if (current?.id == saved.id) {
                        val removedEmpty = if (!recorded && current.pendingWrite && writingSchedule == saved.id) {
                            createdTarget?.let { removeEmptyTarget(context, current, it, attemptedWrite) } == true
                        } else false
                        val needsReview = wroteDocument && !recorded && !removedEmpty
                        val status = when {
                            recorded -> "Latest backup verified. Older copies were kept."
                            removedEmpty -> "Backup was not written. The empty document was removed. Check the destination before the next backup."
                            failure is DestinationCollision -> "The provider returned an existing or unconfirmed document. No existing backups were opened for writing. Check the folder, then review backup tracking."
                            failure is LedgerFull -> "The folder still has too many tracked copies. Review backup tracking to free stale entries, or choose another folder."
                            failure is UncertainDestination -> {
                                val detail = when (failure.reason) {
                                    FolderListingFailure.Loading -> "The provider was still loading the folder contents."
                                    FolderListingFailure.Denied -> "The provider denied access to the folder contents."
                                    FolderListingFailure.Unconfirmed -> "The provider could not confirm the folder contents."
                                }
                                if (wroteDocument) "$detail Review backup tracking before the next write."
                                else "$detail Try again when it is available, or choose another folder."
                            }
                            wroteDocument -> "The backup could not be verified. Check the destination, then review backup tracking."
                            else -> "Backup was not written. Check folder access, recovery code and available space."
                        }
                        val updated = current.copy(status = status, needsAttention = needsReview, pendingWrite = false)
                        save(context, if (failure is CancellationException && !wroteDocument) updated else updated.finishFirstRun())
                    }
                }
            }
            if (failure is CancellationException) throw failure
        } finally {
            draft?.delete()
        }
    }

    private fun removeEmptyTarget(
        context: Context,
        current: Schedule,
        target: BackupTarget,
        attemptedWrite: Boolean,
    ): Boolean {
        val tree = Uri.parse(current.tree)
        return removeUnwrittenBackup(
            attemptedWrite = attemptedWrite,
            confirmCreated = {
                val known = current.copies.map { item -> checkNotNull(identity(Uri.parse(item.document), tree)) }
                checkChild(context, tree, folder(context, tree), target.uri)
                identity(target.uri, tree) == target.candidate &&
                    isNewBackupDestination(
                        target.candidate, target.folder, target.beforeCreate, target.known + known,
                        target.name, documentName(context, target.uri, target.candidate),
                    ) &&
                    target.candidate in queryChildren(context, tree) &&
                    flags(context, target.uri) and Document.FLAG_SUPPORTS_DELETE != 0
            },
            readFirstByte = { checkNotNull(context.contentResolver.openInputStream(target.uri)).use { it.read() } },
            delete = { DocumentsContract.deleteDocument(context.contentResolver, target.uri) },
            confirmMissing = {
                target.candidate !in queryChildren(context, tree) &&
                    documentPresence(context, tree, target.uri) == BackupDocumentPresence.ConfirmedMissing
            },
        )
    }

    internal fun folder(context: Context, tree: Uri): Uri {
        val resolver = context.contentResolver
        check(DocumentsContract.isTreeUri(tree) && resolver.persistedUriPermissions.any {
            it.uri == tree && it.isReadPermission && it.isWritePermission
        })
        return writableFolder(context, tree)
    }

    internal fun writableFolder(context: Context, tree: Uri): Uri {
        check(DocumentsContract.isTreeUri(tree))
        val folder = DocumentsContract.buildDocumentUriUsingTree(tree, DocumentsContract.getTreeDocumentId(tree))
        check(flags(context, folder) and Document.FLAG_DIR_SUPPORTS_CREATE != 0)
        return folder
    }

    internal fun flags(context: Context, uri: Uri): Int =
        checkNotNull(context.contentResolver.query(uri, arrayOf(Document.COLUMN_FLAGS), null, null, null)).use {
            check(it.moveToFirst())
            it.getInt(0)
        }

    internal fun identity(uri: Uri, tree: Uri): BackupDocumentId? = runCatching {
        val authority = checkNotNull(uri.authority)
        val treeId = DocumentsContract.getTreeDocumentId(tree)
        check(uri.authority == tree.authority && DocumentsContract.getTreeDocumentId(uri) == treeId)
        BackupDocumentId(authority, treeId, DocumentsContract.getDocumentId(uri))
    }.getOrNull()

    private fun Cursor.complete(): Boolean =
        !extras.getBoolean(DocumentsContract.EXTRA_LOADING, false) && !extras.containsKey(DocumentsContract.EXTRA_ERROR)

    private fun children(context: Context, tree: Uri): Set<BackupDocumentId>? =
        runCatching { queryChildren(context, tree) }.getOrNull()

    internal fun queryChildren(context: Context, tree: Uri): Set<BackupDocumentId> = try {
        val treeId = DocumentsContract.getTreeDocumentId(tree)
        val authority = checkNotNull(tree.authority)
        val children = DocumentsContract.buildChildDocumentsUriUsingTree(tree, treeId)
        checkNotNull(context.contentResolver.query(children, arrayOf(Document.COLUMN_DOCUMENT_ID), null, null, null)).use { rows ->
            if (rows.extras.containsKey(DocumentsContract.EXTRA_ERROR)) throw UncertainDestination()
            if (rows.extras.getBoolean(DocumentsContract.EXTRA_LOADING, false)) {
                throw UncertainDestination(FolderListingFailure.Loading)
            }
            val ids = mutableSetOf<BackupDocumentId>()
            while (rows.moveToNext()) {
                check(ids.size < 20_000)
                check(ids.add(BackupDocumentId(authority, treeId, checkNotNull(rows.getString(0)))))
            }
            ids
        }
    } catch (failure: UncertainDestination) {
        throw failure
    } catch (cancelled: CancellationException) {
        throw cancelled
    } catch (_: SecurityException) {
        throw UncertainDestination(FolderListingFailure.Denied)
    } catch (_: Exception) {
        throw UncertainDestination()
    }

    internal fun documentPresence(context: Context, tree: Uri, uri: Uri): BackupDocumentPresence = runCatching {
        val expected = checkNotNull(identity(uri, tree))
        checkNotNull(context.contentResolver.query(uri, arrayOf(Document.COLUMN_DOCUMENT_ID), null, null, null)).use { rows ->
            check(rows.complete())
            if (!rows.moveToFirst()) BackupDocumentPresence.ConfirmedMissing else {
                check(rows.getString(0) == expected.document && rows.count == 1)
                BackupDocumentPresence.Present
            }
        }
    }.getOrDefault(BackupDocumentPresence.Unknown)

    internal fun documentName(context: Context, uri: Uri, expected: BackupDocumentId): String? = runCatching {
        val fields = arrayOf(Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME)
        checkNotNull(context.contentResolver.query(uri, fields, null, null, null)).use { rows ->
            check(rows.complete() && rows.moveToFirst() && rows.count == 1 && rows.getString(0) == expected.document)
            rows.getString(1)
        }
    }.getOrNull()

    internal fun checkChild(context: Context, tree: Uri, folder: Uri, uri: Uri) {
        check(uri.authority == tree.authority && DocumentsContract.isDocumentUri(context, uri) &&
            DocumentsContract.getTreeDocumentId(uri) == DocumentsContract.getTreeDocumentId(tree) &&
            DocumentsContract.getDocumentId(uri) != DocumentsContract.getTreeDocumentId(tree) &&
            DocumentsContract.isChildDocument(context.contentResolver, folder, uri))
    }

    internal fun verify(context: Context, tree: Uri, folder: Uri, item: VerifiedBackup): Boolean = runCatching {
        val uri = Uri.parse(item.document)
        checkChild(context, tree, folder, uri)
        checkNotNull(context.contentResolver.openInputStream(uri)).use {
            check(DataArchive.matches(it, DataArchive.Fingerprint(item.bytes, item.digest)))
        }
    }.isSuccess

    private suspend fun deleteTracked(context: Context, id: String, tree: Uri, folder: Uri, item: VerifiedBackup): Boolean =
        control.withLock {
            val current = get(context)
            if (current?.id != id || item !in current.copies.dropLast(current.keep)) return@withLock false
            val uri = Uri.parse(item.document)
            if (!verify(context, tree, folder, current.copies.last()) || !verify(context, tree, folder, item)) return@withLock false
            currentCoroutineContext().ensureActive()
            runCatching {
                checkChild(context, tree, folder, uri)
                val document = checkNotNull(identity(uri, tree))
                check(children(context, tree)?.contains(document) == true)
                check(flags(context, uri) and Document.FLAG_SUPPORTS_DELETE != 0)
                check(DocumentsContract.deleteDocument(context.contentResolver, uri))
                save(context, current.copy(copies = current.copies - item))
            }.isSuccess
        }
}
