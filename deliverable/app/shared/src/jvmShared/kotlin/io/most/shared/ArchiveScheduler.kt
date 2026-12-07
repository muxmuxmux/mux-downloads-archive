package io.most.shared

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.*
import java.io.File
import java.io.InputStream
import java.io.OutputStream
import java.util.UUID

const val ArchiveWeekMillis = 7 * 24 * 60 * 60 * 1000L
private const val MaxOwnedArchives = 20
private const val MaxRememberedDigests = 2048
private const val RetryMillis = 15 * 60 * 1000L
private val categoriesSupported = setOf("contacts", "history", "graph")

@Serializable
data class ArchiveScheduleSlot(
    val due: Long? = null,
    val retry: Long? = null,
    val success: Long? = null,
    val message: String = "",
    val profile: String? = null,
    val categories: Set<String> = emptySet(),
) {
    fun wakeAt(): Long? = due?.let { maxOf(it, retry ?: it) }

    fun complete(now: Long, scheduled: Boolean, status: String, successful: Boolean): ArchiveScheduleSlot =
        copy(
            due = if (scheduled && due != null) due + ((now - due).coerceAtLeast(0) / ArchiveWeekMillis + 1) * ArchiveWeekMillis else due,
            retry = null,
            success = if (successful) now else success,
            message = status,
        )

    fun failed(now: Long, status: String) = copy(retry = due?.let { now + RetryMillis }, message = status)
}

@Serializable
data class PendingArchiveExport(val name: String, val fingerprint: ArchiveFingerprint, val scheduled: Boolean)

@Serializable
data class ArchiveScheduleRecord(
    val folder: String? = null,
    val folderConflict: Boolean = false,
    val importing: ArchiveScheduleSlot = ArchiveScheduleSlot(),
    val exporting: ArchiveScheduleSlot = ArchiveScheduleSlot(),
    val keep: Int = 2,
    val owned: List<OwnedArchive> = emptyList(),
    val previousDigests: Set<String> = emptySet(),
    val pendingExport: PendingArchiveExport? = null,
) {
    fun wakeAt(): Long? = if (folder == null || folderConflict) null
        else listOfNotNull(importing.wakeAt(), exporting.wakeAt()).minOrNull()
}

@Serializable
data class ArchiveFingerprint(val sha256: String, val bytes: Long) {
    init { require(bytes > 0 && sha256.matches(Regex("[a-f0-9]{64}"))) }
}

@Serializable
data class OwnedArchive(val entry: ArchiveFolderEntry, val fingerprint: ArchiveFingerprint)

@Serializable
data class ArchiveFolderEntry(
    val id: String,
    val name: String,
    val bytes: Long?,
    val modified: Long,
    val readable: Boolean = true,
    val version: String? = null,
) {
    val pending: Boolean get() = name.startsWith(".") || name.startsWith("pending-") ||
        name.endsWith(".part", true) || name.endsWith(".pending", true) || name.endsWith(".tmp", true)
    val archive: Boolean get() = name.lowercase()
        .removeSuffix(".part").removeSuffix(".tmp").removeSuffix(".pending")
        .substringAfterLast('.', "") in setOf("mux", "most", "age")
}

interface ArchiveScheduleFolder {
    val label: String
    suspend fun entries(): List<ArchiveFolderEntry>
    fun open(entry: ArchiveFolderEntry): InputStream
    suspend fun publish(name: String, draft: File, fingerprint: ArchiveFingerprint, verify: suspend (ArchiveFolderEntry) -> Unit): ArchiveFolderEntry
    suspend fun deleteOwned(archive: OwnedArchive): Boolean
    suspend fun confirmedMissing(entry: ArchiveFolderEntry): Boolean
}

suspend fun InputStream.copyArchive(to: File? = null): ArchiveFingerprint =
    to?.outputStream().use { output -> copyArchiveTo(output) }

suspend fun InputStream.copyArchiveTo(output: OutputStream?): ArchiveFingerprint {
    val receipt = ArchiveTransferFiles.copy(this, output)
    if (receipt.bytes == 0L) throw CoreError("", "archive_empty")
    return ArchiveFingerprint(receipt.sha256, receipt.bytes)
}

abstract class ArchiveScheduler(private val core: CoreClient) : ArchiveScheduleController {
    private val control = Mutex()
    private lateinit var record: ArchiveScheduleRecord
    private val mutableState = MutableStateFlow(ArchiveScheduleState())
    override val state = mutableState.asStateFlow()

