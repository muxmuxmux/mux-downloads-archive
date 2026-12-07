package io.most.shared

import java.io.IOException
import java.nio.file.Files
import java.nio.file.Path
import java.nio.file.attribute.FileTime
import java.util.concurrent.TimeUnit
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

class EmailAttachmentStorageTest {
    private inline fun withDirectory(test: (Path) -> Unit) {
        val dir = Files.createTempDirectory("most-email-attachment")
        try {
            test(dir)
        } finally {
            dir.toFile().deleteRecursively()
        }
    }

    @Test
    fun clearWaitsForEveryBorrowerAndFencesAnInFlightExtraction() = withDirectory { root ->
        val bucket = CacheBucket(root.resolve("cache"), emailAttachmentKey, temporary = false)
        val original = Files.write(root.resolve("incoming"), byteArrayOf(1, 2, 3))
        val key = "a".repeat(64)
        val budget = CacheBudget(listOf(bucket), load = { 1 }, save = { true })
        val generation = budget.fileGeneration()
        val first = assertNotNull(budget.adoptFile(bucket, key, original, generation))
        val second = assertNotNull(budget.borrowFile(bucket, key))

        assertFalse(Files.exists(original))
        assertEquals(first.path, second.path)
        assertTrue(budget.clear())
        assertTrue(Files.exists(first.path))
        first.close()
        first.close()
        assertTrue(Files.exists(second.path))

        val interrupted = Files.write(root.resolve("late"), byteArrayOf(4))
        assertNull(budget.adoptFile(bucket, "b".repeat(64), interrupted, generation))
        assertTrue(Files.exists(interrupted))
        second.close()
        assertFalse(Files.exists(second.path))
        assertNull(budget.borrowFile(bucket, key))
    }

    @Test
    fun borrowPersistsRecencyAcrossRestartAndSharesEvictionOrder() = withDirectory { root ->
        val attachments = CacheBucket(root.resolve("attachments"), emailAttachmentKey, temporary = false)
        val tiles = CacheBucket(root.resolve("tiles"), Regex("[0-9]+"))
        val attachmentKey = "c".repeat(64)
        val attachment = Files.write(Files.createDirectories(attachments.root).resolve(attachmentKey), byteArrayOf(1))
        val tile = Files.write(Files.createDirectories(tiles.root).resolve("1"), byteArrayOf(2))
        Files.setLastModifiedTime(attachment, FileTime.fromMillis(1000))
        Files.setLastModifiedTime(tile, FileTime.fromMillis(2000))
        val budget = CacheBudget(listOf(tiles, attachments), load = { 1 }, save = { true }, now = { 3000 })
        assertNotNull(budget.borrowFile(attachments, attachmentKey)).close()

        val restarted = CacheBudget(listOf(tiles, attachments), load = { 1 }, save = { true }, now = { 4000 })
        val extracted = root.resolve("extracted")
        java.io.RandomAccessFile(extracted.toFile(), "rw").use { it.setLength(MiB - 1) }
        assertNotNull(restarted.adoptFile(attachments, "d".repeat(64), extracted, restarted.fileGeneration())).close()
        assertTrue(Files.exists(attachment))
        assertFalse(Files.exists(tile))
    }

    @Test
    fun handoffsAreReusedAndActiveFilesAreNotDisplacedAtCapacity() = withDirectory { root ->
        var now = TimeUnit.DAYS.toMillis(30)
        val stage = root.resolve("shares")
        val store = AttachmentShareStore(stage, maxBytes = 3, maxFiles = 2, now = { now })
        val source = Files.write(root.resolve("private"), byteArrayOf(1, 2, 3))
        val key = "e".repeat(64)
        val first = store.stage(key, "../drawings.pdf", source)
        assertEquals("drawings.pdf", first.fileName.toString())
        assertEquals(first, store.stage(key, "other label.pdf", source))
        assertTrue(Files.readAllBytes(first).contentEquals(Files.readAllBytes(source)))
        assertFailsWith<IOException> { store.stage("f".repeat(64), "other.pdf", source) }
        assertTrue(Files.exists(first))

        now += TimeUnit.DAYS.toMillis(8)
        val second = store.stage("f".repeat(64), "other.pdf", source)
        assertFalse(Files.exists(first))
        assertFalse(Files.exists(first.parent))
        assertTrue(Files.exists(second))
        assertFailsWith<IllegalArgumentException> { store.stage("../outside", "other.pdf", source) }
    }

    @Test
    fun cleanupOnlyRemovesInterruptedOwnedPathsAndRejectsSymlinks() = withDirectory { root ->
        val now = TimeUnit.DAYS.toMillis(30)
        val key = "a".repeat(64)
        val extract = Files.createDirectories(root.resolve("extractions"))
        val old = Files.write(extract.resolve("part-$key-12.tmp"), byteArrayOf(1))
        val recent = Files.write(extract.resolve("part-$key-13.tmp"), byteArrayOf(2))
        val unknown = Files.write(extract.resolve("user-file"), byteArrayOf(3))
        Files.setLastModifiedTime(old, FileTime.fromMillis(now - TimeUnit.HOURS.toMillis(2)))
        Files.setLastModifiedTime(recent, FileTime.fromMillis(now))
        Files.setLastModifiedTime(unknown, FileTime.fromMillis(0))
        val symlink = Files.createSymbolicLink(extract.resolve("part-$key-14.tmp"), unknown)
        assertEquals(key, attachmentExtractionKey(extract, recent))
        assertNull(attachmentExtractionKey(extract, symlink))
        assertNull(attachmentExtractionKey(root, recent))
        clearInterruptedAttachmentExtractions(extract, now)
        assertFalse(Files.exists(old))
        assertTrue(Files.exists(recent))
        assertTrue(Files.exists(unknown))

        val share = Files.createDirectories(root.resolve("shares"))
        val interrupted = Files.createDirectories(share.resolve(key)).resolve(".share-21.tmp")
        val empty = Files.createDirectories(share.resolve("b".repeat(64)))
        Files.write(interrupted, byteArrayOf(4))
        AttachmentShareStore(share, now = { now }).cleanup()
        assertFalse(Files.exists(interrupted.parent))
        assertFalse(Files.exists(empty))
    }
}
