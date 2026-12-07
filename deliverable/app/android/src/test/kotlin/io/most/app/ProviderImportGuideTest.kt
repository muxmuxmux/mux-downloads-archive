package io.most.app

import io.most.shared.providerImportProblem
import org.junit.Assert.assertEquals
import org.junit.Test

class ProviderImportGuideTest {
    private val ready = ProviderActionContext(
        account = ProviderActionAccount.Verified,
        listingState = ProviderExportState.Ready,
    )

    @Test
    fun verifiedReadyListYieldsToPasswordAndPinnedFileGuidance() {
        fun guide(context: ProviderActionContext, phase: ExportRunPhase, issue: String? = null) =
            providerImportGuide(context, phase, "Checking the export", "Sign in on the provider page.",
                issue = issue, exportListObserved = true)

        assertEquals(ProviderImportGuide.Exports, guide(ready, ExportRunPhase.ImportReady))
        assertEquals(ProviderImportGuide.Instruction("Enter your password on the provider page."),
            guide(ready.copy(prompt = ProviderActionPrompt.Password, busy = true, pinnedExportKey = "row"), ExportRunPhase.Saving))
        val file = ready.copy(pinnedExportKey = "row", manualFileGuidance = "The provider hasn’t delivered file 1.")
        assertEquals(ProviderImportGuide.Instruction("The provider hasn’t delivered file 1.", ProviderGuideAction.BackToExports),
            guide(file, ExportRunPhase.AwaitDownload, issue = "link_timeout"))
    }

    @Test
    fun terminalRangeFailureHasOneReturnActionEvenWithBoundPartial() {
        val failure = "The provider couldn’t supply the requested parts of this archive"
        val context = ready.copy(pinnedExportKey = "row", manualFileGuidance = "The provider hasn’t delivered file 1.")
        assertEquals(ProviderImportGuide.Instruction(failure, ProviderGuideAction.BackToExports),
            providerImportGuide(context, ExportRunPhase.ImportReady, failure, "Sign in on the provider page.",
                issue = "ranges", exportListObserved = true))
    }

    @Test
    fun instagramHtmlFailureOffersOnlyBackToExports() {
        val issue = "instagram_archive_html"
        val context = ready.copy(pinnedExportKey = "row", manualFileGuidance = "Download file 1")
        assertEquals(
            ProviderImportGuide.Instruction(
                "Instagram returned a webpage instead of the archive",
                ProviderGuideAction.BackToExports,
            ),
            providerImportGuide(context, ExportRunPhase.ImportReady, providerImportProblem(issue),
                "Sign in on the provider page.", issue = issue, exportListObserved = true, mayRecheckFile = true),
        )
    }

    @Test
    fun backToExportsWaitsForASettledFailure() {
        val unknown = ready.copy(listingState = ProviderExportState.Unknown)
        val firstScan = ProviderListingObservation(1, "session", ProviderExportState.Unknown)
        val settledScan = firstScan.observe(1, "session", ProviderExportState.Unknown)
        fun guide(settled: Boolean) = providerImportGuide(
            unknown, ExportRunPhase.ImportReady, "Checking", "Sign in", exportListObserved = true,
            listingSettled = settled,
        )
        assertEquals(ProviderImportGuide.Instruction("Checking existing exports…"), guide(firstScan.settled))
        assertEquals(
            ProviderImportGuide.Instruction("The export list couldn’t be verified.", ProviderGuideAction.BackToExports),
            guide(settledScan.settled),
        )
        assertEquals(guide(false), guide(settledScan.observe(2, "session", ProviderExportState.Unknown).settled))
        assertEquals(guide(false), guide(settledScan.observe(1, "other", ProviderExportState.Unknown).settled))
        assertEquals(guide(false), guide(settledScan.observe(1, "session", ProviderExportState.Ambiguous).settled))

        val issue = "instagram_archive_html"
        val failure = providerImportProblem(issue)
        assertEquals(ProviderImportGuide.Instruction("Opening Instagram…"), providerImportGuide(
            ready, ExportRunPhase.ImportReady, failure, "Sign in", pageMessage = "Opening Instagram…", issue = issue,
        ))
        assertEquals(ProviderImportGuide.Instruction("Checking existing exports…"), providerImportGuide(
            ready, ExportRunPhase.ImportReady, failure, "Sign in", issue = issue, currentPageObserved = false,
        ))
        val password = ready.copy(prompt = ProviderActionPrompt.Password)
        assertEquals(ProviderImportGuide.Instruction("Enter your password on the provider page."), providerImportGuide(
            password, ExportRunPhase.ImportReady, failure, "Sign in", pageMessage = "Couldn’t load", pageFailed = true,
            issue = issue,
        ))
        val verifying = "Verifying the provider account and ready archive…"
        assertEquals(ProviderImportGuide.Instruction(verifying), providerImportGuide(
            ready, ExportRunPhase.ImportReady, failure, "Sign in", issue = issue, activeProgress = verifying,
        ))
    }

