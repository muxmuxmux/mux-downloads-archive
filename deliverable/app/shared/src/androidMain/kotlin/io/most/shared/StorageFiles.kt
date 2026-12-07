package io.most.shared

import java.io.IOException
import java.nio.file.FileVisitResult
import java.nio.file.Files
import java.nio.file.LinkOption.NOFOLLOW_LINKS
import java.nio.file.NoSuchFileException
import java.nio.file.Path
import java.nio.file.SimpleFileVisitor
import java.nio.file.StandardCopyOption.ATOMIC_MOVE
import java.nio.file.StandardCopyOption.REPLACE_EXISTING
import java.nio.file.attribute.BasicFileAttributes
import java.nio.file.attribute.FileTime
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean

internal data class StorageFile(val path: Path, val size: Long, val modified: Long)

internal fun walkStorage(root: Path, checkpoint: () -> Unit = {}, visit: (StorageFile) -> Unit): Boolean {
    var complete = true
    var visited = 0
    val started = System.nanoTime()

    fun next(): FileVisitResult {
        checkpoint()
        if (++visited <= 250_000 && System.nanoTime() - started < TimeUnit.SECONDS.toNanos(10)) {
            return FileVisitResult.CONTINUE
        }
        complete = false
        return FileVisitResult.TERMINATE
    }

    try {
        Files.walkFileTree(root, emptySet(), 48, object : SimpleFileVisitor<Path>() {
            override fun preVisitDirectory(dir: Path, attrs: BasicFileAttributes) = next()

            override fun visitFile(file: Path, attrs: BasicFileAttributes): FileVisitResult {
                val result = next()
                if (result == FileVisitResult.CONTINUE) {
                    if (attrs.isRegularFile) visit(StorageFile(file, attrs.size(), attrs.lastModifiedTime().toMillis()))
                    if (attrs.isDirectory) complete = false
                }
                return result
            }

            override fun visitFileFailed(file: Path, exc: IOException): FileVisitResult {
                if (exc !is NoSuchFileException) complete = false
                return next()
            }

            override fun postVisitDirectory(dir: Path, exc: IOException?): FileVisitResult {
                if (exc != null) complete = false
                return next()
            }
        })
    } catch (_: IOException) {
        complete = false
    }
    return complete
}

internal const val MiB = 1024L * 1024
internal const val CacheStepMiB = 32
internal const val MinCacheMiB = 1024
internal const val MaxCacheMiB = 30 * 1024
internal const val DefaultCacheMiB = 5 * 1024

internal fun initialCacheLimit(saved: Int, legacy: List<Int>): Int {
    if (saved > 0 && saved % CacheStepMiB == 0) {
        return saved.coerceIn(MinCacheMiB, MaxCacheMiB)
    }
    if (legacy.size != 3 || legacy.any { it !in 1..1024 }) return DefaultCacheMiB

    // Preserve the effective budget inherited from the old per-cache limits.
    val rounded = (legacy.sum() + CacheStepMiB - 1) / CacheStepMiB * CacheStepMiB
    return rounded.coerceIn(MinCacheMiB, 2048)
}

internal class CacheBucket(val root: Path, private val owns: Regex, private val temporary: Boolean = true) {
    fun isOwned(file: Path): Boolean {
        if (!file.startsWith(root)) return false
        val relative = root.relativize(file)
        val name = relative.fileName.toString()
        return owns.matches(relative.toString()) || temporary && TempName.matches(name) &&
            owns.matches(relative.resolveSibling(name.substringBefore(".most-tmp-")).toString())
    }

    fun path(name: String): Path? {
        val file = root.resolve(name).normalize()
        return file.takeIf { it.startsWith(root) && owns.matches(root.relativize(it).toString()) && safe(it) }
    }

    fun safe(file: Path): Boolean {
        var part: Path? = file
        while (part != null && part.startsWith(root)) {
            if (Files.isSymbolicLink(part)) return false
            part = part.parent
        }
        return true
    }

