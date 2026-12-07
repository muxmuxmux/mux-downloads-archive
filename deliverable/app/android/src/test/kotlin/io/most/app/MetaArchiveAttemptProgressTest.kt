package io.most.app

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class MetaArchiveAttemptProgressTest {
    @Test fun normalImportResumesDurableCompletedParts() {
        val progress = MetaArchiveAttemptProgress(false)
        progress.refresh(setOf(1, 3))
        assertEquals(setOf(1, 3), progress.completed)
    }

    @Test fun reimportMustActuallyVerifyEveryPartDespiteExistingReceipts() {
        val progress = MetaArchiveAttemptProgress(true)
        progress.refresh(setOf(1, 2))
        assertEquals(emptySet<Int>(), progress.completed)
        assertTrue(progress.confirmImported(1))
        progress.refresh(setOf(1, 2))
        assertEquals(setOf(1), progress.completed)
        assertTrue(progress.confirmImported(1))
        assertEquals(setOf(1), progress.completed)
        assertTrue(progress.confirmImported(2))
        assertEquals(setOf(1, 2), progress.completed)
        val nextAttempt = MetaArchiveAttemptProgress(true)
        nextAttempt.refresh(setOf(1, 2))
        assertEquals(emptySet<Int>(), nextAttempt.completed)
    }

    @Test fun successfulResponseWithoutDurableReceiptCannotAdvanceAttempt() {
        val progress = MetaArchiveAttemptProgress(true)
        progress.refresh(setOf(1))
        assertFalse(progress.confirmImported(2))
        assertEquals(emptySet<Int>(), progress.completed)
        assertTrue(progress.confirmImported(1))
        progress.refresh(emptySet())
        assertEquals(emptySet<Int>(), progress.completed)
    }
}