    @Test
    fun completedDialogAndHistoryAreSeparateFromVerifiedList() {
        fun guide(context: ProviderActionContext) = providerImportGuide(
            context, ExportRunPhase.Waiting, "Imported", "Sign in", exportListObserved = true)

        assertEquals(ProviderImportGuide.Instruction("Imported. Close Download your files on the provider page."),
            guide(ready.copy(completedFilesDialogOpen = true)))
        assertEquals(ProviderImportGuide.Instruction("Import history couldn’t be checked.", ProviderGuideAction.RetryHistory),
            guide(ready.copy(localHistoryIssue = "failed")))
        assertEquals(ProviderImportGuide.Exports, guide(ready))
    }

    @Test
    fun emptyOrExpiredListOffersOnlyCreateExportAndNeverAVerificationFailure() {
        fun guide(state: ProviderExportState, settled: Boolean = true, requestAllowed: Boolean = true) = providerImportGuide(
            ready.copy(listingState = state), ExportRunPhase.Review, "Review", "Sign in", exportListObserved = true,
            listingSettled = settled, provider = "Instagram", requestAllowed = requestAllowed)

        for (state in listOf(ProviderExportState.NoExports, ProviderExportState.Unavailable)) {
            assertEquals(ProviderImportGuide.Instruction("No export ready.", ProviderGuideAction.CreateExport), guide(state))
            assertEquals(ProviderImportGuide.Instruction("Checking existing exports…"), guide(state, settled = false))
            assertEquals(ProviderImportGuide.Exports, guide(state, requestAllowed = false))
        }
        assertEquals(ProviderImportGuide.Instruction("Instagram is preparing your export. Mux will check back."),
            guide(ProviderExportState.Processing))
        assertEquals(ProviderImportGuide.Exports, guide(ProviderExportState.Ready))
        val linkedIn = { state: ProviderExportState -> providerImportGuide(
            ready.copy(listingState = state), ExportRunPhase.Review, "Review", "Sign in", exportListObserved = true,
            listingSettled = true, provider = "LinkedIn", requestAllowed = true, requestAction = ProviderGuideAction.RequestExport) }
        assertEquals(ProviderImportGuide.Instruction("No export ready.", ProviderGuideAction.RequestExport), linkedIn(ProviderExportState.NoExports))
        assertEquals(ProviderImportGuide.Instruction("No export ready.", ProviderGuideAction.RequestExport), linkedIn(ProviderExportState.Unavailable))
        assertEquals(ProviderImportGuide.Instruction("LinkedIn is preparing your export. Mux will check back."),
            linkedIn(ProviderExportState.Processing))
        // A request already running owns the guide.
        assertEquals(ProviderImportGuide.Instruction("Opening", ProviderGuideAction.StopRequest), providerImportGuide(
            ready.copy(listingState = ProviderExportState.NoExports), ExportRunPhase.Running, "Opening", "Sign in",
            exportListObserved = true, listingSettled = true, provider = "Instagram", requestAllowed = true))
    }

