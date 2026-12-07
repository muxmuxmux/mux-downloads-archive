package io.most.app

import java.nio.file.Files
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

class BackupSizeEstimateTest {
    @get:Rule
    val folder = TemporaryFolder()

    @Test
    fun estimatesBeforeAnyBackupAndMultipliesTheChosenCount() {
        val live = folder.newFolder().toPath()
        val empty = estimateBackupSize(live)
        Files.write(live.resolve("most.db"), ByteArray(8192))
        Files.write(live.resolve("graph.db-wal"), ByteArray(4096))
        val before = estimateBackupSize(live)
        assertTrue(before.complete)
        assertEquals(empty.sourceBytes + 8192 + 4096 + 2048, before.sourceBytes)
        assertTrue(before.oneCopy(true) > before.oneCopy(false))
        assertEquals(2 * before.oneCopy(true), estimatedBackupRetentionBytes(2, before.oneCopy(true)))
        assertEquals(7 * before.oneCopy(true), estimatedBackupRetentionBytes(7, before.oneCopy(true)))
    }

    @Test
    fun countsArchiveSourcesOnceAndSkipsUnrelatedOrLinkedFiles() {
        val live = folder.newFolder().toPath()
        val baseline = estimateBackupSize(live)
        val recovery = Files.createDirectories(live.resolve("portable-recovery"))
        val savedBucket = Files.createDirectories(recovery.resolve("blobs/00"))
        val currentBucket = Files.createDirectories(live.resolve("blobs/00"))
        val hash = "0".repeat(64)
        Files.write(recovery.resolve("storage.sqlite"), ByteArray(4096))
        Files.write(savedBucket.resolve(hash), ByteArray(2048))
        Files.write(currentBucket.resolve(hash), ByteArray(2048))
        val measured = estimateBackupSize(live)
        assertEquals(baseline.sourceBytes + 4096 + 2048 + 2048, measured.sourceBytes)
        val unrelated = Files.write(live.resolve("account.key"), ByteArray(4096))
        Files.write(currentBucket.resolve("scratch.tmp"), ByteArray(4096))
        Files.createSymbolicLink(currentBucket.resolve("00" + "1".repeat(62)), unrelated)
        assertEquals(measured, estimateBackupSize(live))
    }

    @Test
    fun reportsAnIncompleteScanWhenTheEntryBudgetIsExhausted() {
        val live = folder.newFolder().toPath()
        val bucket = Files.createDirectories(live.resolve("blobs/00"))
        for (digit in '1'..'3') {
            Files.write(bucket.resolve("00" + digit.toString().repeat(62)), ByteArray(1024))
        }
        val bounded = estimateBackupSize(live, maxBlobEntries = 2)
        assertFalse(bounded.complete)
        assertTrue(bounded.sourceBytes < estimateBackupSize(live).sourceBytes)
        assertTrue(estimateBackupSize(live, maxBlobEntries = 3).complete)
    }
}
