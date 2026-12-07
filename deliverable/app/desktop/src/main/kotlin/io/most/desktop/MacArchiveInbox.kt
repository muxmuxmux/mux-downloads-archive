package io.most.desktop

import io.most.shared.ArchiveInboxHook
import io.most.shared.ArchiveInboxStatus
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.*
import java.awt.Frame
import java.nio.file.Files
import java.nio.file.LinkOption.NOFOLLOW_LINKS
import java.nio.file.Path
import java.nio.file.attribute.BasicFileAttributes
import java.nio.file.attribute.FileTime
import java.util.UUID
import java.util.prefs.Preferences

private const val MaxFolderEntries = 4096
private const val MaxCheckedBackups = 3
private const val MaxArchiveBytes = (1L shl 30) + (192L shl 20)
private val archiveSuffixes = setOf("age", "most", "mux")

internal fun archiveImportFolder(selected: String?, previousImportFolder: String?): Path? =
    (selected ?: previousImportFolder)?.takeIf(String::isNotBlank)?.let(Path::of)

internal data class ArchiveInboxFile(
    val path: Path, val bytes: Long, val modified: FileTime, val identity: Any?, val pending: Boolean,
)

internal enum class ArchiveInboxSkip(val label: String) {
    Empty("empty"), Pending("still writing"), Incomplete("incomplete or unreadable"),
    Unsupported("unsupported"), NeedsCode("need a recovery code"), Locked("couldn’t unlock"),
    Keychain("Keychain unavailable"), Space("not enough space"), Limit("not checked this pass"),
}

internal data class ArchiveInboxVerified(val file: ArchiveInboxFile, val receipt: JsonObject, val encrypted: Boolean)
internal data class ArchiveInboxScan(val latest: ArchiveInboxVerified?, val skipped: List<ArchiveInboxSkip>)

internal sealed interface ArchiveInboxCheck {
    data class Ready(val receipt: JsonObject, val encrypted: Boolean) : ArchiveInboxCheck
    data class Skip(val reason: ArchiveInboxSkip) : ArchiveInboxCheck
}

internal fun archiveInboxFiles(folder: Path): List<ArchiveInboxFile> {
    require(Files.isDirectory(folder, NOFOLLOW_LINKS))
    val files = ArrayList<ArchiveInboxFile>()
    Files.newDirectoryStream(folder).use { entries ->
        for ((index, path) in entries.withIndex()) {
            require(index < MaxFolderEntries)
            val name = path.fileName.toString().lowercase()
            val finalName = name.removeSuffix(".part").removeSuffix(".tmp").removeSuffix(".pending")
            if (finalName.substringAfterLast('.', "") !in archiveSuffixes) continue
            val info = try { Files.readAttributes(path, BasicFileAttributes::class.java, NOFOLLOW_LINKS) }
                catch (_: java.nio.file.NoSuchFileException) { continue }
            if (!info.isRegularFile) continue
            val pending = name != finalName || name.startsWith('.') || name.startsWith("pending-") || ".pending." in name
            files += ArchiveInboxFile(path, info.size(), info.lastModifiedTime(), info.fileKey(), pending)
        }
    }
    return files.sortedWith(compareByDescending<ArchiveInboxFile> { it.modified }.thenByDescending { it.path.fileName.toString() })
}

internal suspend fun verifyNewestArchive(
    files: List<ArchiveInboxFile>, verify: suspend (ArchiveInboxFile) -> ArchiveInboxCheck,
): ArchiveInboxScan {
    val skipped = ArrayList<ArchiveInboxSkip>()
    var checked = 0
    for (file in files) {
        val result = when {
            file.pending -> ArchiveInboxCheck.Skip(ArchiveInboxSkip.Pending)
            file.bytes == 0L -> ArchiveInboxCheck.Skip(ArchiveInboxSkip.Empty)
            file.bytes > MaxArchiveBytes -> ArchiveInboxCheck.Skip(ArchiveInboxSkip.Unsupported)
            checked >= MaxCheckedBackups -> ArchiveInboxCheck.Skip(ArchiveInboxSkip.Limit)
            else -> { checked++; verify(file) }
        }
        when (result) {
            is ArchiveInboxCheck.Ready -> return ArchiveInboxScan(ArchiveInboxVerified(file, result.receipt, result.encrypted), skipped)
            is ArchiveInboxCheck.Skip -> skipped += result.reason
        }
    }
    return ArchiveInboxScan(null, skipped)
}