    @Test
    fun unclassifiedListWithARequestControlOffersTheRequestNotOnlyBack() {
        fun guide(state: ProviderExportState, requestAllowed: Boolean, settled: Boolean = true, action: ProviderGuideAction = ProviderGuideAction.CreateExport) =
            providerImportGuide(ready.copy(listingState = state), ExportRunPhase.Review, "Review", "Sign in",
                exportListObserved = true, listingSettled = settled, provider = "Instagram",
                requestAllowed = requestAllowed, requestAction = action)
        for (state in listOf(ProviderExportState.Unknown, ProviderExportState.Ambiguous)) {
            assertEquals(ProviderImportGuide.Instruction("No export ready.", ProviderGuideAction.CreateExport), guide(state, true))
            assertEquals(ProviderImportGuide.Instruction("No export ready.", ProviderGuideAction.RequestExport),
                guide(state, true, action = ProviderGuideAction.RequestExport))
            assertEquals(ProviderImportGuide.Instruction("Checking existing exports…"), guide(state, true, settled = false))
            assertEquals(ProviderImportGuide.Instruction("The export list couldn’t be verified.", ProviderGuideAction.BackToExports),
                guide(state, false))
        }
    }

    @Test
    fun transientImportFailuresOfferRetryAndPermanentOnesReturnToExports() {
        fun guide(issue: String, busy: Boolean = false) = providerImportGuide(ready.copy(busy = busy), ExportRunPhase.ImportReady,
            providerImportProblem(issue), "Sign in on the provider page.", issue = issue, exportListObserved = true)
        for (issue in listOf("stalled", "download", "save", "unexpected", "archive_not_zip")) {
            assertEquals(issue, ProviderGuideAction.RetryImport, (guide(issue) as ProviderImportGuide.Instruction).action)
            assertEquals(issue, null, (guide(issue, busy = true) as ProviderImportGuide.Instruction).action)
        }
        for (issue in listOf("archive_html", "archive_no_data", "archive_format", "account", "ranges")) {
            assertEquals(issue, ProviderGuideAction.BackToExports, (guide(issue) as ProviderImportGuide.Instruction).action)
        }
    }

    @Test
    fun everyImportFailureHasASpecificExplanation() {
        for (issue in listOf("archive_html", "archive_no_data", "archive_not_zip", "archive_format", "archive_too_large",
            "stalled", "save", "unexpected")) {
            assertEquals(issue, false, providerImportProblem(issue) == providerImportProblem("not-a-known-issue"))
        }
        assertEquals("download", unexpectedImportIssue(java.io.IOException()))
        assertEquals("save", unexpectedImportIssue(io.most.shared.CoreError("fixture")))
        assertEquals("unexpected", unexpectedImportIssue(IllegalStateException()))
    }

    @Test
    fun exportDiagnosticsSplitIntoFixedEventsAndFields() {
        assertEquals("browser_destination_rejected" to mapOf("scope" to "Root", "class" to "HttpsOrigin",
            "gesture" to "true", "redirect" to "false", "origin" to "MetaFbsbx"),
            exportDiagnosticEvent(providerRejectedNavigationDiagnostic(ProviderNavigationDiagnosticScope.Root,
                ProviderDestinationLabel(ProviderDestinationDiagnostic.HttpsOrigin, ProviderOriginFamily.MetaFbsbx), true, false)))
        assertEquals("ready_import_stopped" to mapOf("result" to "stalled", "stage" to "import", "error" to "IOException"),
            exportDiagnosticEvent("ready import stopped stalled stage=import error=IOException"))
        assertEquals("file_selection" to mapOf("result" to "denied"), exportDiagnosticEvent("file selection denied"))
        assertEquals(null, exportDiagnosticEvent("browser opened"))
    }
}
