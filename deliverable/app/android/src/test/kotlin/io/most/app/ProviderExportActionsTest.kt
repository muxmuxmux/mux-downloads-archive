package io.most.app

import org.junit.Assert.*
import org.junit.Test

class ProviderExportActionsTest {
    private val verified = ProviderActionContext(account = ProviderActionAccount.Verified, listingState = ProviderExportState.Ready)
    private fun row(
        state: ProviderExportState = ProviderExportState.Ready,
        receipt: ProviderActionReceipt? = null,
        context: ProviderActionContext = verified,
        canResume: Boolean = false,
        hasControl: Boolean = true,
    ) = providerExportRowPresentation("export-a", state, receipt, canResume = canResume,
        hasImportControl = hasControl, context = context)

    @Test fun availabilityAndLocalImportAreIndependentAndReadyRowsKeepActions() {
        val fresh = row()
        assertEquals("Ready", fresh.availability)
        assertEquals("Not yet imported", fresh.localLabel)
        assertEquals("Import", fresh.action!!.label)
        assertTrue(fresh.action.enabled)
        val imported = row(receipt = ProviderActionReceipt(imported = true))
        assertEquals("Ready", imported.availability)
        assertEquals("Imported", imported.localLabel)
        assertEquals("Re-import", imported.action!!.label)
        assertTrue(imported.action.enabled)
    }

    @Test fun partialUsesContinueOnlyForTheExactResumablePickupAndKeepsProgressHonest() {
        val receipt = ProviderActionReceipt(partial = true, completedFiles = 2, totalFiles = 7)
        val detached = row(receipt = receipt)
        assertEquals(ProviderLocalImport.Partial, detached.localState)
        assertEquals("2 of 7 files verified", detached.progressLabel)
        assertEquals("Import", detached.action!!.label)
        val bound = row(receipt = receipt, canResume = true, hasControl = false)
        assertEquals("Continue", bound.action!!.label)
        assertTrue(bound.action.enabled)
        val zero = row(receipt = receipt.copy(completedFiles = 0))
        assertEquals("Not yet imported", zero.localLabel)
        assertEquals("0 of 7 files verified", zero.progressLabel)
        assertEquals("Import", zero.action!!.label)
        assertEquals("Import", row(canResume = true).action!!.label)
    }

    @Test fun incompleteBoundReimportCanContinueWithoutErasingTheOriginalImportedReceipt() {
        val presentation = providerExportRowPresentation("export-a", ProviderExportState.Ready,
            receipt = ProviderActionReceipt(imported = true, completedFiles = 7, totalFiles = 7),
            activeReimportCanContinue = true, activeProgress = ProviderActionProgress(2, 7),
            hasImportControl = false, context = verified.copy(pinnedExportKey = "export-a"))
        assertEquals("Imported", presentation.localLabel)
        assertEquals("Current attempt · 2 of 7 files verified", presentation.progressLabel)
        assertEquals("Continue", presentation.action!!.label)
        assertTrue(presentation.action.enabled)
        assertEquals("Re-import", row(receipt = ProviderActionReceipt(imported = true), canResume = true).action!!.label)
    }

    @Test fun processingAndUnavailableNeverGainImportActionsFromAnyReceipt() {
        for (state in listOf(ProviderExportState.Processing, ProviderExportState.Unavailable,
            ProviderExportState.Unknown, ProviderExportState.Ambiguous)) {
            val presentation = row(state, ProviderActionReceipt(imported = true))
            assertEquals("Imported", presentation.localLabel)
            assertNull(presentation.action)
            assertNotNull(presentation.blocker)
            assertTrue(presentation.blocker!!.reason.isNotBlank())
            assertTrue(presentation.blocker.nextActionLabel.isNotBlank())
        }
        assertEquals(ProviderActionBlockerCode.Unavailable, row(ProviderExportState.Unavailable).blocker!!.code)
    }