    protected abstract fun load(): ArchiveScheduleRecord
    protected abstract fun save(record: ArchiveScheduleRecord)
    protected abstract fun folder(id: String): ArchiveScheduleFolder
    protected abstract fun stage(): File
    private fun cleanStage(file: File) {
        file.delete()
        file.parentFile?.delete()
    }

    protected open fun wake(at: Long?) {}
    protected open fun hasPreviousExportKey(): Boolean = false
    protected open fun now(): Long = System.currentTimeMillis()

    private fun persist(next: ArchiveScheduleRecord) {
        save(next)
        record = next
    }

    private suspend fun <T> locked(action: suspend () -> T): T = withContext(Dispatchers.IO) {
        control.withLock {
            if (!::record.isInitialized) record = load()
            try {
                action()
            } finally {
                publishStatus()
                wake(record.wakeAt())
            }
        }
    }

    private fun requireFolder(): ArchiveScheduleFolder =
        folder(checkNotNull(record.folder) { "Choose an archive folder." })

    protected fun folderSelectionFailed(message: String) {
        mutableState.value = mutableState.value.copy(folderMessage = message)
    }

    protected suspend fun setFolder(id: String) = locked {
        folder(id).entries()
        if (id != record.folder || record.folderConflict) {
            // A grant to a different folder never transfers consent or deletion rights.
            persist(record.copy(folder = id, folderConflict = false,
                importing = record.importing.copy(due = null, retry = null, message = ""),
                exporting = record.exporting.copy(due = null, retry = null, message = ""),
                owned = emptyList(), pendingExport = null,
                previousDigests = remember(record.owned.map { it.fingerprint.sha256 } +
                    listOfNotNull(record.pendingExport?.fingerprint?.sha256)),
            ))
        }
        scanFolder()
    }

    override suspend fun setImportEnabled(enabled: Boolean, profileId: String, categories: Set<String>) = locked {
        if (enabled) {
            requireFolder()
            require(profileId.isNotBlank() && categories.all { it in categoriesSupported })
        }
        val old = record.importing
        val unchanged = old.profile == profileId && old.categories == categories
        persist(record.copy(importing = old.copy(
            due = if (enabled) old.due?.takeIf { unchanged } ?: now() else null,
            retry = old.retry?.takeIf { enabled && unchanged },
            profile = if (enabled) profileId else old.profile,
            categories = if (enabled) categories else old.categories,
            message = "",
        )))
    }

    override suspend fun setExportEnabled(enabled: Boolean) = locked {
        if (enabled) requireFolder()
        val old = record.exporting
        persist(record.copy(exporting = old.copy(due = if (enabled) old.due ?: now() else null,
            retry = old.retry?.takeIf { enabled }, message = "")))
    }

    override suspend fun setExportRetention(keep: Int) = locked {
        require(keep in 1..10)
        persist(record.copy(keep = keep))
    }

    override suspend fun saveImportKey(key: String?) = locked {
        val reply = call("archive.import_key.set") { put("encryption_key", key) }
        mutableState.value = mutableState.value.copy(hasImportKey = reply.flag("configured"))
        if (record.importing.due != null) persist(record.copy(importing = record.importing.copy(retry = null)))
    }

    override suspend fun revealExportKey(): String = locked {
        val key = call("archive.key.reveal").requiredText("encryption_key")
        mutableState.value = mutableState.value.copy(hasExportKey = true)
        key
    }

    override suspend fun rotateExportKey(): String = locked {
        call("archive.key.rotate")
        val key = call("archive.key.reveal").requiredText("encryption_key")
        mutableState.value = mutableState.value.copy(hasExportKey = true)
        key
    }

    suspend fun rearm() = locked { Unit }

    override suspend fun refresh() = locked {
        if (record.pendingExport != null && record.exporting.due == null) recoverPendingExport()
        scanFolder()
        refreshKeys()
    }

    override suspend fun exportNow() = locked {
        AppBusy.during("backup") {
            val start = now()
            if (record.importing.wakeAt()?.let { it <= start } == true) runImport()
            runExport(record.exporting.due?.let { it <= start } == true, manual = true)
        }
    }

    suspend fun tick() = locked {
        val start = now()
        if (record.wakeAt()?.let { it <= start } != true) return@locked
        AppBusy.during("backup") {
            if (record.importing.wakeAt()?.let { it <= start } == true) runImport()
            if (record.exporting.wakeAt()?.let { it <= start } == true) runExport(scheduled = true)
        }
    }

