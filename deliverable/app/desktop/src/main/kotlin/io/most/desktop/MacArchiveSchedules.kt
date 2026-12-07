package io.most.desktop

import io.most.shared.*
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.awt.Frame
import java.io.File
import java.io.InputStream
import java.nio.file.Files
import java.nio.file.LinkOption.NOFOLLOW_LINKS
import java.nio.file.Path
import java.nio.file.StandardCopyOption.ATOMIC_MOVE
import java.nio.file.StandardCopyOption.REPLACE_EXISTING
import java.nio.file.StandardOpenOption.CREATE_NEW
import java.nio.file.StandardOpenOption.READ
import java.nio.file.StandardOpenOption.WRITE
import java.nio.file.attribute.BasicFileAttributes
import java.nio.file.attribute.PosixFilePermissions
import java.util.prefs.Preferences

internal class MacArchiveSchedules(
    client: HostClient,
    private val prefs: Preferences,
    private val window: Frame,
    private val scope: CoroutineScope,
) : ArchiveScheduler(client) {
    private val privateDirectory = Path.of(System.getProperty("user.home"), "Library", "Application Support", "mux", "archive-schedule")
    private val recordFile get() = privateDirectory.resolve("state.json")
    private var initialized = false

    fun bind() { ArchiveScheduleHook.controller = this }

    fun unbind() {
        if (ArchiveScheduleHook.controller === this) ArchiveScheduleHook.controller = null
    }

    suspend fun poll() {
        tick()
        if (!initialized) {
            refresh()
            initialized = true
        }
    }

    override fun chooseFolder() {
        val chosen = chooseMacFolder(window, "Choose Mux archive folder") ?: return
        scope.launch {
            try {
                setFolder(withContext(Dispatchers.IO) { chosen.toRealPath().toString() })
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (_: Exception) {
                folderSelectionFailed("Choose a folder Mux can read and write.")
            }
        }
    }

    override fun load(): ArchiveScheduleRecord {
        if (Files.exists(recordFile, NOFOLLOW_LINKS)) return MostJson.decodeFromString(Files.readString(recordFile))
        val previous = prefs.get("archive-import-folder", null)
        val inheritedInbox = prefs.get("exchange-inbox", null)
        val conflicting = !previous.isNullOrBlank() && !inheritedInbox.isNullOrBlank() &&
            Path.of(previous).normalize() != Path.of(inheritedInbox).normalize()
        return ArchiveScheduleRecord(
            folder = (previous ?: inheritedInbox)?.takeUnless { it.isBlank() || conflicting },
            folderConflict = conflicting,
        ).also(::save)
    }

    private fun privateDir(): Path = Files.createDirectories(privateDirectory,
        PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rwx------")))

    override fun save(record: ArchiveScheduleRecord) {
        val draft = Files.createTempFile(privateDir(), "schedule-state-", ".tmp")
        try {
            val data = MostJson.encodeToString(ArchiveScheduleRecord.serializer(), record).encodeToByteArray()
            java.nio.channels.FileChannel.open(draft, WRITE).use { file ->
                val buffer = java.nio.ByteBuffer.wrap(data)
                while (buffer.hasRemaining()) file.write(buffer)
                file.force(true)
            }
            Files.move(draft, recordFile, ATOMIC_MOVE, REPLACE_EXISTING)
        } finally {
            Files.deleteIfExists(draft)
        }
    }

    override fun folder(id: String): ArchiveScheduleFolder = MacArchiveScheduleFolder(Path.of(id))
    override fun stage(): File = Files.createTempDirectory(privateDir(), "archive-").resolve("stage.mux").toFile()
}

internal class MacArchiveScheduleFolder(private val root: Path) : ArchiveScheduleFolder {
    private val rootKey = attrs(root).fileKey()
    init { verifyRoot() }

    private fun verifyRoot() {
        val attributes = attrs(root)
        check(attributes.isDirectory && attributes.fileKey() == rootKey && Files.isReadable(root) && Files.isWritable(root))
    }
    override val label: String get() = root.fileName?.toString() ?: root.toString()

    private fun attrs(path: Path): BasicFileAttributes = Files.readAttributes(path, BasicFileAttributes::class.java, NOFOLLOW_LINKS)

    private fun entry(path: Path, attributes: BasicFileAttributes = attrs(path)) = ArchiveFolderEntry(
        path.fileName.toString(), path.fileName.toString(), attributes.size(), attributes.lastModifiedTime().toMillis(),
        Files.isReadable(path), attributes.fileKey()?.toString(),
    )

    override suspend fun entries(): List<ArchiveFolderEntry> {
        verifyRoot()
        return Files.newDirectoryStream(root).use { children ->
            children.mapIndexedNotNull { index, path ->
                check(index < 4096)
                val info = try {
                    attrs(path)
                } catch (_: java.nio.file.NoSuchFileException) {
                    return@mapIndexedNotNull null
                } catch (_: java.io.IOException) {
                    return@mapIndexedNotNull ArchiveFolderEntry(path.fileName.toString(), path.fileName.toString(), null, 0, false)
                }
                if (info.isRegularFile) entry(path, info) else null
            }
        }
    }

    private fun checked(entry: ArchiveFolderEntry): Path {
        verifyRoot()
        val path = root.resolve(entry.id)
        check(path.parent == root && path.fileName.toString() == entry.name)
        val current = attrs(path)
        check(current.isRegularFile && (entry.version == null || current.fileKey()?.toString() == entry.version))
        return path
    }

    override fun open(entry: ArchiveFolderEntry): InputStream = Files.newInputStream(checked(entry), READ, NOFOLLOW_LINKS)

    override suspend fun publish(
        name: String, draft: File, fingerprint: ArchiveFingerprint,
        verify: suspend (ArchiveFolderEntry) -> Unit,
    ): ArchiveFolderEntry {
        verifyRoot()
        val target = root.resolve(name)
        requireDestinationSpace(fingerprint.bytes)
        val pending = Files.createTempFile(root, "pending-", "-$name.part")
        var pendingKey = attrs(pending).fileKey()
        var targetKey: Any? = null
        try {
            draft.inputStream().use { input ->
                Files.newOutputStream(pending, WRITE, NOFOLLOW_LINKS).use { check(input.copyArchiveTo(it) == fingerprint) }
            }
            check(open(entry(pending)).use { it.copyArchive() } == fingerprint)
            try {
                Files.createLink(target, pending)
                targetKey = pendingKey
            } catch (collision: java.nio.file.FileAlreadyExistsException) {
                throw collision
            } catch (error: Exception) {
                if (error !is UnsupportedOperationException && error !is java.nio.file.FileSystemException) throw error
                // Keep at most one destination-sized copy even on volumes without hard links.
                check(deleteCreated(pending, pendingKey))
                pendingKey = null
                requireDestinationSpace(fingerprint.bytes)
                Files.newOutputStream(target, WRITE, CREATE_NEW, NOFOLLOW_LINKS).use { output ->
                    targetKey = attrs(target).fileKey()
                    check(draft.inputStream().use { it.copyArchiveTo(output) } == fingerprint)
                }
            }
            val published = entry(target)
            verify(published)
            return published
        } catch (error: Exception) {
            deleteCreated(target, targetKey)
            throw error
        } finally {
            deleteCreated(pending, pendingKey)
        }
    }

    private fun requireDestinationSpace(bytes: Long) {
        val available = try {
            Files.getFileStore(root).usableSpace
        } catch (_: java.io.IOException) {
            return
        }
        if (available < bytes) throw ArchiveDestinationSpace(bytes, available)
    }

    private fun deleteCreated(path: Path, key: Any?): Boolean = key != null && runCatching {
        verifyRoot()
        if (attrs(path).fileKey() != key) false else {
            Files.delete(path)
            true
        }
    }.getOrDefault(false)

    override suspend fun confirmedMissing(entry: ArchiveFolderEntry): Boolean = runCatching {
        verifyRoot()
        val path = root.resolve(entry.id)
        path.parent == root && Files.notExists(path, NOFOLLOW_LINKS)
    }.getOrDefault(false)

    override suspend fun deleteOwned(archive: OwnedArchive): Boolean = try {
        val path = checked(archive.entry)
        val key = checkNotNull(attrs(path).fileKey())
        check(open(archive.entry).use { it.copyArchive() } == archive.fingerprint)
        check(attrs(path).fileKey() == key)
        Files.delete(path)
        true
    } catch (cancelled: CancellationException) {
        throw cancelled
    } catch (_: Exception) {
        false
    }
}