    @Test fun authenticationAndProviderPromptsExplainTheConcreteNextAction() {
        val cases = listOf(
            verified.copy(account = ProviderActionAccount.SignedOut) to ProviderActionBlockerCode.SignedOut,
            verified.copy(account = ProviderActionAccount.WrongAccount) to ProviderActionBlockerCode.WrongAccount,
            verified.copy(account = ProviderActionAccount.Verifying) to ProviderActionBlockerCode.VerifyingAccount,
            verified.copy(prompt = ProviderActionPrompt.Password, busy = true) to ProviderActionBlockerCode.Password,
            verified.copy(prompt = ProviderActionPrompt.Security, busy = true) to ProviderActionBlockerCode.Security,
        )
        for ((context, code) in cases) {
            val presentation = row(context = context)
            assertFalse(presentation.action!!.enabled)
            assertEquals(code, presentation.action.blocker!!.code)
            assertTrue(presentation.blocker!!.reason.isNotBlank())
            assertTrue(presentation.blocker.nextActionLabel.isNotBlank())
            assertEquals(code, providerRequestPresentation(context, true).blocker!!.code)
        }
        val waitingForPassword = row(context = verified.copy(account = ProviderActionAccount.Verifying,
            prompt = ProviderActionPrompt.Password, busy = true))
        assertEquals(ProviderActionBlockerCode.Password, waitingForPassword.blocker!!.code)
    }

    @Test fun activeAndPinnedOperationsStaySeparateFromParserAndControlFailures() {
        assertEquals(ProviderActionBlockerCode.Busy, row(context = verified.copy(busy = true)).blocker!!.code)
        assertEquals(ProviderActionBlockerCode.PinnedExport,
            row(context = verified.copy(pinnedExportKey = "export-b")).blocker!!.code)
        assertTrue(row(context = verified.copy(pinnedExportKey = "export-a")).action!!.enabled)
        assertEquals(ProviderActionBlockerCode.UnknownExportList,
            row(context = verified.copy(listingState = ProviderExportState.Ambiguous)).blocker!!.code)
        assertEquals(ProviderActionBlockerCode.MissingImportControl, row(hasControl = false).blocker!!.code)
    }

    @Test fun requestIsAlwaysPresentedButOnlyVerifiedKnownNavigationCanEnableIt() {
        val enabled = providerRequestPresentation(verified, true)
        assertEquals("Request new export", enabled.label)
        assertTrue(enabled.enabled)
        val missing = providerRequestPresentation(verified, false)
        assertEquals("Request new export", missing.label)
        assertFalse(missing.enabled)
        assertEquals(ProviderActionBlockerCode.MissingRequestControl, missing.blocker!!.code)
        assertEquals(ProviderActionRecovery.ScanOfficialExportPage, missing.blocker.recovery)
        assertFalse(providerRequestPresentation(verified.copy(pinnedExportKey = "export-a"), true).enabled)
        assertEquals(ProviderActionBlockerCode.UnknownExportList,
            providerRequestPresentation(verified.copy(listingState = ProviderExportState.Unknown), true).blocker!!.code)
        assertTrue(providerRequestPresentation(verified.copy(listingState = ProviderExportState.NoExports), true).enabled)
    }

    @Test fun activeReadWaitOutranksPinnedContinueButNotProviderPassword() {
        val active = verified.copy(busy = true, pinnedExportKey = "export-b")
        assertEquals(ProviderActionBlockerCode.Busy, row(context = active).blocker!!.code)
        val request = providerRequestPresentation(active, true)
        assertEquals(ProviderActionBlockerCode.Busy, request.blocker!!.code)
        assertEquals(ProviderActionRecovery.Wait, request.blocker.recovery)
        assertEquals(ProviderActionBlockerCode.Password,
            row(context = active.copy(prompt = ProviderActionPrompt.Password)).blocker!!.code)
    }

