package io.most.app

import java.io.IOException
import java.nio.file.DirectoryIteratorException
import java.nio.file.Files
import java.nio.file.LinkOption.NOFOLLOW_LINKS
import java.nio.file.NoSuchFileException
import java.nio.file.Path
import java.nio.file.attribute.BasicFileAttributes

internal data class BackupSizeEstimate(val sourceBytes: Long, val complete: Boolean) {
    fun oneCopy(encrypted: Boolean): Long {
        val envelopeBytes = if (encrypted) 4096 + sourceBytes / 100 else 0
        return (sourceBytes + envelopeBytes).coerceAtMost(DataArchive.MaxInputBytes)
    }
}

private const val ArchiveBaseBytes = 256L * 1024
private const val PerEntryBytes = 1024L
private const val MaxBlobEntries = 2048
private val BlobName = Regex("[0-9a-f]{64}")

/** Size metadata only. Core determines which records and referenced attachments are eligible. */
internal fun estimateBackupSize(live: Path, maxBlobEntries: Int = MaxBlobEntries): BackupSizeEstimate {
    require(maxBlobEntries in 1..MaxBlobEntries)
    var bytes = ArchiveBaseBytes
    var complete = true
    var remaining = maxBlobEntries
    val seen = mutableSetOf<String>()

    fun attributes(path: Path): BasicFileAttributes? = try {
        Files.readAttributes(path, BasicFileAttributes::class.java, NOFOLLOW_LINKS)
    } catch (_: NoSuchFileException) {
        null
    } catch (_: IOException) {
        complete = false
        null
    }

    fun addFile(path: Path): Boolean {
        val size = attributes(path)?.takeIf { it.isRegularFile }?.size() ?: return false
        if (size <= 0) return false
        bytes = (bytes + size.coerceAtMost(DataArchive.MaxInputBytes) + PerEntryBytes)
            .coerceAtMost(DataArchive.MaxInputBytes)
        return true
    }

    fun addBlobs(root: Path) {
        if (attributes(root)?.isDirectory != true) return
        for (index in 0..255) {
            val prefix = index.toString(16).padStart(2, '0')
            val bucket = root.resolve(prefix)
            if (attributes(bucket)?.isDirectory != true) continue
            try {
                Files.newDirectoryStream(bucket).use { entries ->
                    for (entry in entries) {
                        if (remaining == 0) {
                            complete = false
                            return
                        }
                        remaining--
                        val name = entry.fileName.toString()
                        if (name.startsWith(prefix) && BlobName.matches(name) && name !in seen && addFile(entry)) {
                            seen.add(name)
                        }
                    }
                }
            } catch (_: IOException) {
                complete = false
            } catch (_: DirectoryIteratorException) {
                complete = false
            }
        }
    }

    for (name in listOf("most.db", "most.db-wal", "graph.db", "graph.db-wal", "settings.json")) {
        addFile(live.resolve(name))
    }
    val recovery = live.resolve("portable-recovery")
    if (attributes(recovery)?.isDirectory == true) {
        addFile(recovery.resolve("storage.sqlite"))
        addBlobs(recovery.resolve("blobs"))
    }
    addBlobs(live.resolve("blobs"))
    return BackupSizeEstimate(bytes, complete)
}
