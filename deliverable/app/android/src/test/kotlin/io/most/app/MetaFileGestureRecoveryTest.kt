package io.most.app

import org.junit.Assert.*
import org.junit.Test

class MetaFileGestureRecoveryTest {
    @Test fun missedAssistedClickOffersOnlyOneSameFileTrustedRetry() {
        val recovery = MetaFileGestureRecovery()
        recovery.started(100)
        assertFalse(recovery.offerIfDue(2_099))
        assertFalse(recovery.permitsSelectedRetry(1, 1))
        assertTrue(recovery.offerIfDue(2_100))
        assertTrue(recovery.permitsSelectedRetry(1, 1))
        assertFalse(recovery.permitsSelectedRetry(1, 2))
        assertFalse(recovery.permitsSelectedRetry(null, 1))
        recovery.trustedRetry()
        assertFalse(recovery.permitsSelectedRetry(1, 1))
        assertFalse(recovery.offerIfDue(200_000))
    }

    @Test fun nextFileGetsIndependentRecoveryOnlyAfterPriorReceipt() {
        val recovery = MetaFileGestureRecovery()
        recovery.started(0)
        assertTrue(recovery.offerIfDue(2_000))
        recovery.clear()
        assertFalse(recovery.permitsSelectedRetry(2, 2))
        recovery.started(3_000)
        assertFalse(recovery.offerIfDue(4_999))
        assertTrue(recovery.offerIfDue(5_000))
        assertTrue(recovery.permitsSelectedRetry(2, 2))
        assertFalse(recovery.permitsSelectedRetry(2, 1))
    }

    @Test fun guidanceKeepsExactFileAndReceiptCountAfterTimeout() {
        assertEquals("0 of 7 files imported. The provider hasn’t delivered file 1.",
            metaFileGestureGuidance(1, 7, 0))
        assertEquals("2 of 7 files imported. The provider hasn’t delivered file 3.",
            metaFileGestureGuidance(3, 7, 2))
    }
}
