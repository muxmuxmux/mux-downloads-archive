package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

class ProviderImportEntryTest {
    @Test
    fun normalEntriesAlwaysInspectExistingExports() {
        val statuses = listOf(
            FileImportStatus(),
            FileImportStatus(exportState = "connected"),
            FileImportStatus(exportState = "waiting"),
            FileImportStatus(exportState = "complete", at = 42),
            FileImportStatus(exportIssue = "sign_in"),
            FileImportStatus(exportIssue = "error", exportDetail = "provider_error"),
            FileImportStatus(exportIssue = "error", exportDetail = "expired"),
            FileImportStatus(exportDetail = "reading"),
        )
        for (status in statuses) assertEquals(AccountExportMode.Check, providerImportEntryMode(status))
    }

    @Test
    fun passwordReturnReusesPendingProviderBrowser() {
        assertEquals(AccountExportMode.Resume,
            providerImportEntryMode(FileImportStatus(exportIssue = "reauth_required")))
    }

    @Test
    fun aSingleEligibleImportAccountIsUsedWithoutAPicker() {
        val alice = Account(id = "instagram:alice", network = "instagram")
        val bob = Account(id = "instagram:bob", network = "instagram")
        assertEquals(alice, chosenImportAccount(listOf(alice), null))
        assertEquals(null, chosenImportAccount(listOf(alice, bob), null))
        assertEquals(bob, chosenImportAccount(listOf(alice, bob), bob.id))
        assertEquals(null, chosenImportAccount(emptyList(), null))
        // A stale choice from another profile does not override the only eligible account.
        assertEquals(alice, chosenImportAccount(listOf(alice), "instagram:carol"))
    }
}
