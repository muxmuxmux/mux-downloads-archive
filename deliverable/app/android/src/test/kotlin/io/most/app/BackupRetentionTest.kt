package io.most.app

import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.assertNull
import org.junit.Test

class BackupRetentionTest {
    private val copies = (1..5).map { VerifiedBackup("synthetic-$it", "digest-$it", 10) }

    @Test
    fun initialAndWeeklyTriggersShareOneFirstAttempt() {
        val finished = 10_000L
        assertTrue(acceptBackupTrigger(true, true, 0, finished))
        assertTrue(acceptBackupTrigger(false, true, 0, finished))
        assertFalse(acceptBackupTrigger(true, false, finished, finished + 1))
        assertFalse(acceptBackupTrigger(false, false, finished, finished - 1))
        assertFalse(acceptBackupTrigger(false, false, finished, finished + 1000))
        assertTrue(acceptBackupTrigger(false, false, finished, finished + BackupIntervalMillis))
        assertTrue(acceptBackupTrigger(false, false, 0, finished))
        assertFalse(acceptBackupTrigger(true, false, 0, finished))
    }

    @Test
    fun replacesLegacyDailyJobsAndKeepsHealthyWeeklyRegistration() {
        val generation = "schedule"
        assertEquals(604_800_000L, BackupIntervalMillis)
        assertEquals(43_200_000L, BackupFlexMillis)
        assertTrue(needsWeeklyBackupRegistration(generation, generation, 86_400_000L, 7_200_000L, 0))
        assertTrue(needsWeeklyBackupRegistration(generation, generation, BackupIntervalMillis, BackupFlexMillis, 0))
        assertTrue(needsWeeklyBackupRegistration(generation, generation, BackupIntervalMillis, BackupIntervalMillis, BackupIntervalMillis))
        assertTrue(needsWeeklyBackupRegistration(generation, "old", BackupIntervalMillis, BackupFlexMillis, BackupIntervalMillis))
        assertTrue(needsWeeklyBackupRegistration(generation, null, null, null, null))
        assertFalse(needsWeeklyBackupRegistration(generation, generation, BackupIntervalMillis, BackupFlexMillis, BackupIntervalMillis))
    }

    @Test
    fun estimatesRetainedSpaceFromTheChosenCount() {
        assertEquals(2, DefaultBackupRetention)
        assertEquals(200L, estimatedBackupRetentionBytes(DefaultBackupRetention, 100))
        assertEquals(700L, estimatedBackupRetentionBytes(7, 100))
        assertNull(estimatedBackupRetentionBytes(2, null))
        assertNull(estimatedBackupRetentionBytes(2, 0))
        assertNull(estimatedBackupRetentionBytes(2, Long.MAX_VALUE))
        assertNull(estimatedBackupRetentionBytes(0, 100))
    }

    @Test
    fun keepsTheNewestConfiguredCountInWriteOrder() = runBlocking {
        for (count in listOf(1, 3)) {
            val deleted = mutableListOf<VerifiedBackup>()
            val kept = pruneVerifiedBackups(copies, count, verify = { true }, delete = { deleted.add(it) })
            assertEquals(copies.takeLast(count), kept)
            assertEquals(copies.dropLast(count), deleted)
        }
    }

    @Test
    fun retentionCountsVerifiedOwnedCopiesAcrossPlaintextSuffixes() = runBlocking {
        val ledger = listOf("old.most", "middle.mux", "recent.most", "latest.mux").map {
            VerifiedBackup("content://fixture/document/$it", "digest-$it", 10)
        }
        val deleted = mutableListOf<VerifiedBackup>()
        val remaining = pruneVerifiedBackups(ledger, 2, verify = { true }, delete = { deleted.add(it) })
        assertEquals(ledger.take(2), deleted)
        assertEquals(ledger.takeLast(2), remaining)
    }

    @Test
    fun failureToVerifyTheLatestCopyPreventsAllDeletion() = runBlocking {
        val deleted = mutableListOf<VerifiedBackup>()
        val kept = pruneVerifiedBackups(copies, 1, verify = { it != copies.last() }, delete = { deleted.add(it) })
        assertEquals(copies, kept)
        assertEquals(emptyList<VerifiedBackup>(), deleted)
    }

    @Test
    fun mismatchedAndUnremovableDocumentsStayTracked() = runBlocking {
        val attempted = mutableListOf<VerifiedBackup>()
        val kept = pruneVerifiedBackups(copies, 1,
            verify = { it != copies[0] },
            delete = {
                attempted.add(it)
                it != copies[1]
            })
        assertEquals(listOf(copies[1], copies[2], copies[3]), attempted)
        assertEquals(listOf(copies[0], copies[1], copies.last()), kept)
    }
}
