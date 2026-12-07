package io.most.app

import org.junit.Assert.*
import org.junit.Test

class ProviderReimportAuthorizationTest {
    private val current = ProviderReimportIdentity("ready-row", "verified-receipt", "session-digest", 4, "whole-document-signature")

    @Test fun oneDeliberateActionCanBeConsumedOnlyOnce() {
        val permit = ProviderReimportAuthorization(current)
        assertTrue(permit.consume(current))
        assertFalse(permit.consume(current))
    }

    @Test fun changedRowReceiptSessionNavigationOrDocumentCannotClaim() {
        for (changed in listOf(current.copy(rowKey="another-row"), current.copy(receiptKey="another-receipt"),
            current.copy(sessionFingerprint="another-session"), current.copy(navigation=5),
            current.copy(documentSignature="changed-document"))) {
            val permit = ProviderReimportAuthorization(current)
            assertFalse(permit.consume(changed))
            assertTrue(permit.consume(current))
        }
    }

    @Test fun pendingContinuationIsNotAnotherAuthorization() {
        val receipt = ProviderBrowserReceipt("verified-receipt", "complete", null, 1700000000000, 7, 7)
        val attempt = ProviderReimportAttempt(current, receipt)
        assertTrue(attempt.start(current))
        assertTrue(attempt.authorizeRead(current, false))
        assertFalse(attempt.authorizeRead(current, false))
        assertFalse(attempt.authorizeRead(current.copy(rowKey="another-row"), true))
        assertFalse(attempt.authorizeRead(current.copy(sessionFingerprint="another-session"), true))
        assertFalse(attempt.authorizeRead(current.copy(navigation=5), true))
        assertFalse(attempt.authorizeRead(current.copy(documentSignature="changed-document"), true))
        assertTrue(attempt.authorizeRead(current, true))
        assertFalse(attempt.start(current))
    }

    @Test fun navigationInvalidatesAnUnboundAttempt() {
        val receipt = ProviderBrowserReceipt("verified-receipt", "complete", null, 1700000000000, 1, 1)
        val attempt = ProviderReimportAttempt(current, receipt)
        assertTrue(attempt.start(current))
        assertFalse(attempt.bound)
        attempt.invalidate()
        assertFalse(attempt.authorizeRead(current, false))
    }

    @Test fun metadataScanRetainsOnlyTheSameVerifiedDocumentNotADateMatch() {
        val binding = mapOf("same-day-row" to "verified-collection")
        assertEquals(binding, retainProviderReceiptBindings(binding, mapOf("same-day-row" to "doc-a"), mapOf("same-day-row" to "doc-a")))
        assertTrue(retainProviderReceiptBindings(binding, mapOf("same-day-row" to "doc-a"), mapOf("same-day-row" to "doc-b")).isEmpty())
        assertTrue(retainProviderReceiptBindings(binding, emptyMap(), mapOf("same-day-row" to "doc-a")).isEmpty())
        assertTrue(retainProviderReceiptBindings(binding, mapOf("same-day-row" to "doc-a"), emptyMap()).isEmpty())
    }

    @Test fun incompleteEvidenceCannotBecomeDateOnlyAuthorization() {
        for (incomplete in listOf(current.copy(rowKey=""), current.copy(receiptKey=""),
            current.copy(sessionFingerprint=""), current.copy(documentSignature="")))
            assertFalse(ProviderReimportAuthorization(incomplete).consume(incomplete))
    }
}