internal class MacArchiveInbox(
    private val executable: Path,
    private val prefs: Preferences,
    private val window: Frame,
    private val scope: CoroutineScope,
    private val disconnectImportPreferences: () -> Unit,
    private val open: (MacArchive) -> Unit,
) {
    private var folder = archiveImportFolder(prefs.get("archive-import-folder", null), prefs.get("exchange-inbox", null))
    private var probeId = prefs.get("archive-import-probe", null) ?: newProbe()
    private var status = ArchiveInboxStatus(folder = folder?.fileName?.toString())
    private var observed: List<ArchiveInboxFile>? = null
    private var latest: ArchiveInboxVerified? = null
    private var checking = false
    private var active = false
    private var generation = 0L
    private var credentialRevision = 0L

    private fun newProbe() = UUID.randomUUID().toString().also { prefs.put("archive-import-probe", it) }

    fun bind() {
        active = true
        ArchiveInboxHook.pickFolder = {
            chooseMacFolder(window, "Choose Mux archive import folder")?.let(::setFolder)
        }
        ArchiveInboxHook.disconnect = {
            setFolder(null)
            disconnectImportPreferences()
        }
        ArchiveInboxHook.changeCode = ::changeCode
        ArchiveInboxHook.check = { refresh(force = true) }
        ArchiveInboxHook.review = ::review
        status = status.copy(readingCode = true)
        publish()
        scope.launch { readCodeStatus() }
    }

    fun unbind() {
        active = false
        generation++
        ArchiveInboxHook.pickFolder = null
        ArchiveInboxHook.disconnect = null
        ArchiveInboxHook.changeCode = null
        ArchiveInboxHook.check = null
        ArchiveInboxHook.review = null
        ArchiveInboxHook.state.value = ArchiveInboxStatus()
    }

    private fun publish() { if (active) ArchiveInboxHook.state.value = status }

    private fun setFolder(path: Path?) {
        // An explicit disconnect takes priority over the previous configured import folder.
        prefs.put("archive-import-folder", path?.toString().orEmpty())
        folder = path
        reset()
        if (path == null && !checking) scope.launch { clearStage(probeId) }
        refresh()
    }

    private fun reset() {
        generation++
        observed = null
        latest = null
        status = status.copy(folder = folder?.fileName?.toString(), review = null, status = "")
        publish()
    }

    private suspend fun credential(method: String, code: String? = null) = macArchiveRequest(
        executable, listOf("--archive-import-recovery"), buildJsonObject {
            put("method", method)
            if (code != null) put("code", code)
        },
    )

    private suspend fun readCodeStatus() {
        val revision = credentialRevision
        val response = attempt { credential("status") }
        if (revision == credentialRevision) {
            status = status.copy(
                codeSaved = response?.takeIf { it.flag("ok") }?.flag("saved"),
                readingCode = false,
            )
        }
        publish()
    }

    private fun changeCode(code: String?) {
        if (status.updatingCode) return
        credentialRevision++
        status = status.copy(updatingCode = true)
        publish()
        scope.launch {
            val response = attempt { credential(if (code == null) "clear" else "save", code) }
            if (response?.flag("ok") != true) {
                val issue = response?.string("error").orEmpty().ifBlank { "Unlock the Mac Keychain and try again." }
                status = status.copy(credentialIssue = issue, updatingCode = false)
                publish()
                return@launch
            }
            status = status.copy(codeSaved = response.flag("saved"), credentialIssue = "", updatingCode = false)
            reset()
            refresh()
        }
    }

    fun refresh(force: Boolean = false) {
        val path = folder ?: return
        if (!active || checking) return
        checking = true
        if (force) {
            status = status.copy(review = null, checking = true, status = "Checking archive folder…")
            publish()
        }
        val request = generation
        val id = probeId
        scope.launch {
            try {
                val files = withContext(Dispatchers.IO) { attempt { archiveInboxFiles(path) } }
                if (!active || generation != request) return@launch
                if (!force && files != null && observed == files) return@launch
                // Older files cannot change the answer while the staged file and all newer entries agree.
                val cached = latest?.file
                if (!force && files != null && cached != null && cached in files &&
                    files.takeWhile { it != cached } == observed?.takeWhile { it != cached }) {
                    observed = files
                    return@launch
                }
                observed = files
                latest = null
                status = status.copy(review = null, checking = true, status = "Checking archive folder…")
                publish()
                clearStage(id)
                val scan = files?.let { verifyNewestArchive(it) { file -> check(file, id) } }
                if (!active || generation != request) {
                    clearStage(id)
                    return@launch
                }
                latest = scan?.latest
                val summary = scan?.let(::archiveInboxSummary) ?: "Archive folder unavailable. Reconnect the folder and try again."
                status = status.copy(review = latest?.file?.path?.fileName?.toString(), status = summary)
            } finally {
                checking = false
                status = status.copy(checking = false)
                publish()
                if (active && generation != request) refresh()
            }
        }
    }

    private suspend fun check(file: ArchiveInboxFile, id: String): ArchiveInboxCheck {
        suspend fun stage(encrypted: Boolean) = attempt {
            MacArchive(executable, file.path, id = id, savedRecoveryCode = encrypted)
                .call("unified.stage", buildJsonObject { put("automatic", true) })
        }
        val plainAttempt = stage(false)
        val encrypted = plainAttempt?.string("error") == ArchiveCodeRequired
        val response = if (encrypted) stage(true) else plainAttempt
        if (response?.flag("ok") == true) {
            return ArchiveInboxCheck.Ready(response.getValue("result").jsonObject, encrypted)
        }
        return ArchiveInboxCheck.Skip(when (response?.string("archive_issue")) {
            "missing_code" -> ArchiveInboxSkip.NeedsCode
            "keychain" -> ArchiveInboxSkip.Keychain
            "space" -> ArchiveInboxSkip.Space
            else -> when {
                encrypted -> ArchiveInboxSkip.Locked
                response?.string("error")?.contains("is empty (0 bytes)") == true -> ArchiveInboxSkip.Empty
                response?.string("error")?.contains("not a supported Mux archive") == true -> ArchiveInboxSkip.Unsupported
                else -> ArchiveInboxSkip.Incomplete
            }
        })
    }

    private suspend fun clearStage(id: String) {
        attempt { MacArchive(executable, Path.of("/"), id = id).call("archive.close") }
    }

    private fun review() {
        val selected = latest ?: return
        val id = probeId
        probeId = newProbe()
        latest = null
        status = status.copy(review = null, status = "Backup opened for review.")
        publish()
        open(MacArchive(executable, selected.file.path, id = id, savedRecoveryCode = selected.encrypted,
            verifiedReview = selected.receipt))
    }
}

private fun archiveInboxSummary(scan: ArchiveInboxScan): String {
    val skipText = scan.skipped.groupingBy { it }.eachCount().entries.joinToString(", ") { (reason, count) -> "$count ${reason.label}" }
    return when {
        scan.latest != null && skipText.isNotEmpty() -> "Backup ready to review. Newer files skipped: $skipText."
        scan.latest != null -> "Backup ready to review."
        skipText.isNotEmpty() -> "No backup ready to review ($skipText)."
        else -> "No Mux backups found in this folder."
    }
}

private suspend fun <T> attempt(action: suspend () -> T): T? = try {
    action()
} catch (error: CancellationException) {
    throw error
} catch (_: Exception) {
    null
}

private fun JsonObject.string(key: String) = this[key]?.jsonPrimitive?.contentOrNull.orEmpty()
private fun JsonObject.flag(key: String) = this[key]?.jsonPrimitive?.booleanOrNull == true