    private fun publishStatus() {
        fun ArchiveScheduleSlot.status() = ArchiveScheduleStatus(
            due != null, due, success, false, message, profile, categories,
        )
        mutableState.value = mutableState.value.copy(importSchedule = record.importing.status(),
            exportSchedule = record.exporting.status(), exportRetention = record.keep,
            hasPreviousExportKey = hasPreviousExportKey())
    }

    private suspend fun refreshKeys() {
        mutableState.value = mutableState.value.copy(
            hasImportKey = call("archive.import_key.status").flag("configured"),
            hasExportKey = call("archive.key.status").flag("configured"),
        )
    }

    private suspend fun scanFolder() {
        if (record.folder == null) {
            mutableState.value = mutableState.value.copy(folderLabel = null, folderAccessible = false, exportFiles = emptyList(),
                folderMessage = if (record.folderConflict) "Choose a folder to resolve the previous folder settings." else "")
            return
        }
        var label: String? = null
        try {
            val selected = requireFolder()
            label = selected.label
            val files = selected.entries().filter { it.archive }.sortedWith(compareBy({ it.name }, { it.id }))
            val rendered = files.map { entry ->
                ArchiveScheduleFile(entry.name, entry.bytes, when {
                    entry.pending -> ArchiveScheduleFileStatus.Pending
                    !entry.readable -> ArchiveScheduleFileStatus.Unreadable
                    record.owned.any { it.entry.id == entry.id && it.entry.name == entry.name &&
                        it.entry.modified != 0L && it.entry.modified == entry.modified &&
                        it.entry.bytes == entry.bytes && it.entry.version == entry.version } ->
                        ArchiveScheduleFileStatus.VerifiedOwned
                    else -> try {
                        if (selected.open(entry).use { it.read() } < 0) ArchiveScheduleFileStatus.Empty
                        else ArchiveScheduleFileStatus.Detected
                    } catch (cancelled: CancellationException) {
                        throw cancelled
                    } catch (_: Exception) {
                        ArchiveScheduleFileStatus.Unreadable
                    }
                })
            }
            mutableState.value = mutableState.value.copy(folderLabel = label, folderAccessible = true, exportFiles = rendered, folderMessage = "")
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (_: Exception) {
            mutableState.value = mutableState.value.copy(folderLabel = label, folderAccessible = false,
                exportFiles = emptyList(), folderMessage = "The selected folder could not be read. Reopen schedule settings or choose it again.")
        }
    }

    private suspend fun activeProfile(): String =
        call("prefs.get")["profile.active"]?.jsonPrimitive?.contentOrNull?.takeIf(String::isNotBlank) ?: GlobalProfileId

    private suspend fun runImport() {
        val slot = record.importing
        mutableState.value = mutableState.value.copy(importSchedule = mutableState.value.importSchedule.copy(
            running = true, message = "Checking archive files…"))
        try {
            if (activeProfile() != slot.profile) throw CoreError("", "archive_wrong_profile")
            val selected = requireFolder()
            val candidates = selected.entries().filter { it.archive && !it.pending }
                .sortedWith(compareBy({ it.modified }, { it.name }, { it.id }))
            val selection = buildJsonObject { putJsonArray("categories") { slot.categories.sorted().forEach { add(it) } } }
            val processed = mutableSetOf<String>()
            val issues = mutableMapOf<String, Int>()
            var applied = 0
            var unchanged = 0
            var duplicates = 0
            var own = 0
            for ((index, entry) in candidates.withIndex()) {
                currentCoroutineContext().ensureActive()
                mutableState.value = mutableState.value.copy(importSchedule = mutableState.value.importSchedule.copy(
                    message = "Checking archive ${index + 1} of ${candidates.size}…"))
                var draft: File? = null
                var token: String? = null
                try {
                    if (!entry.readable) throw CoreError("", "archive_unavailable")
                    val staged = stage().also { draft = it }
                    val fingerprint = selected.open(entry).use { it.copyArchive(staged) }
                    if (fingerprint.sha256 in record.previousDigests || record.pendingExport?.fingerprint == fingerprint ||
                        record.owned.any { it.fingerprint == fingerprint }) {
                        own++
                        continue
                    }
                    if (!processed.add(fingerprint.sha256)) {
                        duplicates++
                        continue
                    }
                    val preview = call("archive.current.preview") {
                        put("path", staged.absolutePath)
                        put("use_stored_import_key", true)
                        put("profile_id", checkNotNull(slot.profile))
                        put("selection", selection)
                    }
                    token = preview.requiredText("token")
                    check(preview.requiredText("sha256") == fingerprint.sha256)
                    if (preview.flag("own_origin")) {
                        own++
                        continue
                    }
                    val reviewToken = checkNotNull(token)
                    val receipt = call("archive.current.apply") {
                        put("token", reviewToken)
                        put("sha256", fingerprint.sha256)
                        put("profile_id", preview.requiredText("profile_id"))
                        put("selection", selection)
                    }
                    val added = receipt.getValue("added").jsonObject.values.sumOf { it.jsonPrimitive.long }
                    if (added > 0) applied++ else unchanged++
                } catch (cancelled: CancellationException) {
                    throw cancelled
                } catch (error: CoreError) {
                    if (error.code == "archive_wrong_profile" || error.code == null) throw error
                    val label = issue(error.code)
                    issues[label] = (issues[label] ?: 0) + 1
                } catch (_: java.io.IOException) {
                    issues["unreadable"] = (issues["unreadable"] ?: 0) + 1
                } finally {
                    withContext(NonCancellable) {
                        token?.let { runCatching { call("archive.current.discard") { put("token", it) } } }
                        draft?.let(::cleanStage)
                    }
                }
            }
            val summary = if (candidates.isEmpty()) "No finished archive files found." else buildList {
                add("$applied imported")
                if (unchanged > 0) add("$unchanged already present")
                if (own > 0) add("$own from this device")
                if (duplicates > 0) add("$duplicates identical copies")
                for ((label, count) in issues) add("$count $label")
            }.joinToString(postfix = ".")
            persist(record.copy(importing = slot.complete(now(), true, summary, applied > 0 || (candidates.isNotEmpty() && issues.isEmpty()))))
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (error: Exception) {
            val message = if ((error as? CoreError)?.code == "archive_wrong_profile")
                "Switch back to the profile selected for scheduled import." else "Scheduled import did not finish. Check the folder and try again."
            persist(record.copy(importing = slot.failed(now(), message)))
        } finally {
            publishStatus()
            scanFolder()
        }
    }

    private suspend fun runExport(scheduled: Boolean, manual: Boolean = false) {
        if (record.pendingExport != null) {
            val recovered = recoverPendingExport()
            publishStatus()
            if (recovered || record.pendingExport != null || !manual) {
                scanFolder()
                return
            }
        }
        val slot = record.exporting
        var draft: File? = null
        var committed = false
        var phase = ArchiveExportStage.Destination
        mutableState.value = mutableState.value.copy(exportSchedule = mutableState.value.exportSchedule.copy(
            running = true, message = "Preparing and verifying export…"))
        try {
            val selected = requireFolder()
            phase = ArchiveExportStage.Prepare
            val staged = stage().also { draft = it }
            val receipt = ArchiveTransferFiles.create(core, staged)
            val fingerprint = ArchiveFingerprint(receipt.sha256, receipt.bytes)
            mutableState.value = mutableState.value.copy(exportSchedule = mutableState.value.exportSchedule.copy(
                message = "Writing and reopening export…"))
            phase = ArchiveExportStage.Publish
            val visible = selected.entries().associateBy { it.id }
            val stillPresent = record.owned.filter { it.entry.id in visible || !selected.confirmedMissing(it.entry) }
            if (stillPresent.size >= MaxOwnedArchives) {
                persist(record.copy(exporting = slot.failed(now(), "Too many old exports could not be removed safely. Check the folder.")))
                return
            }
            val name = "mux-${java.time.Instant.ofEpochMilli(now()).toString().replace(':', '-')}-${UUID.randomUUID()}.mux"
            check(visible.values.none { it.name == name })
            val pending = PendingArchiveExport(name, fingerprint, scheduled)
            persist(record.copy(pendingExport = pending, owned = stillPresent,
                previousDigests = remember((record.owned - stillPresent.toSet()).map { it.fingerprint.sha256 })))
            val published = selected.publish(name, staged, fingerprint) {
                phase = ArchiveExportStage.Readback
                verifyProviderCopy(selected, it, fingerprint)
                phase = ArchiveExportStage.Publish
            }
            recordVerifiedExport(pending, published)
            committed = true
            phase = ArchiveExportStage.Retention
            pruneExports(selected)
        } catch (cancelled: CancellationException) {
            if (record.pendingExport != null) persist(record.copy(
                exporting = slot.failed(now(), "Export was interrupted. Older files were kept.")))
            throw cancelled
        } catch (error: Exception) {
            val failure = archiveExportFailure(true, phase, error)
            val status = if (committed) "Export verified. Some older files could not be removed safely."
                else "${failure.message} Older files were kept."
            val next = if (committed) record.exporting.copy(message = status) else slot.failed(now(), status)
            persist(record.copy(exporting = next))
        } finally {
            draft?.let(::cleanStage)
            publishStatus()
            scanFolder()
            if (committed) runCatching { refreshKeys() }.onFailure { if (it is CancellationException) throw it }
        }
    }

    private suspend fun recoverPendingExport(): Boolean {
        val pending = record.pendingExport ?: return false
        mutableState.value = mutableState.value.copy(exportSchedule = mutableState.value.exportSchedule.copy(
            running = true, message = "Checking the interrupted export…"))
        val selected: ArchiveScheduleFolder
        val entry: ArchiveFolderEntry?
        try {
            selected = requireFolder()
            entry = selected.entries().singleOrNull { it.name == pending.name && !it.pending }
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (_: Exception) {
            persist(record.copy(exporting = record.exporting.failed(now(),
                "The interrupted export is waiting for folder access.")))
            return false
        }
        if (entry == null) {
            abandonPendingExport(pending)
            return false
        }
        try {
            verifyProviderCopy(selected, entry, pending.fingerprint)
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (_: Exception) {
            abandonPendingExport(pending)
            return false
        }
        recordVerifiedExport(pending, entry)
        try {
            pruneExports(selected)
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (_: Exception) {
            retentionWarning()
        }
        return true
    }

    private fun abandonPendingExport(pending: PendingArchiveExport) {
        persist(record.copy(pendingExport = null, previousDigests = remember(listOf(pending.fingerprint.sha256)),
            exporting = record.exporting.failed(now(), "The interrupted export could not be verified. Existing files were kept.")))
    }

    private fun recordVerifiedExport(pending: PendingArchiveExport, entry: ArchiveFolderEntry) {
        persist(record.copy(pendingExport = null, owned = record.owned + OwnedArchive(entry, pending.fingerprint),
            exporting = record.exporting.complete(now(), pending.scheduled, "Export verified.", true)))
    }

    private suspend fun pruneExports(selected: ArchiveScheduleFolder) {
        mutableState.value = mutableState.value.copy(exportSchedule = mutableState.value.exportSchedule.copy(
            message = "Checking older exports before cleanup…"))
        val newest = record.owned.last()
        for (old in record.owned.dropLast(record.keep)) {
            currentCoroutineContext().ensureActive()
            if (selected.open(newest.entry).use { it.copyArchive() } != newest.fingerprint) break
            if (selected.deleteOwned(old)) persist(record.copy(owned = record.owned - old,
                previousDigests = remember(listOf(old.fingerprint.sha256))))
        }
        if (record.owned.size > record.keep) retentionWarning()
    }

    private fun retentionWarning() = persist(record.copy(exporting = record.exporting.copy(
        message = "Export verified. Some older files could not be removed safely.")))

    private suspend fun verifyProviderCopy(selected: ArchiveScheduleFolder, entry: ArchiveFolderEntry, fingerprint: ArchiveFingerprint) =
        verifySavedArchive(selected.open(entry), ArchiveExportReceipt(fingerprint.sha256, fingerprint.bytes))

    private fun remember(digests: List<String>): Set<String> =
        (record.previousDigests + digests).toList().takeLast(MaxRememberedDigests).toSet()

    private suspend fun call(method: String, params: JsonObjectBuilder.() -> Unit = {}): JsonObject =
        core.call(method, buildJsonObject(params)).jsonObject

    private fun JsonObject.flag(name: String): Boolean = getValue(name).jsonPrimitive.boolean
    private fun JsonObject.requiredText(name: String): String = getValue(name).jsonPrimitive.content

    private fun issue(code: String): String = when (code) {
        "archive_empty" -> "empty"
        "archive_unavailable" -> "unreadable"
        "archive_wrong_key", "archive_key_required" -> "locked"
        "archive_corrupt", "archive_integrity" -> "corrupt"
        "archive_disk_full", "archive_workspace_full" -> "could not fit in private storage"
        "archive_too_large" -> "too large"
        "archive_unsupported" -> "unsupported"
        else -> "unverified"
    }
}