    @Test fun failedAccountMatchDoesNotAssertThatAnotherAccountWasProven() {
        val blocker = row(context = verified.copy(account = ProviderActionAccount.WrongAccount)).blocker!!
        assertTrue(blocker.reason.contains("couldn’t be matched to the linked account"))
        assertFalse(blocker.reason.contains("different account"))
        assertEquals(ProviderActionRecovery.UseLinkedAccount, blocker.recovery)
    }

    @Test fun unknownHistoryDoesNotClaimNeverImportedOrPretendAnActiveOperationIsTheBlocker() {
        val failed = verified.copy(localHistoryIssue = "Core read failed", busy = true, pinnedExportKey = "export-b")
        val unknown = row(context = failed)
        assertEquals(ProviderLocalImport.Unknown, unknown.localState)
        assertEquals("Import history unavailable", unknown.localLabel)
        assertFalse(unknown.action!!.enabled)
        assertEquals(ProviderActionBlockerCode.ImportHistory, unknown.blocker!!.code)
        assertEquals(ProviderActionRecovery.ScanOfficialExportPage, unknown.blocker.recovery)
        assertFalse(unknown.blocker.reason.contains("Core read failed"))
        assertEquals(ProviderActionBlockerCode.ImportHistory, providerRequestPresentation(failed, true).blocker!!.code)
        val cached = row(receipt = ProviderActionReceipt(imported = true), context = failed)
        assertEquals("Imported", cached.localLabel)
        assertEquals("Re-import", cached.action!!.label)
        assertFalse(cached.action.enabled)
        assertEquals(ProviderActionBlockerCode.ImportHistory, cached.blocker!!.code)
        assertEquals(ProviderActionBlockerCode.Password,
            row(context = failed.copy(prompt = ProviderActionPrompt.Password)).blocker!!.code)
        assertEquals(ProviderActionBlockerCode.SignedOut,
            row(context = failed.copy(account = ProviderActionAccount.SignedOut)).blocker!!.code)
    }


    @Test fun exactFileGestureGuidanceOutranksBusyButNotHistoryOrPassword() {
        val guidance = "File 2 of 7 needs your tap. Choose Download for file 2 on the provider page."
        val context = verified.copy(busy = true, pinnedExportKey = "export-a", manualFileGuidance = guidance)
        val partial = row(receipt = ProviderActionReceipt(partial = true, completedFiles = 1, totalFiles = 7),
            canResume = true, context = context)
        assertEquals("Continue", partial.action!!.label)
        assertFalse(partial.action.enabled)
        assertEquals(ProviderActionBlockerCode.DownloadGesture, partial.blocker!!.code)
        assertEquals(guidance, partial.blocker.reason)
        assertEquals(ProviderActionRecovery.CompleteProviderPrompt, partial.blocker.recovery)
        assertEquals("Download on provider page", partial.blocker.nextActionLabel)
        assertEquals(ProviderActionBlockerCode.DownloadGesture, providerRequestPresentation(context, true).blocker!!.code)
        assertEquals(ProviderActionBlockerCode.ImportHistory,
            row(context = context.copy(localHistoryIssue = "Unavailable")).blocker!!.code)
        assertEquals(ProviderActionBlockerCode.Password,
            row(context = context.copy(prompt = ProviderActionPrompt.Password)).blocker!!.code)
        assertEquals(ProviderActionBlockerCode.Busy,
            row(context = context.copy(manualFileGuidance = " ")).blocker!!.code)
    }


