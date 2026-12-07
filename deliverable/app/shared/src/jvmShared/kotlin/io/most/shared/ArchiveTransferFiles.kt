package io.most.shared

import java.io.File
import java.io.InputStream
import java.io.OutputStream
import java.security.MessageDigest
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
data class ArchiveExportReceipt(val sha256: String, val bytes: Long)

object ArchiveTransferFiles {
    fun input(file: File): ArchiveInput = object : ArchiveInput {
        override val path = file.absolutePath
        override fun remove() { file.delete() }
    }

    suspend fun copy(
        source: InputStream, destination: OutputStream? = null, expectedBytes: Long? = null,
    ): ArchiveExportReceipt {
        val task = currentCoroutineContext()
        val digest = MessageDigest.getInstance("SHA-256")
        val buf = ByteArray(64 * 1024)
        var bytes = 0L
        while (true) {
            task.ensureActive()
            val count = source.read(buf)
            if (count < 0) break
            bytes = checkedArchiveByteCount(bytes, count)
            if (expectedBytes != null && bytes > expectedBytes) throw CoreError("", "archive_integrity")
            destination?.write(buf, 0, count)
            digest.update(buf, 0, count)
        }
        return ArchiveExportReceipt(digest.digest().joinToString("") { "%02x".format(it) }, bytes)
    }

    suspend fun create(client: CoreClient, file: File): ArchiveExportReceipt {
        check(!file.exists()) { "Archive destination already exists" }
        val receipt = client.request<ArchiveExportReceipt>("archive.current.export", buildJsonObject {
            put("path", file.absolutePath)
        })
        verify(client, file, receipt)
        return receipt
    }

    suspend fun verify(client: CoreClient, file: File, receipt: ArchiveExportReceipt) {
        check(receipt.bytes > 0 && file.length() == receipt.bytes)
        val verified = client.request<ArchiveExportReceipt>("archive.current.verify_export", buildJsonObject {
            put("path", file.absolutePath)
            put("sha256", receipt.sha256)
            put("bytes", receipt.bytes)
        })
        check(verified == receipt)
    }
}

private fun checkedArchiveByteCount(bytes: Long, count: Int): Long {
    if (bytes > Long.MAX_VALUE - count) throw CoreError("", "archive_too_large")
    return bytes + count
}

class ArchiveDestinationSpace(val required: Long, val available: Long) : java.io.IOException()

suspend fun verifySavedArchive(source: InputStream, expected: ArchiveExportReceipt) {
    // The expected digest and size came from the authenticated private draft.
    if (source.use { ArchiveTransferFiles.copy(it, expectedBytes = expected.bytes) } != expected) throw CoreError("", "archive_integrity")
}

enum class ArchiveExportStage(val label: String) {
    Destination("destination selection"),
    Prepare("archive preparation"),
    Publish("destination write"),
    Readback("saved archive verification"),
    Retention("retention"),
}

fun archiveExportFailure(scheduled: Boolean, stage: ArchiveExportStage, error: Exception): ArchiveExportFailure {
    if (error is CancellationException) throw error
    if (error is ArchiveExportFailure) return error
    val code = when (error) {
        is ArchiveDestinationSpace -> "archive_disk_full"
        is CoreError -> error.code?.takeIf { it in setOf("archive_unavailable", "archive_corrupt", "archive_empty",
            "archive_unsupported", "archive_incomplete", "archive_key_required", "archive_wrong_key",
            "archive_too_large", "archive_mismatch", "archive_settings_too_large", "archive_integrity",
            "archive_disk_full", "archive_workspace_full", "destination_file_too_large") } ?: "core_error"
        is SecurityException -> "permission_denied"
        is java.nio.file.FileAlreadyExistsException -> "destination_exists"
        is java.nio.file.FileSystemException -> when (error.reason) {
            "No space left on device", "Disk quota exceeded" -> "archive_disk_full"
            "File too large" -> "destination_file_too_large"
            else -> "io_error"
        }
        is java.io.IOException -> "io_error"
        is IllegalStateException, is IllegalArgumentException -> "invalid_result"
        else -> "operation_failed"
    }
    val flow = if (scheduled) "scheduled" else "one_off"
    System.err.println("Mux archive export failed flow=$flow stage=${stage.name} code=$code")
    val detail = when (code) {
        "archive_too_large" -> "The archive exceeds the supported size."
        "archive_settings_too_large" -> "The saved settings exceed the archive size limit."
        "archive_integrity", "archive_mismatch" -> "The archive bytes did not pass an integrity check."
        "archive_workspace_full" -> "There is insufficient private storage to prepare or verify the archive."
        "archive_disk_full" -> if (error is ArchiveDestinationSpace)
            "The destination has ${formatBytes(error.available)} free and this archive needs ${formatBytes(error.required)}."
        else if (stage == ArchiveExportStage.Prepare) "There is insufficient private storage to prepare the archive."
        else "There is insufficient storage to finish writing the archive."
        "permission_denied" -> "Mux could not access the destination."
        "destination_file_too_large" -> "The selected destination cannot store a file this large."
        "destination_exists" -> "A file already uses that name. Choose a new name."
        else -> null
    }
    return ArchiveExportFailure(listOfNotNull("Export failed during ${stage.label} ($code).", detail).joinToString(" "))
}

suspend fun <Destination : Any> exportAfterChoosing(
    client: CoreClient,
    choose: suspend () -> Destination?,
    scratch: () -> File,
    publish: suspend (Destination, File, ArchiveExportReceipt, suspend (InputStream) -> Unit) -> Unit,
): Boolean {
    var stage = ArchiveExportStage.Destination
    try {
        val destination = choose() ?: return false
        return withContext(Dispatchers.IO) {
            stage = ArchiveExportStage.Prepare
            val directory = scratch()
            val draft = directory.resolve("archive.mux")
            try {
                val receipt = ArchiveTransferFiles.create(client, draft)
                stage = ArchiveExportStage.Publish
                publish(destination, draft, receipt) { source ->
                    stage = ArchiveExportStage.Readback
                    verifySavedArchive(source, receipt)
                    stage = ArchiveExportStage.Publish
                }
                true
            } finally {
                draft.delete()
                directory.delete()
            }
        }
    } catch (error: Exception) {
        throw archiveExportFailure(false, stage, error)
    }
}