    private companion object {
        val TempName = Regex(".+\\.most-tmp-[0-9]+\\.tmp")
    }
}

/** Shared lock and eviction order for every file owner in the reclaimable cache. */
internal class CacheBudget(
    private val buckets: List<CacheBucket>,
    private val load: () -> Int,
    private val save: (Int) -> Boolean,
    private val now: () -> Long = System::currentTimeMillis,
) {
    private data class Entry(val file: StorageFile, val bucket: CacheBucket, var used: Long = file.modified)
    private var generation = 0L
    private var limit: Int? = null
    private var index: MutableMap<Path, Entry>? = null
    private var bytes = 0L
    private val borrowed = mutableMapOf<Path, Int>()
    private val clearOnRelease = mutableSetOf<Path>()

    @Synchronized fun limitMiB(): Int = limit ?: load().also { limit = it }

    @Synchronized fun read(bucket: CacheBucket, name: String): CacheRead {
        val path = bucket.path(name)
        val data = if (path != null && Files.isRegularFile(path, NOFOLLOW_LINKS)) {
            try {
                if (Files.size(path) > 5 * MiB) null else {
                    CachedBytes(Files.readAllBytes(path), Files.getLastModifiedTime(path, NOFOLLOW_LINKS).toMillis()).also {
                        if (index == null) scan()
                        index?.get(path)?.used = now()
                    }
                }
            } catch (_: IOException) { null }
        } else null
        return CacheRead(generation, data)
    }

    @Synchronized fun write(bucket: CacheBucket, name: String, content: ByteArray, ticket: CacheRead) {
        if (ticket.generation != generation) return
        val file = bucket.path(name) ?: return
        val ceiling = limitMiB() * MiB
        if (content.size > ceiling || !trim(ceiling - content.size, replacing = file)) return
        try {
            Files.createDirectories(file.parent)
            val temporary = Files.createTempFile(file.parent, "${file.fileName}.most-tmp-", ".tmp")
            try {
                Files.write(temporary, content)
                Files.move(temporary, file, REPLACE_EXISTING, ATOMIC_MOVE)
                val time = Files.getLastModifiedTime(file, NOFOLLOW_LINKS).toMillis()
                val entry = Entry(StorageFile(file, content.size.toLong(), time), bucket, now())
                bytes += entry.file.size - (index?.put(file, entry)?.file?.size ?: 0)
            } finally {
                Files.deleteIfExists(temporary)
            }
        } catch (_: IOException) {
            // The caller still has the fetched bytes. Rescan before the next write.
            index = null
        }
    }

    @Synchronized fun fileGeneration(): Long = generation

    /** A file borrower holds the pathname stable across budget trims and cache clearing. */
    @Synchronized fun borrowFile(bucket: CacheBucket, name: String): CacheFileLease? {
        val path = bucket.path(name) ?: return null
        if (!Files.isRegularFile(path, NOFOLLOW_LINKS)) return null
        return try {
            val size = Files.size(path)
            val recent = now()
            if (index == null) scan()
            index?.get(path)?.used = recent
            // Blob hits have no freshness TTL. Preserve their recency across process restarts.
            try { Files.setLastModifiedTime(path, FileTime.fromMillis(recent)) } catch (_: IOException) { }
            leaseFile(bucket, path, size)
        } catch (_: IOException) { null }
    }

    /** Adopt a completed scratch file. A Clear issued during extraction fences this write out. */
    @Synchronized fun adoptFile(bucket: CacheBucket, name: String, source: Path, ticket: Long): CacheFileLease? {
        if (ticket != generation) return null
        val file = bucket.path(name) ?: return null
        borrowFile(bucket, name)?.let { return it }
        if (!Files.isRegularFile(source, NOFOLLOW_LINKS)) return null
        return try {
            val size = Files.size(source)
            val ceiling = limitMiB() * MiB
            if (size > ceiling || !trim(ceiling - size, replacing = file)) return null
            Files.createDirectories(file.parent)
            Files.move(source, file, REPLACE_EXISTING, ATOMIC_MOVE)
            val recent = now()
            try { Files.setLastModifiedTime(file, FileTime.fromMillis(recent)) } catch (_: IOException) { }
            val entry = Entry(StorageFile(file, size, recent), bucket)
            bytes += size - (index?.put(file, entry)?.file?.size ?: 0)
            leaseFile(bucket, file, size)
        } catch (_: IOException) {
            index = null
            null
        }
    }

    private fun leaseFile(bucket: CacheBucket, path: Path, size: Long): CacheFileLease {
        borrowed[path] = (borrowed[path] ?: 0) + 1
        return CacheFileLease(path, size) { releaseFile(bucket, path) }
    }

    @Synchronized private fun releaseFile(bucket: CacheBucket, path: Path) {
        val count = borrowed.getValue(path)
        if (count > 1) {
            borrowed[path] = count - 1
            return
        }
        borrowed.remove(path)
        if (!clearOnRelease.remove(path)) return
        if (!bucket.safe(path)) {
            index = null
            return
        }
        try {
            Files.deleteIfExists(path)
            bytes -= index?.remove(path)?.file?.size ?: 0
        } catch (_: IOException) {
            index = null
        }
    }

    @Synchronized fun update(value: Int): Boolean {
        if (value !in MinCacheMiB..MaxCacheMiB || value % CacheStepMiB != 0) return false
        if (!scan() || !trim(value * MiB) || !save(value)) return false
        limit = value
        return true
    }

    @Synchronized fun refresh(): Boolean = scan() && trim(limitMiB() * MiB)

    @Synchronized fun clear(): Boolean {
        generation++
        return scan() && trim(0, clear = true)
    }

    private fun scan(): Boolean {
        val previous = index
        val entries = mutableMapOf<Path, Entry>()
        for (bucket in buckets) {
            if (Files.isSymbolicLink(bucket.root) || !walkStorage(bucket.root) { file ->
                    if (bucket.isOwned(file.path)) {
                        val used = previous?.get(file.path)?.takeIf { it.file == file }?.used ?: file.modified
                        entries[file.path] = Entry(file, bucket, used)
                    }
                }) {
                index = null
                return false
            }
        }
        index = entries
        bytes = entries.values.sumOf { it.file.size }
        return true
    }

    private fun trim(target: Long, replacing: Path? = null, clear: Boolean = false): Boolean {
        val files = index ?: if (scan()) checkNotNull(index) else return false
        val replaced = files[replacing]?.file?.size ?: 0
        if (!clear && bytes - replaced <= target) return true
        for ((file, entry) in files.entries.sortedWith(compareBy({ it.value.used }, { it.key.toString() }))) {
            if (!clear && bytes - replaced <= target) break
            if (file == replacing) continue
            if (file in borrowed) {
                if (clear) clearOnRelease.add(file)
                continue
            }
            if (!entry.bucket.safe(file)) {
                index = null
                return false
            }
            try {
                Files.deleteIfExists(file)
            } catch (_: IOException) {
                index = null
                return false
            }
            files.remove(file)
            bytes -= entry.file.size
        }
        return clear || bytes - replaced <= target
    }
}

internal class CacheFileLease(val path: Path, val size: Long, private val release: () -> Unit) : AutoCloseable {
    private val closed = AtomicBoolean()
    override fun close() {
        if (closed.compareAndSet(false, true)) release()
    }
}

internal data class CachedBytes(val bytes: ByteArray, val modified: Long) {
    fun fresh(maxAgeMs: Long) = System.currentTimeMillis() - modified < maxAgeMs
}

internal data class CacheRead(val generation: Long, val data: CachedBytes?)