    @Test fun changedArchiveRequiresFreshBrowserWithoutErasingTheImportedReceipt() {
        val context = verified.copy(requiresFreshBrowser = true, busy = true, pinnedExportKey = "export-b", manualFileGuidance = "Tap file 2.")
        val imported = row(receipt = ProviderActionReceipt(imported = true), context = context)
        assertEquals("Imported", imported.localLabel)
        assertEquals("Re-import", imported.action!!.label)
        assertFalse(imported.action.enabled)
        assertEquals(ProviderActionBlockerCode.ArchiveContextChanged, imported.blocker!!.code)
        assertEquals(ProviderActionRecovery.ReopenExportPage, imported.blocker.recovery)
        assertEquals("Reopen export list", imported.blocker.nextActionLabel)
        assertEquals("This export changed while it was open. Reopen the export list in Mux before choosing an action. Earlier imports are kept.", imported.blocker.reason)
        val request = providerRequestPresentation(context, true)
        assertFalse(request.enabled)
        assertEquals(ProviderActionBlockerCode.ArchiveContextChanged, request.blocker!!.code)
        assertEquals(ProviderActionBlockerCode.ImportHistory,
            row(context = context.copy(localHistoryIssue = "Unavailable")).blocker!!.code)
        assertEquals(ProviderActionBlockerCode.Password,
            row(context = context.copy(prompt = ProviderActionPrompt.Password)).blocker!!.code)
    }


    @Test fun typedOperationFailureOutranksGestureGuidanceAndPreservesLocalStatus() {
        val ranges = ProviderActionBlocker(ProviderActionBlockerCode.OperationFailure,
            "The provider couldn’t supply the requested parts of this archive",
            ProviderActionRecovery.ScanOfficialExportPage, "Open export page and scan")
        val context = verified.copy(operationBlocker = ranges, manualFileGuidance = "Tap Download for file 2.",
            busy = true, pinnedExportKey = "export-a")
        val partial = row(receipt = ProviderActionReceipt(partial = true, completedFiles = 1, totalFiles = 7),
            context = context, canResume = true)
        assertEquals("Partial", partial.localLabel)
        assertEquals("Continue", partial.action!!.label)
        assertFalse(partial.action.enabled)
        assertEquals(ranges, partial.blocker)
        val imported = row(receipt = ProviderActionReceipt(imported = true), context = context)
        assertEquals("Imported", imported.localLabel)
        assertEquals("Re-import", imported.action!!.label)
        assertFalse(imported.action.enabled)
        assertEquals(ranges, imported.blocker)
        assertEquals(ranges, providerRequestPresentation(context, true).blocker)
        assertEquals(ProviderActionBlockerCode.ImportHistory,
            row(context = context.copy(localHistoryIssue = "Unavailable")).blocker!!.code)
        assertEquals(ProviderActionBlockerCode.ArchiveContextChanged,
            row(context = context.copy(requiresFreshBrowser = true)).blocker!!.code)
        assertEquals(ProviderActionBlockerCode.Password,
            row(context = context.copy(prompt = ProviderActionPrompt.Password)).blocker!!.code)
    }


    @Test fun unpinnedDownloadFailureDoesNotHideVerifiedRequestNavigation() {
        val failedDownload = ProviderActionBlocker(ProviderActionBlockerCode.OperationFailure,
            "The provider couldn’t prepare the download. Try the same archive again later.",
            ProviderActionRecovery.ScanOfficialExportPage, "Open export page and scan")
        val context = verified.copy(operationBlocker = failedDownload)
        assertFalse(row(context = context).action!!.enabled)
        assertTrue(providerRequestPresentation(context, true).enabled)
        assertEquals(ProviderActionBlockerCode.MissingRequestControl,
            providerRequestPresentation(context, false).blocker!!.code)
        assertEquals(failedDownload,
            providerRequestPresentation(context.copy(pinnedExportKey = "export-a"), true).blocker)
        assertEquals(ProviderActionBlockerCode.ImportHistory,
            providerRequestPresentation(context.copy(localHistoryIssue = "Unavailable"), true).blocker!!.code)
        assertEquals(ProviderActionBlockerCode.ArchiveContextChanged,
            providerRequestPresentation(context.copy(requiresFreshBrowser = true), true).blocker!!.code)
        assertEquals(ProviderActionBlockerCode.SignedOut,
            providerRequestPresentation(context.copy(account = ProviderActionAccount.SignedOut), true).blocker!!.code)
        assertEquals("Mux is finishing the current operation. Wait, then try again.",
            providerRequestPresentation(context.copy(busy = true), true).blocker!!.reason)
    }


