package io.most.app

import io.most.shared.AccountExportGuide
import org.junit.Assert.*
import org.junit.Test

class ProviderExportReceiptIdentityTest {
    @Test fun metaCalendarRowCannotInheritAnOlderCompletedReceipt() {
        for (guide in listOf(AccountExportGuide.Facebook, AccountExportGuide.Instagram)) {
            assertNull(providerExportReceiptKey(guide, "same-day", emptyMap()))
            assertEquals("verified-current-collection", providerExportReceiptKey(guide, "same-day",
                mapOf("same-day" to "verified-current-collection")))
            assertNull(providerExportReceiptKey(guide, "same-day", emptyMap()))
        }
    }

    @Test fun freshSameDaySelectionsHaveSeparateCollectionsEvenWithIdenticalManifests() {
        val first = metaArchiveSelectionKey("fixture-profile", "same-day-card", "selection-a")
        val second = metaArchiveSelectionKey("fixture-profile", "same-day-card", "selection-b")
        assertNotEquals(first, second)
        assertEquals(first, metaArchiveSelectionKey("fixture-profile", "same-day-card", "selection-a"))
    }

    @Test fun linkedInExactArchiveKeyStillMatchesAfterReopen() {
        assertEquals("dated-category-key", providerExportReceiptKey(AccountExportGuide.LinkedIn,
            "dated-category-key", emptyMap()))
        assertNotEquals(providerExportReceiptKey(AccountExportGuide.LinkedIn, "connections", emptyMap()),
            providerExportReceiptKey(AccountExportGuide.LinkedIn, "larger-archive", emptyMap()))
    }
}
