package io.most.app

import android.os.Handler
import android.os.Looper
import android.webkit.WebView
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import io.most.shared.AccountExportGuide
import io.most.shared.AccountExportMode
import io.most.shared.CoreError
import io.most.shared.MostJson
import io.most.shared.PageSnapshot
import io.most.shared.providerImportProblem
import java.time.Instant
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.async
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonPrimitive

internal enum class ImportOutcome { Imported, Failed, Stopped }

internal enum class ExportRunPhase { SignIn, Ready, Running, Review, ImportReady, AwaitDownload, Waiting, AcceptRequest, Reconnect, Saving }

internal class AccountExportRun(
    private val guide: AccountExportGuide,
    private val accountName: String,
    private val mode: AccountExportMode,
    private val policy: ExportBrowserPolicy,
    private val web: WebView,
    private val canReadPage: () -> Boolean,
    private val pageNavigation: () -> Int,
    private val scope: CoroutineScope,
    private val claimRequest: suspend (String) -> Boolean,
    private val saveAcceptance: suspend (PageSnapshot, Boolean?) -> Unit,
    private val saveReady: suspend (PageSnapshot, Boolean) -> Unit,
    private val authorizeDownload: () -> Unit,
    private val saveConnection: suspend (PageSnapshot) -> Unit,
    private val canReconnect: () -> Boolean,
    private val saveReconnect: suspend () -> Unit,
    private val onAccepted: () -> Unit,
    private val onImported: () -> Unit,
    private val canResumeImport: () -> Boolean = { false },
    private val boundReadyPage: () -> PageSnapshot? = { null },
    private val accountVerified: () -> Boolean = { false },
    private val verifyRequestAccount: suspend () -> Boolean = { false },
    private val beforeImport: suspend () -> Unit = {},
    private val onImportFinished: () -> Unit = {},
) {
    private val main = Handler(Looper.getMainLooper())
    private val poll = Runnable { read() }
    private val chosen = mutableSetOf<String>()
    private val submitted = mutableSetOf<String>()
    private var run = 0
    private var replacementRequest: String? = null
    private var allowAllInformation = false
    /** Set only by Create export in the verified No export ready state, for this one request. */
    private var acceptWhenConfirmed = false
    private var submittedMetaScope: Boolean? = null
    private var unchanged = 0
    private var awaitingReadySnapshot = false
    private val downloadNeeded = "${guide.provider} didn’t deliver the selected archive file."
    private var requestAuthorized by mutableStateOf(false)
    val requestInProgress: Boolean get() = requestAuthorized
    private var requestReceiptConfirmed = false
    private var requestStartArchiveKey: String? = null
    private var recoveryMessage: String? = null
    var lastImportIssue by mutableStateOf<String?>(null)
        private set
    /** How the latest import or automation ended; null while one runs or before any finished. */
    var outcome by mutableStateOf<ImportOutcome?>(null)
        private set
    var uncertainHandoff by mutableStateOf(false)
        private set
    private var closed = false
    private val phaseState = mutableStateOf(ExportRunPhase.SignIn)
    /** Held while an export is saved or read, so an automatic app update waits (apps.md). */
    private var busy: io.most.shared.AppBusy.Hold? = null
    var phase: ExportRunPhase
        get() = phaseState.value
        private set(value) {
            phaseState.value = value
            val working = !closed && value in setOf(ExportRunPhase.Saving, ExportRunPhase.Running)
            if (working && busy == null) busy = io.most.shared.AppBusy.hold("account export")
            if (!working) { busy?.release(); busy = null }
        }
    var status by mutableStateOf("Waiting for sign-in")
        private set

    fun observe() = schedule(0)

    fun start(includeAllInformation: Boolean = false) = requestNewExport(includeAllInformation)

    /**
     * This is called only by the deliberately confirmed Request new export list item, or by Create
     * export when no export is ready. [createExport] saves the provider's verified receipt without
     * a second tap, with the same acceptance and follow-up schedule as Save confirmed request.
     */
    fun requestNewExport(includeAllInformation: Boolean = false, createExport: Boolean = false) {
        outcome = null
        if (!canReadPage() || !accountVerified() || phase in setOf(ExportRunPhase.Saving, ExportRunPhase.Running)) return
        run++
        acceptWhenConfirmed = createExport
        val expectedRun = run
        recoveryMessage = null
        phase = ExportRunPhase.Saving
        status = "Verifying the account before requesting an export…"
        scope.launch {
            val verified = try { verifyRequestAccount() }
            catch (error: CancellationException) { throw error }
            catch (_: Exception) { false }
            if (closed || expectedRun != run) return@launch
            android.util.Log.i("MuxProviderExport", "${guide.network} request account " + if (verified && accountVerified()) "verified" else "rejected")
            if (!verified || !accountVerified()) {
                requestAuthorized = false
                review("Log in with the exact linked provider account before requesting an export.")
                return@launch
            }
            if (requestReceiptConfirmed) {
                submitted.clear()
                replacementRequest = null
                submittedMetaScope = null
                requestReceiptConfirmed = false
            }
            val source = decodeAccountExportPage(web.evaluateProviderPage(ExportBrowser.snapshotScript(policy)))
            requestStartArchiveKey = source?.let { scanProviderExports(guide, accountName, it).requestKey }
            requestAuthorized = true
            android.util.Log.i("MuxProviderExport", "${guide.network} explicit request authorized")
            chosen.clear()
            allowAllInformation = includeAllInformation
            unchanged = 0
            phase = ExportRunPhase.Running
            status = "Opening the provider’s new export request…"
            observe()
        }
    }

    fun ingestSelection(page: PageSnapshot, selectionScript: String? = null, manual: Boolean = false) {
        if (closed || !canReadPage() || !accountVerified() || phase in setOf(ExportRunPhase.Saving, ExportRunPhase.Running)) return
        run++
        requestAuthorized = false
        recoveryMessage = null
        phase = ExportRunPhase.Saving
        status = "Verifying the selected export…"
        saveVerified(page, manual, selectionScript)
    }

    fun stop() {
        if (phase != ExportRunPhase.Running) return
        requestAuthorized = false
        acceptWhenConfirmed = false
        run++
        outcome = ImportOutcome.Stopped
        review("Automation stopped. Continue on the provider page.")
        observe()
    }

    fun continueImport() = importReady()

    fun manualDownload(page: PageSnapshot) {
        if (!accountVerified()) return
        if (guide == AccountExportGuide.LinkedIn && page.dialogOpen) return
        if ((providerStep(page) as? GuidedExportStep.AwaitArchive)?.ready == true) {
            android.util.Log.i("MuxProviderExport", "${guide.network} manual archive control verified")
            importReady(page)
        }
    }

    private fun importReady(manualPage: PageSnapshot? = null) {
        if (closed || (phase == ExportRunPhase.Saving && !(awaitingReadySnapshot && manualPage != null)) ||
            (manualPage == null && ((phase != ExportRunPhase.ImportReady && !canResumeImport()) || !canReadPage()))) return
        awaitingReadySnapshot = manualPage == null
        run++
        phase = ExportRunPhase.Saving
        status = "Verifying the ready archive…"
        fun verified(page: PageSnapshot?) {
            awaitingReadySnapshot = false
            if (page == null || ((providerStep(page) as? GuidedExportStep.AwaitArchive)?.ready != true && !canResumeImport())) {
                review("The previously ready archive is no longer verified. Check the export activity again.")
                observe()
                return
            }
            saveVerified(page, manualPage != null)

        }
        val boundPage = if (manualPage == null && canResumeImport()) boundReadyPage() else null
        if (boundPage != null) {
            awaitingReadySnapshot = false
            saveVerified(boundPage, manual = false)
        } else if (manualPage != null) verified(manualPage) else snapshot(::verified)
    }

    /** The coarse step a ready import reached, for diagnostics: account, then import. */
    private var importStage = "account"

    private fun saveVerified(page: PageSnapshot, manual: Boolean, selectionScript: String? = null) {
        lastImportIssue = null
        outcome = null
        authorizeDownload()
        scope.launch {
            try {
                importStage = "account"
                if (!accountVerified()) throw ReadyArchiveFailure("account")
                beforeImport()
                if (!accountVerified()) throw ReadyArchiveFailure("account")
                importStage = "import"
                if (selectionScript == null) saveReady(page, manual)
                else coroutineScope {
                    val importing = async(start = CoroutineStart.UNDISPATCHED) { saveReady(page, true) }
                    val selection = web.evaluateProviderPage(selectionScript)
                    if (selection != "true" && selection != "null") {
                        importing.cancelAndJoin()
                        throw ReadyArchiveFailure("page")
                    }
                    importing.await()
                }
                phase = ExportRunPhase.Waiting
                uncertainHandoff = false
                recoveryMessage = null
                status = "The selected export was imported."
                outcome = ImportOutcome.Imported
                onImported()
                observe()
            } catch (error: CancellationException) { throw error }
            catch (failure: ReadyArchiveFailure) {
                lastImportIssue = failure.issue
                // A missing file handoff waits for the user's next file tap; it is not an outcome.
                outcome = ImportOutcome.Failed.takeIf { failure.issue != "link_timeout" }
                uncertainHandoff = failure.issue == "link_timeout"
                phase = if (failure.issue == "link_timeout") ExportRunPhase.AwaitDownload else ExportRunPhase.ImportReady
                status = failure.guidance ?: if (failure.issue == "link_timeout") downloadNeeded else providerImportProblem(failure.issue)
                recoveryMessage = status
                providerExportLog(guide.network, "ready import stopped ${failure.issue}")
            } catch (error: Exception) {
                // Log only the stage and exception class; messages can contain provider data.
                val issue = unexpectedImportIssue(error)
                providerExportLog(guide.network, "ready import stopped $issue " +
                    "stage=$importStage error=${error.javaClass.simpleName}")
                lastImportIssue = issue
                outcome = ImportOutcome.Failed
                phase = ExportRunPhase.ImportReady
                status = providerImportProblem(issue)
                recoveryMessage = status
            } finally {
                onImportFinished()
            }
        }
    }

    fun acceptRequest() {
        if (!requestAuthorized || submitted.isEmpty() || !canReadPage() || phase != ExportRunPhase.AcceptRequest) return
        run++
        phase = ExportRunPhase.Saving
        status = "Saving export setup…"
        snapshot { page ->
            val step = page?.let(::providerStep) as? GuidedExportStep.AwaitArchive
            val freshReady = if (page != null && guide == AccountExportGuide.LinkedIn)
                (linkedInArchiveAction(page, Instant.now()) as? LinkedInArchiveAction.Ready)?.archiveKey
                    ?.let { it != requestStartArchiveKey } == true else false
            if (page == null || step == null || step.ready && !freshReady) {
                review("Check the export status on the provider page.")
                observe()
                return@snapshot
            }
            scope.launch {
                try {
                    saveAcceptance(page, submittedMetaScope)
                    requestAuthorized = false
                    requestReceiptConfirmed = true
                    android.util.Log.i("MuxProviderExport", "${guide.network} request receipt saved")
                    phase = ExportRunPhase.Waiting
                    status = "${guide.provider} is preparing your export. Mux will check back."
                    onAccepted()
                    observe()
                } catch (error: CancellationException) {
                    throw error
                } catch (_: Exception) {
                    android.util.Log.i("MuxProviderExport", "${guide.network} request receipt save_failed")
                    phase = ExportRunPhase.AcceptRequest
                    status = "Couldn’t save the confirmed request. Try again."
                }
            }
        }
    }

    fun checkConnectedAccount() {
        if (!canReadPage() || phase !in setOf(ExportRunPhase.Ready, ExportRunPhase.Waiting)) return
        run++
        phase = ExportRunPhase.Saving
        status = "Verifying your provider account…"
        snapshot { page ->
            val step = page?.let(::providerStep)
            if (page == null || step !is GuidedExportStep.Click && (step as? GuidedExportStep.AwaitArchive)?.ready != false) {
                review("The provider’s export status changed. Check the page again.")
                observe()
                return@snapshot
            }
            scope.launch {
                try {
                    saveConnection(page)
                    onAccepted()
                } catch (error: CancellationException) {
                    throw error
                } catch (_: Exception) {
                    phase = ExportRunPhase.Ready
                    status = "Mux couldn’t verify the signed-in provider account."
                }
            }
        }
    }

    fun reconnect() {
        if (!canReadPage() || phase != ExportRunPhase.Reconnect || !canReconnect()) return
        run++
        phase = ExportRunPhase.Saving
        status = "Reconnecting monthly exports…"
        scope.launch {
            try {
                saveReconnect()
                onAccepted()
            } catch (error: CancellationException) {
                throw error
            } catch (_: Exception) {
                phase = ExportRunPhase.Reconnect
                status = "Couldn’t reconnect monthly exports. Try again."
            }
        }
    }

    private fun schedule(delay: Long = if (phase == ExportRunPhase.Running) 400 else 1000) {
        main.removeCallbacks(poll)
        if (!closed && phase != ExportRunPhase.Saving) main.postDelayed(poll, delay)
    }

    private fun read() {
        if (closed || phase == ExportRunPhase.Saving || !canReadPage()) return
        if (requestAuthorized && !accountVerified()) {
            requestAuthorized = false
            review("The provider account changed. Log in with the linked account before continuing.")
            schedule()
            return
        }
        if (!policy.acceptsSetup(web.url.orEmpty())) {
            if (phase == ExportRunPhase.Running) waitForChange()
            else {
                phase = ExportRunPhase.SignIn
                status = "Waiting for sign-in"
            }
            schedule()
            return
        }
        snapshot { page ->
            if (page == null) {
                requestAuthorized = false
                if (recoveryMessage != null) status = recoveryMessage!!
                else review("The provider page couldn’t be verified. Check existing exports before continuing.")
                schedule()
                return@snapshot
            }
            val maySelectProfile = if (page.facebookProfileChooser) {
                phase != ExportRunPhase.Running && outcome != ImportOutcome.Stopped
            } else !requestAuthorized
            if (maySelectProfile && guide != AccountExportGuide.LinkedIn && accountVerified()) {
                metaVerifiedProfileSelection(guide, accountName, page)?.let { selectProfile(page, it) }
            }
            if (!requestAuthorized) {
                if (recoveryMessage != null) status = recoveryMessage!!
                else {
                    val step = page?.let(::providerStep)
                    phase = if ((step as? GuidedExportStep.AwaitArchive)?.ready == true) ExportRunPhase.ImportReady else ExportRunPhase.Review
                    status = when {
                        step is GuidedExportStep.AwaitArchive && !step.ready -> "The provider is preparing an export."
                        step is GuidedExportStep.AwaitArchive -> "Choose Ingest for the exact export in the list."
                        page.facebookProfileChooser -> FACEBOOK_PROFILE_SELECTION_GUIDANCE
                        else -> "Review the export list. Only Request new export creates an export."
                    }
                }
                schedule()
                return@snapshot
            }
            val ready = page?.let { metaReadyArchive(guide, accountName, it) } != null
            if (!ready && !page.facebookProfileChooser && phase != ExportRunPhase.Running &&
                submittedMetaScope == null && canReconnect()) {
                phase = ExportRunPhase.Reconnect
                status = "Use this sign-in to reconnect monthly exports."
                schedule()
                return@snapshot
            }
            val step = page?.let(::providerStep) ?: GuidedExportStep.SignIn
            when (step) {
                GuidedExportStep.SignIn -> if (phase == ExportRunPhase.Running) waitForChange() else {
                    phase = ExportRunPhase.SignIn
                    status = "Waiting for sign-in"
                }
                is GuidedExportStep.Review -> {
                    if (requestAuthorized && step.canApproveAllInformation && phase != ExportRunPhase.Running && "meta-submit" !in submitted) {
                        phase = ExportRunPhase.Ready
                        status = step.message
                    } else review(step.message)
                }
                is GuidedExportStep.SetDates -> review("Choose the custom dates on the provider page.")
                is GuidedExportStep.AwaitArchive -> {
                    val freshReady = if (guide == AccountExportGuide.LinkedIn)
                        (page?.let { linkedInArchiveAction(it, Instant.now()) } as? LinkedInArchiveAction.Ready)
                            ?.archiveKey?.let { it != requestStartArchiveKey } == true else false
                    phase = when {
                        requestAuthorized && submitted.isNotEmpty() && (!step.ready || freshReady) -> ExportRunPhase.AcceptRequest
                        requestAuthorized && submitted.isNotEmpty() -> ExportRunPhase.Review
                        step.ready && phase == ExportRunPhase.AwaitDownload -> ExportRunPhase.AwaitDownload
                        step.ready -> ExportRunPhase.ImportReady
                        else -> ExportRunPhase.Waiting
                    }
                    status = when (phase) {
                        ExportRunPhase.AwaitDownload -> downloadNeeded
                        ExportRunPhase.Review -> "The provider hasn’t confirmed the new request. Mux won’t repeat it automatically."
                        else -> step.message
                    }
                    if (phase == ExportRunPhase.AcceptRequest && acceptWhenConfirmed) {
                        // One automatic attempt; a failed save leaves Save confirmed request to the user.
                        acceptWhenConfirmed = false
                        acceptRequest()
                        return@snapshot
                    }
                }
                is GuidedExportStep.Click -> {
                    if (phase == ExportRunPhase.Running) {
                        apply(page ?: return@snapshot, step)
                    } else if (step.key in submitted) {
                        review("Waiting for the provider to confirm the request.")
                    } else {
                        if (phase != ExportRunPhase.Ready) phase = ExportRunPhase.Ready
                        if (!status.startsWith("Automation stopped")) status =
                            if (page.facebookProfileChooser) FACEBOOK_PROFILE_SELECTION_GUIDANCE
                            else if (requestAuthorized) "The provider offers a new export request."
                            else "No ready archive is visible. Check the signed-in provider account."
                    }
                }
            }
            schedule()
        }
    }

    private fun providerStep(page: PageSnapshot): GuidedExportStep {
        if (guide == AccountExportGuide.LinkedIn) return linkedInStep(page)
        if (page.facebookProfileChooser) return metaGuidedExportStep(guide, accountName, page, allowAllInformation)
        if (requestAuthorized && submitted.isEmpty()) (metaNewExportRequest(page) ?: providerFallbackRequest(guide, page))?.let { control ->
            return GuidedExportStep.Click("meta-open-new-request", "Opening the provider’s new export form",
                AccountExportOption(control, setOf("Export your information")))
        }
        return if (metaReadyArchive(guide, accountName, page) != null)
            GuidedExportStep.AwaitArchive("Choose Ingest for this export in the list.", ready = true)
        else if (containsMetaReadyDownloads(page))
            GuidedExportStep.Review("A ready export is shown, but Mux couldn’t verify it for this account.")
        else metaGuidedExportStep(guide, accountName, page, allowAllInformation)
    }

    private fun linkedInStep(page: PageSnapshot): GuidedExportStep {
        if (!hasLinkedInBrowserSession()) return GuidedExportStep.SignIn
        if (requestAuthorized && replacementRequest == null && submitted.none { it.endsWith(":submit") }) linkedInReplacementRequest(page)?.let { control ->
            val listing = scanProviderExports(guide, accountName, page)
            val key = listing.requestKey ?: return GuidedExportStep.Review("The replacement export couldn’t be identified. Check the provider page.")
            return GuidedExportStep.Click("linkedin-replace:$key", "Opening a replacement export request",
                AccountExportOption(control, emptySet()), submit = true)
        }
        when (val action = linkedInArchiveAction(page, Instant.now())) {
            is LinkedInArchiveAction.Ready -> return GuidedExportStep.AwaitArchive(
                if (action.partial) "The first LinkedIn archive is ready."
                else "Ready to import.", ready = true,
            )
            LinkedInArchiveAction.Pending -> return GuidedExportStep.AwaitArchive("LinkedIn is preparing the archive.")
            is LinkedInArchiveAction.RequestNew -> {
                if (accountName.isBlank()) return GuidedExportStep.Review("Confirm the intended account and review the archive on LinkedIn.")
                return GuidedExportStep.Click("linkedin-replace:${action.requestTime}", "Requesting a new archive",
                    AccountExportOption(action.control, emptySet()), submit = true)
            }
            LinkedInArchiveAction.Unverified -> Unit
        }
        linkedInLargerArchiveSelection(page)?.let {
            return GuidedExportStep.Click("linkedin-larger", "Selecting the larger archive", it)
        }
        linkedInRequestOption(page)?.let {
            if (accountName.isNotBlank()) return GuidedExportStep.Click(
                "${replacementRequest ?: "linkedin-first"}:submit", "Requesting the archive", it, submit = true,
            )
        }
        // An unrecognized layout still has LinkedIn's own request control; it is pressed at most once.
        if (requestAuthorized && accountName.isNotBlank() && submitted.none { it.endsWith(":submit") }) providerFallbackRequest(guide, page)?.let {
            return GuidedExportStep.Click("linkedin-fallback:submit", "Requesting the archive", AccountExportOption(it, emptySet()), submit = true)
        }
        return GuidedExportStep.Review("Review and complete the archive request on LinkedIn.")
    }

    private fun snapshot(onPage: (PageSnapshot?) -> Unit) {
        val expectedRun = run
        val expectedNavigation = pageNavigation()
        scope.launch {
            val raw = try { web.evaluateProviderPage(ExportBrowser.snapshotScript(policy)) }
            catch (error: CancellationException) { throw error }
            catch (_: Exception) { "null" }
            if (!valid(expectedRun, expectedNavigation)) {
                if (!closed && expectedRun == run && phase == ExportRunPhase.Saving) onPage(null)
                return@launch
            }
            onPage(decodeAccountExportPage(raw))
        }
    }

    private var profileSelectedAt: Int? = null

    /** Selects the verified profile once per page navigation. Never submits. */
    private fun selectProfile(page: PageSnapshot, step: GuidedExportStep.Click) {
        val navigation = pageNavigation()
        val expectedRun = run
        if (profileSelectedAt == navigation) return
        profileSelectedAt = navigation
        val script = ExportBrowser.clickScript(policy, page, step.option.control, step.option.requiredLines, allowSubmit = false)
        scope.launch {
            if (!valid(expectedRun, navigation) || !accountVerified()) return@launch
            val result = web.evaluateProviderPage(script)
            android.util.Log.i("MuxProviderExport", "${guide.network} verified profile " + if (result == "true") "selected" else "not_selected")
        }
    }

    private fun apply(page: PageSnapshot, step: GuidedExportStep.Click) {
        if (!requestAuthorized) return
        val seen = if (step.submit) submitted else chosen
        if (!seen.add(step.key)) {
            waitForChange()
            return
        }
        unchanged = 0
        status = step.label
        val expectedRun = run
        val expectedNavigation = pageNavigation()
        val option = step.option
        fun click() {
            if (!requestAuthorized || !accountVerified()) {
                seen.remove(step.key)
                requestAuthorized = false
                review("The linked account could not be verified. Check the provider sign-in before continuing.")
                return
            }
            if (step.metaAllInformation != null) submittedMetaScope = step.metaAllInformation
            val script = if (step.submit && guide == AccountExportGuide.LinkedIn) {
                linkedInExactPageClickScript(page, option.control, allowSubmit = true, requiredControl = option.requiredControl)
            } else {
                ExportBrowser.clickScript(policy, page, option.control, option.requiredLines,
                    allowSubmit = step.submit, requireNoDialog = step.requireNoDialog, requiredControl = option.requiredControl,
                    exactPage = step.submit || option.exactPage, requiredDates = option.requiredDates)
            }
            scope.launch {
                val result = web.evaluateProviderPage(script)
                if (step.submit) android.util.Log.i("MuxProviderExport", "${guide.network} request submit control " + when (result) { "true" -> "activated"; "null" -> "unknown"; else -> "rejected" })
                if (!valid(expectedRun, expectedNavigation) || phase != ExportRunPhase.Running) return@launch
                if (result != "true") {
                    if (result != "null" && step.metaAllInformation != null) submittedMetaScope = null
                    if (result == "null") {
                        requestAuthorized = false
                        review("The provider didn’t confirm the action. Check existing exports before continuing; Mux won’t repeat it.")
                    } else review("The provider page changed. Continue on the provider page.")
                }
                schedule()
            }
        }
        if (step.submit) scope.launch {
            val sameAccount = try { verifyRequestAccount() }
            catch (error: CancellationException) { throw error }
            catch (_: Exception) { false }
            if (!sameAccount || !accountVerified()) {
                seen.remove(step.key)
                requestAuthorized = false
                review("The provider account changed. Log in with the linked account.")
                return@launch
            }
            if (guide != AccountExportGuide.LinkedIn) {
                if (valid(expectedRun, expectedNavigation) && phase == ExportRunPhase.Running) click()
                return@launch
            }
            if (!valid(expectedRun, expectedNavigation) || phase != ExportRunPhase.Running) {
                seen.remove(step.key)
                return@launch
            }

            val claimed = try {
                claimRequest(step.key)
            } catch (error: CancellationException) {
                throw error
            } catch (_: Exception) {
                false
            }
            if (!valid(expectedRun, expectedNavigation) || phase != ExportRunPhase.Running) return@launch
            if (!claimed) {
                review("Check LinkedIn for an existing request before trying again.")
                return@launch
            }
            if (step.key.startsWith("linkedin-replace:")) replacementRequest = step.key
            click()
        } else {
            click()
        }
    }

    private fun valid(expectedRun: Int, expectedNavigation: Int): Boolean =
        !closed && canReadPage() && expectedRun == run && expectedNavigation == pageNavigation()

    private fun waitForChange() {
        if (++unchanged >= 30) review("The provider did not confirm the next step. Continue on the provider page.")
    }

    private fun review(message: String) {
        phase = ExportRunPhase.Review
        status = message
    }

    fun close() {
        closed = true
        busy?.release()
        busy = null
        run++
        main.removeCallbacks(poll)
    }
}

internal fun decodeAccountExportPage(raw: String?): PageSnapshot? = runCatching {
    val text = (Json.parseToJsonElement(raw.orEmpty()) as JsonPrimitive).content
    MostJson.decodeFromString(PageSnapshot.serializer(), text)
}.getOrNull()

/** Classifies an exception that escaped a ready import into a fixed, user-explained issue. */
internal fun unexpectedImportIssue(error: Throwable): String = when (error) {
    is java.io.IOException -> "download"
    is CoreError -> "save"
    else -> "unexpected"
}