    @Test fun completedFilesDialogRequiresProviderCloseAndScanBeforeAnotherAction() {
        val context = verified.copy(completedFilesDialogOpen = true)
        val imported = row(receipt = ProviderActionReceipt(imported = true), context = context)
        assertEquals("Imported", imported.localLabel)
        assertEquals("Re-import", imported.action!!.label)
        assertFalse(imported.action.enabled)
        assertEquals(ProviderActionBlockerCode.CompletedFilesDialog, imported.blocker!!.code)
        assertEquals(ProviderActionRecovery.CompleteProviderPrompt, imported.blocker.recovery)
        assertTrue(imported.blocker.reason.contains("Close Download your files on the provider page"))
        assertTrue(imported.blocker.reason.contains("Scan again in Mux"))
        val oldFailure = ProviderActionBlocker(ProviderActionBlockerCode.OperationFailure, "Earlier download failed.",
            ProviderActionRecovery.ScanOfficialExportPage, "Scan again")
        assertEquals(ProviderActionBlockerCode.CompletedFilesDialog,
            row(context = context.copy(operationBlocker = oldFailure)).blocker!!.code)
        val request = providerRequestPresentation(context, true)
        assertFalse(request.enabled)
        assertEquals(ProviderActionBlockerCode.CompletedFilesDialog, request.blocker!!.code)
        assertEquals(ProviderActionBlockerCode.Busy,
            providerRequestPresentation(context.copy(busy = true), true).blocker!!.code)
        assertEquals(ProviderActionBlockerCode.Password,
            row(context = context.copy(prompt = ProviderActionPrompt.Password, busy = true)).blocker!!.code)
        assertTrue(row(receipt = ProviderActionReceipt(imported = true),
            context = context.copy(completedFilesDialogOpen = false)).action!!.enabled)
    }


    @Test fun completedDialogHoldsUntilAbsenceAndFreshRootArePositivelyVerified() {
        for (visibility in listOf(ProviderDialogVisibility.Visible, ProviderDialogVisibility.Unavailable)) {
            for (signature in listOf("original", "different", null)) {
                assertEquals(ProviderCompletedDialogDecision.Hold, completedProviderDialogDecision(
                    visibility, ProviderExportState.Ready, "original", signature))
            }
        }
        for (state in listOf(ProviderExportState.Unknown, ProviderExportState.Ambiguous, null)) {
            assertEquals(ProviderCompletedDialogDecision.Hold, completedProviderDialogDecision(
                ProviderDialogVisibility.Absent, state, "original", "original"))
        }
        assertEquals(ProviderCompletedDialogDecision.Hold, completedProviderDialogDecision(
            ProviderDialogVisibility.Absent, ProviderExportState.Ready, null, "original"))
        assertEquals(ProviderCompletedDialogDecision.Hold, completedProviderDialogDecision(
            ProviderDialogVisibility.Absent, ProviderExportState.Ready, " ", "original"))
    }

    @Test fun absentCompletedDialogClosesOnlyForTheExactOriginalRootSignature() {
        assertEquals(ProviderCompletedDialogDecision.Closed, completedProviderDialogDecision(
            ProviderDialogVisibility.Absent, ProviderExportState.Ready, "original", "original"))
        assertEquals(ProviderCompletedDialogDecision.Changed, completedProviderDialogDecision(
            ProviderDialogVisibility.Absent, ProviderExportState.Ready, "original", "different"))
        assertEquals(ProviderCompletedDialogDecision.Changed, completedProviderDialogDecision(
            ProviderDialogVisibility.Absent, ProviderExportState.NoExports, "original", null))
        assertEquals(ProviderCompletedDialogDecision.Changed, completedProviderDialogDecision(
            ProviderDialogVisibility.Absent, ProviderExportState.Unavailable, "original", "different"))
    }

}
