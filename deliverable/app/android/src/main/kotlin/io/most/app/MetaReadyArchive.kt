package io.most.app

import android.content.Context
import android.content.MutableContextWrapper
import android.os.SystemClock
import android.webkit.CookieManager
import android.webkit.WebView
import io.most.shared.AccountExportGuide
import io.most.shared.PageControl
import io.most.shared.PageSnapshot
import io.most.shared.providerImportProblem
import java.net.URI
import java.util.IdentityHashMap
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal data class MetaReadyEvidence(
    val control: PageControl,
    val requested: String?,
    val key: String?,
    val operationKey: String,
)

private fun String.readyLine() = replace(Regex("[\\s\\u00a0]+"), " ").trim()

internal fun containsMetaReadyDownloads(page: PageSnapshot): Boolean =
    page.text.lineSequence().any { it.readyLine() == "Available downloads" }

internal fun metaReadyKey(guide: AccountExportGuide, accountName: String, date: String): String =
    linkedInArchiveKey("${guide.network}\n${accountName.readyLine()}\nExport to Device · Once · JSON\n$date")

internal fun metaReadyArchive(guide: AccountExportGuide, accountName: String, page: PageSnapshot): MetaReadyEvidence? {
    if (guide == AccountExportGuide.LinkedIn || accountName.isBlank() || !exportPolicy(guide).acceptsSetup(page.url)) return null
    val lines = page.text.lineSequence().map(String::readyLine).filter(String::isNotEmpty).toList()
    val heading = lines.indices.singleOrNull { lines[it] == "Available downloads" } ?: return null
    val card = "${accountName.readyLine()} (${guide.provider})"
    val after = (heading + 1 until lines.size).firstOrNull { lines[it] in setOf("Requested", "Past activity") } ?: lines.size
    val index = (heading + 1 until after).singleOrNull { lines[it] == card } ?: return null
    val format = "Export to Device · Once · JSON"
    if (lines.getOrNull(index + 1) != "Available information" || lines.getOrNull(index + 2) != format) return null
    val download = page.controls.singleOrNull {
        it.role in setOf("button", "link") && !it.disabled && it.label.readyLine() == "Download"
    } ?: return null
    val following = lines.drop(index + 3).takeWhile { it != "Download" && !it.endsWith(" (${guide.provider})") }.take(4)
    val requested = following.singleOrNull { it.startsWith("Requested on ") }
        ?.removePrefix("Requested on ")?.let(::parseMetaReceiptDate)?.toString()
    val key = requested?.let { metaReadyKey(guide, accountName, it) }
    // Identity for this browser action when Meta does not show an archive ID or date.
    // Durable import identity comes from the verified ZIP contents in that case.
    val operation = key ?: linkedInArchiveKey("${guide.network}\n$card\n$format\nready-control")
    return MetaReadyEvidence(download, requested, key, operation)
}

/** Calendar dates and file sizes cannot reconnect a fresh selection to an older collection. */
internal fun metaArchiveSelectionKey(profile: String, operation: String, selection: String): String =
    linkedInArchiveKey("$profile\n$operation\n$selection")

internal enum class MetaReadyPage { Continue, Password, Checkpoint, ReadyAgain, ChangedAccount, ChangedArchive }

internal fun metaReadyPage(
    original: MetaReadyEvidence, expectedProfile: String, currentProfile: String?,
    candidate: MetaReadyEvidence?, challenge: String, returnedFromChallenge: Boolean = false,
): MetaReadyPage = when {
    currentProfile != null && currentProfile != expectedProfile -> MetaReadyPage.ChangedAccount
    challenge == "password" -> MetaReadyPage.Password
    challenge == "checkpoint" -> MetaReadyPage.Checkpoint
    candidate != null && candidate.operationKey != original.operationKey -> MetaReadyPage.ChangedArchive
    returnedFromChallenge && candidate != null && currentProfile == expectedProfile -> MetaReadyPage.ReadyAgain
    else -> MetaReadyPage.Continue
}

internal fun isInstagramArchiveDelivery(url: URI): Boolean {
    val host = url.host?.lowercase() ?: return false
    return url.scheme == "https" && url.userInfo == null && url.port in setOf(-1, 443) &&
        url.rawFragment == null && url.rawPath?.startsWith('/') == true &&
        (host == "instagram.com" || host.endsWith(".instagram.com") ||
            host.endsWith(".fbcdn.net") || host.endsWith(".cdninstagram.com"))
}

/** Facebook delivers its ready export from facebook.com hosts (including bigzipfiles) or Meta's file CDNs. */
internal fun isFacebookArchiveDelivery(url: URI): Boolean {
    val host = url.host?.lowercase() ?: return false
    return url.scheme == "https" && url.userInfo == null && url.port in setOf(-1, 443) &&
        url.rawFragment == null && url.rawPath?.startsWith('/') == true &&
        (host == "facebook.com" || host.endsWith(".facebook.com") ||
            host.endsWith(".fbcdn.net") || host.endsWith(".fbsbx.com"))
}

internal fun isMetaArchiveDelivery(guide: AccountExportGuide, url: URI): Boolean = when (guide) {
    AccountExportGuide.Instagram -> isInstagramArchiveDelivery(url)
    AccountExportGuide.Facebook -> isFacebookArchiveDelivery(url)
    AccountExportGuide.LinkedIn -> false
}

internal data class ArchiveDownloadSignal(val url: String, val userAgent: String, val issue: String? = null,
    val selection: MetaReadyPickup.FileSelection? = null, val nativeHandoff: Boolean = false,
    val instagramDelivery: Boolean = false, val navigationHeaders: Map<String, String> = emptyMap(),
    val navigationSource: String? = null)

internal sealed interface MetaReadyResult {
    data object Imported : MetaReadyResult
    data object Password : MetaReadyResult
    data object Checkpoint : MetaReadyResult
    data class Failure(val reason: String, val guidance: String? = null) : MetaReadyResult
}

internal object MetaReadyPickup {
    data class Pending(
        val owner: String, val guide: AccountExportGuide, val name: String, val profile: String,
        val evidence: MetaReadyEvidence, val originalPage: PageSnapshot, val web: WebView, val download: Channel<ArchiveDownloadSignal>,
        val destinationRejected: () -> Boolean,
        val reimport: Boolean = false, val reimportCollectionKey: String? = null,
    ) {
        var collection: MetaArchiveCollection? = null
        var selectedPart: Int? = null
        var manualPart: Int? = null
        var manualOnly = false
        var trustedFilesOnly = false
        var observedFiles: MetaArchivePartsPage? = null
        var uncertainPart: Int? = null
        var invalidated = false
        var importedReceiptKey: String? = null
        var awaitingConfirmation = false
        var confirmationKind: String? = null
        var appFileToken: String? = null
        val gestureRecovery = MetaFileGestureRecovery()
        var fileSelection: FileSelection? = null
        var rejectedSelection: FileSelection? = null
        val navigationWake = Channel<Unit>(Channel.CONFLATED)
        var readingPart = false
        var deferredSignal: ArchiveDownloadSignal? = null
    }

    class FileSelection internal constructor(internal val entry: Pending, internal val index: Int,
        internal val page: MetaArchivePartsPage, internal var collection: MetaArchiveCollection? = entry.collection,
        internal var awaitingAppClick: Boolean = false)

    fun fileSelection(web: WebView): FileSelection? = bound[web]?.fileSelection

    fun authorizeAppFile(web: WebView, raw: String): Pair<FileSelection, String?>? {
        val entry = bound[web] ?: return null
        val selected = entry.fileSelection ?: return null
        // Both Meta providers: Facebook's Download link otherwise leaves for its file host unarmed.
        if (entry.guide == AccountExportGuide.LinkedIn || entry.awaitingConfirmation ||
            !selected.awaitingAppClick || !currentSelection(entry, selected)) return null
        val file = decodeMetaArchivePartGesture(raw, entry.guide, entry.name) ?: return null
        if (file.partIndex != selected.index || file.page != selected.page || file.page.url != web.url) return null
        selected.awaitingAppClick = false
        return selected to file.href
    }

    private enum class NativeCallbackQueueReason {
        UNBOUND, UNSCOPED, CHANNEL_MISMATCH, MISSING_SELECTION, INVALIDATED, READ_BUSY, STALE_SCOPE,
        ACCOUNT, INVALID_URL, INVALID_SIGNAL, DESTINATION_FRAGMENT, DESTINATION_ORIGIN, DESTINATION_SETUP,
        VERIFIED_SELECTION, DUPLICATE_PRESERVED, RETIRED_REPLACED, CHANNEL_CLOSED, CHANNEL_FULL,
    }

    private fun currentSelectionFailureReason(entry: Pending, selection: FileSelection): NativeCallbackQueueReason {
        if (bound[entry.web] !== entry) return NativeCallbackQueueReason.UNBOUND
        if (entry.invalidated) return NativeCallbackQueueReason.INVALIDATED
        if (entry.readingPart) return NativeCallbackQueueReason.READ_BUSY
        if (entry.fileSelection !== selection || entry.selectedPart != selection.index || entry.uncertainPart != selection.index)
            return NativeCallbackQueueReason.STALE_SCOPE
        if (!(entry.collection?.let {
                it === selection.collection && selection.index !in it.completed
            } ?: (selection.collection == null && entry.observedFiles === selection.page)))
            return NativeCallbackQueueReason.STALE_SCOPE
        // The original predicate already performed its final account check. Do not probe cookies again.
        return NativeCallbackQueueReason.ACCOUNT
    }

    private fun currentSelection(entry: Pending, selection: FileSelection): Boolean =
        bound[entry.web] === entry && !entry.invalidated && !entry.readingPart &&
            entry.fileSelection === selection && entry.selectedPart == selection.index &&
            entry.uncertainPart == selection.index && (entry.collection?.let {
                it === selection.collection && selection.index !in it.completed
            } ?: (selection.collection == null && entry.observedFiles === selection.page)) && currentMetaSession(entry.guide)?.profile == entry.profile

    fun rejectFileDestination(web: WebView, selection: FileSelection): Boolean {
        val entry = selection.entry
        if (entry.web !== web || !currentSelection(entry, selection)) return false
        entry.rejectedSelection = selection
        entry.navigationWake.trySend(Unit)
        return true
    }

    fun queueInstagramFileDelivery(web: WebView, selection: FileSelection, url: String, agent: String,
        headers: Map<String, String>): Boolean {
        val entry = selection.entry
        val destination = runCatching { URI(url) }.getOrNull() ?: return false
        if (url.length > 16_384 || !isMetaArchiveDelivery(entry.guide, destination) || entry.web !== web ||
            !currentSelection(entry, selection)) return false
        if (providerBrowserRequiresLogin(entry.guide, url) || exportPolicy(entry.guide).acceptsSetup(url)) return false
        // A file tap can establish the returned modal before await's next probe. Keep the
        // signal queued until await has checked the challenge, profile and same manifest.
        if (!queueVisibleDownload(web, entry.download, ArchiveDownloadSignal(url, agent, instagramDelivery = true, navigationHeaders = headers.toMap(), navigationSource = web.url)))
            return false
        entry.navigationWake.trySend(Unit)
        return true
    }

    private fun verifiedFileSignalFailureReason(entry: Pending, signal: ArchiveDownloadSignal): NativeCallbackQueueReason {
        val url = runCatching { URI(signal.url) }.getOrNull() ?: return NativeCallbackQueueReason.INVALID_URL
        val policy = exportPolicy(entry.guide)
        if (signal.userAgent.isBlank() || signal.issue != null) return NativeCallbackQueueReason.INVALID_SIGNAL
        if (url.rawFragment != null) return NativeCallbackQueueReason.DESTINATION_FRAGMENT
        if (signal.instagramDelivery || usesBrowserDelivery(entry.guide, signal)) {
            if (!isMetaArchiveDelivery(entry.guide, url)) return NativeCallbackQueueReason.DESTINATION_ORIGIN
        } else if (!policy.allows(signal.url)) return NativeCallbackQueueReason.DESTINATION_ORIGIN
        if (policy.acceptsSetup(signal.url)) return NativeCallbackQueueReason.DESTINATION_SETUP
        // The original predicate already performed its final account check. Do not probe cookies again.
        return NativeCallbackQueueReason.ACCOUNT
    }

    private fun verifiedFileSignal(entry: Pending, signal: ArchiveDownloadSignal): Boolean {
        val url = runCatching { URI(signal.url) }.getOrNull() ?: return false
        if (signal.userAgent.isBlank() || signal.issue != null || url.rawFragment != null) return false
        if (entry.guide == AccountExportGuide.Instagram || signal.instagramDelivery || usesBrowserDelivery(entry.guide, signal)) {
            return isMetaArchiveDelivery(entry.guide, url) && !providerBrowserRequiresLogin(entry.guide, signal.url) &&
                !exportPolicy(entry.guide).acceptsSetup(signal.url) && currentMetaSession(entry.guide)?.profile == entry.profile
        }
        val policy = exportPolicy(entry.guide)
        return policy.allows(signal.url) && !policy.acceptsSetup(signal.url) &&
            metaSession(entry.guide, CookieManager.getInstance().getCookie(signal.url).orEmpty())?.profile == entry.profile
    }

    private fun recordNativeCallbackQueue(accepted: Boolean, reason: NativeCallbackQueueReason): Boolean {
        android.util.Log.i("MuxProviderExport", "native_callback_queue ${if (accepted) "accepted" else "dropped"} reason=${reason.name.lowercase()}")
        return accepted
    }

    /** Capture the current native callback identity; only await may claim it over a rejection. */
    fun queueVisibleDownload(web: WebView, downloads: Channel<ArchiveDownloadSignal>, signal: ArchiveDownloadSignal): Boolean {
        val entry = bound[web]
        val fileScope = entry?.let { it.collection != null || it.observedFiles != null || it.fileSelection != null } == true
        if (fileScope) {
            if (entry!!.download !== downloads) return recordNativeCallbackQueue(false, NativeCallbackQueueReason.CHANNEL_MISMATCH)
            val selection = entry!!.fileSelection ?: return recordNativeCallbackQueue(false, NativeCallbackQueueReason.MISSING_SELECTION)
            if (!currentSelection(entry, selection)) return recordNativeCallbackQueue(false, currentSelectionFailureReason(entry, selection))
            if (!verifiedFileSignal(entry, signal)) return recordNativeCallbackQueue(false, verifiedFileSignalFailureReason(entry, signal))
            val scoped = signal.copy(selection = selection, nativeHandoff = true)
            val first = downloads.trySend(scoped)
            if (first.isSuccess) return recordNativeCallbackQueue(true, NativeCallbackQueueReason.VERIFIED_SELECTION)
            val queued = downloads.tryReceive().getOrNull()
            // Preserve the first verified callback for this selection; retired signals cannot block it.
            if (queued?.nativeHandoff == true && queued.selection === selection && verifiedFileSignal(entry, queued)) {
                val restored = downloads.trySend(queued)
                return recordNativeCallbackQueue(restored.isSuccess, if (restored.isSuccess) NativeCallbackQueueReason.DUPLICATE_PRESERVED
                    else if (restored.isClosed) NativeCallbackQueueReason.CHANNEL_CLOSED else NativeCallbackQueueReason.CHANNEL_FULL)
            }
            val replaced = downloads.trySend(scoped)
            return recordNativeCallbackQueue(replaced.isSuccess, if (replaced.isSuccess) NativeCallbackQueueReason.RETIRED_REPLACED
                else if (replaced.isClosed) NativeCallbackQueueReason.CHANNEL_CLOSED else NativeCallbackQueueReason.CHANNEL_FULL)
        }
        val unscoped = downloads.trySend(signal.copy(selection = null, nativeHandoff = true))
        return recordNativeCallbackQueue(unscoped.isSuccess, if (unscoped.isSuccess) {
            if (entry == null) NativeCallbackQueueReason.UNBOUND else NativeCallbackQueueReason.UNSCOPED
        } else if (unscoped.isClosed) NativeCallbackQueueReason.CHANNEL_CLOSED else NativeCallbackQueueReason.CHANNEL_FULL)
    }

    /** Keep only an already-verified callback still pinned to the same pending file. */
    fun retainPendingDownload(web: WebView, downloads: Channel<ArchiveDownloadSignal>) {
        val signal = downloads.tryReceive().getOrNull() ?: return
        val entry = bound[web] ?: return
        val selection = signal.selection ?: return
        if (entry.download === downloads && currentSelection(entry, selection) && verifiedFileSignal(entry, signal))
            downloads.trySend(signal)
    }

    private suspend fun initializeCollection(entry: Pending, files: MetaArchivePartsPage) {
        if (entry.collection != null) return
        if (entry.observedFiles?.let { metaArchiveManifest(it, entry.profile) != metaArchiveManifest(files, entry.profile) } == true)
            throw ReadyArchiveFailure("page")
        if (entry.reimport && entry.reimportCollectionKey == null)
            throw ReadyArchiveFailure("collection", "The provider changed this export’s file layout. Reopen the export list and verify this archive again. Earlier imports are kept.")
        val key = entry.reimportCollectionKey ?: metaArchiveSelectionKey(entry.profile, entry.evidence.operationKey, UUID.randomUUID().toString())
        entry.collection = MetaArchiveCollection(key, metaArchiveManifest(files, entry.profile), files, entry.evidence.requested, reimport = entry.reimport)
        entry.fileSelection?.takeIf {
            it.collection == null && entry.observedFiles === it.page && entry.collection!!.matches(it.page, entry.profile)
        }?.collection = entry.collection
        entry.collection!!.refresh(entry.owner)
    }

    private suspend fun claimNativeHandoff(entry: Pending): ArchiveDownloadSignal? {
        val signal = entry.download.tryReceive().getOrNull() ?: return null
        val selection = signal.selection
        if (selection == null || !signal.nativeHandoff) {
            if (entry.deferredSignal == null) entry.deferredSignal = signal
            return null
        }
        if (!currentSelection(entry, selection) || !exportPolicy(entry.guide).allows(entry.web.url.orEmpty()) ||
            !verifiedFileSignal(entry, signal)) return null
        if (entry.collection == null) {
            initializeCollection(entry, selection.page)
            if (!currentSelection(entry, selection)) return null
        }
        if (entry.rejectedSelection === selection) entry.rejectedSelection = null
        entry.deferredSignal = null
        return signal
    }

    private suspend fun readSignal(entry: Pending, signal: ArchiveDownloadSignal,
        onStatus: (String) -> Unit): MetaReadyResult? {
        if (currentMetaSession(entry.guide)?.profile != entry.profile) return MetaReadyResult.Failure("sign_in")
        val current = entry.collection
        if (signal.selection != null && !currentSelection(entry, signal.selection)) return MetaReadyResult.Failure("page")
        if (signal.selection != null && current == null) return MetaReadyResult.Failure("page")
        val selected = entry.selectedPart
        if (current != null && selected == null) return MetaReadyResult.Failure("page")
        onStatus(if (current == null) "Importing the ready archive…"
            else "${current.progress()} · Reading file $selected…")
        entry.readingPart = true
        val result = try { import(entry, signal) } finally { entry.readingPart = false }
        if (result != MetaReadyResult.Imported) return result
        if (current == null || current.completed.size == current.page.parts.size) return MetaReadyResult.Imported
        entry.selectedPart = null
        entry.uncertainPart = null
        entry.fileSelection = null
        entry.manualOnly = entry.trustedFilesOnly || entry.gestureRecovery.retried
        entry.gestureRecovery.clear()
        // A manual-only provider needs its next trusted file tap, not an active read spinner.
        return if (entry.manualOnly) MetaReadyResult.Failure("link_timeout", fileGuidance(entry)) else null
    }

    private suspend fun queuedTerminal(entry: Pending, onStatus: (String) -> Unit): MetaReadyResult? {
        val signal = claimNativeHandoff(entry) ?: return null
        // A completed part is durable; a probe timeout must not claim the whole collection complete.
        return readSignal(entry, signal, onStatus)
            ?: MetaReadyResult.Failure("link_timeout", fileGuidance(entry))
    }

    private fun destinationFailure() = MetaReadyResult.Failure("link_origin")

    private fun takeDestinationRejection(entry: Pending): Boolean {
        val selection = entry.rejectedSelection ?: return false
        entry.rejectedSelection = null
        if (!currentSelection(entry, selection)) return false
        entry.selectedPart = null
        entry.manualPart = null
        entry.fileSelection = null
        entry.deferredSignal = null
        entry.manualOnly = true
        entry.trustedFilesOnly = true
        entry.gestureRecovery.clear()
        return true
    }

    private val pending = mutableMapOf<String, Pending>()
    private val bound = IdentityHashMap<WebView, Pending>()

    fun hasBoundPickup(web: WebView): Boolean = bound[web]?.invalidated == false
    fun fileGestureGuidance(web: WebView): String? = bound[web]?.takeIf {
        !it.invalidated && !it.readingPart && !it.awaitingConfirmation && it.collection != null &&
            it.manualOnly && (it.selectedPart == null || it.gestureRecovery.offered)
    }?.let(::fileGuidance)
    fun mayRecheckFile(web: WebView): Boolean = bound[web]?.let {
        !it.invalidated && !it.readingPart && !it.awaitingConfirmation && it.collection != null &&
            it.selectedPart != null && it.gestureRecovery.retried
    } == true
    fun isReimport(web: WebView): Boolean = bound[web]?.let { !it.invalidated && it.reimport } == true
    fun confirmationKind(web: WebView): String? = bound[web]?.takeUnless { it.invalidated }?.confirmationKind
    fun progress(web: WebView): ProviderActionProgress? = bound[web]?.takeUnless { it.invalidated }?.collection?.let {
        ProviderActionProgress(it.completed.size, it.page.parts.size)
    }

    fun boundReadyPage(web: WebView): PageSnapshot? = bound[web]?.takeIf {
        !it.invalidated && currentMetaSession(it.guide)?.profile == it.profile
    }?.originalPage

    fun hasBoundCollection(web: WebView): Boolean = bound[web]?.let { it.collection != null && !it.invalidated } == true
    fun isInvalidated(web: WebView): Boolean = bound[web]?.invalidated == true
    fun boundOperation(web: WebView): String? = bound[web]?.evidence?.key.orEmpty()
    fun verifiedReceiptKey(web: WebView): String? = bound[web]?.let { it.collection?.key ?: it.importedReceiptKey }
    fun receiptKey(web: WebView): String? = bound[web]?.let { it.collection?.key ?: it.importedReceiptKey ?: it.evidence.key }

    fun release(web: WebView) { bound.remove(web) }

    fun hasPendingPart(web: WebView): Boolean = bound[web]?.let {
        !it.invalidated && it.collection != null && it.selectedPart != null && it.selectedPart == it.uncertainPart
    } == true

    fun fileGuidance(web: WebView): String? = bound[web]?.let(::fileGuidance)

    /** While a file is downloading, a further tap is refused; say so rather than asking for another tap. */
    fun readingNotice(web: WebView): String? = bound[web]?.takeIf { !it.invalidated && it.readingPart }?.let {
        (it.selectedPart?.let { part -> "File $part" } ?: "The current file") +
            " is still downloading. Keep this screen open until it finishes."
    }

    private fun fileGuidance(entry: Pending): String? {
        if (entry.awaitingConfirmation) return "Complete the provider confirmation."
        val page = entry.collection?.page ?: entry.observedFiles ?: return null
        val completed = entry.collection?.completed.orEmpty()
        val next = entry.uncertainPart ?: entry.selectedPart ?: page.parts.firstOrNull {
            it.index !in completed
        }?.index ?: return null
        if (entry.selectedPart != null && entry.gestureRecovery.retried)
            return "${completed.size} of ${page.parts.size} files imported. File $next has not arrived yet."
        return metaFileGestureGuidance(next, page.parts.size, completed.size)
    }


    /** Failed navigations do not generate DownloadListener callbacks. Keep their exact selected URL. */
    fun httpPartFailure(web: WebView, url: String, status: Int): String? {
        val entry = bound[web] ?: return null
        if (entry.invalidated || entry.collection == null || entry.selectedPart == null ||
            currentMetaSession(entry.guide)?.profile != entry.profile ||
            !exportPolicy(entry.guide).allows(url) || exportPolicy(entry.guide).acceptsSetup(url)) return null
        val issue = when (status) {
            404, 410 -> "unavailable"
            401, 403 -> "sign_in"
            in 500..599 -> "download"
            else -> return null
        }
        // Core rechecks this response with bounded ranges and records only a failure, never a receipt.
        val selection = entry.fileSelection?.takeIf { currentSelection(entry, it) } ?: return null
        entry.deferredSignal = ArchiveDownloadSignal(url, web.settings.userAgentString, selection = selection)
        entry.navigationWake.trySend(Unit)
        return issue
    }

    fun manualPart(web: WebView, raw: String): Boolean {
        val entry = bound[web] ?: return false
        if (entry.invalidated) return false
        if (currentMetaSession(entry.guide)?.profile != entry.profile) return false
        val gesture = decodeMetaArchivePartGesture(raw, entry.guide, entry.name) ?: return false
        val collection = entry.collection
        val selectedRetry = entry.gestureRecovery.permitsSelectedRetry(entry.selectedPart, gesture.partIndex)
        if (entry.selectedPart != null && !selectedRetry || entry.uncertainPart?.let { it != gesture.partIndex } == true ||
            collection?.completed?.contains(gesture.partIndex) == true) return false
        if (collection != null && !collection.matches(gesture.page, entry.profile) ||
            entry.observedFiles?.let { metaArchiveManifest(it, entry.profile) != metaArchiveManifest(gesture.page, entry.profile) } == true) {
            // A native callback has no trustworthy request-to-row identifier. Never reuse
            // this WebView after competing selections could have issued two transfers.
            entry.invalidated = true
            return false
        }
        if (selectedRetry) entry.trustedFilesOnly = true
        if (entry.trustedFilesOnly) entry.gestureRecovery.trustedRetry()
        entry.observedFiles = gesture.page
        entry.manualPart = gesture.partIndex
        entry.selectedPart = gesture.partIndex
        entry.uncertainPart = gesture.partIndex
        entry.fileSelection = FileSelection(entry, gesture.partIndex, gesture.page)
        return true
    }

    suspend fun resumeVisible(web: WebView, onStatus: (String) -> Unit) {
        val entry = bound[web]?.takeIf { !it.invalidated } ?: throw ReadyArchiveFailure("page")
        onStatus(fileGuidance(entry) ?: "Checking the previously selected archive…")
        when (val outcome = await(entry, visible = true, onStatus = onStatus)) {
            MetaReadyResult.Imported -> Unit
            is MetaReadyResult.Failure -> throw ReadyArchiveFailure(outcome.reason, outcome.guidance)
            else -> throw ReadyArchiveFailure("confirmation")
        }
    }

    fun take(owner: String, guide: AccountExportGuide, context: Context): Pending? {
        val entry = pending[owner]?.takeIf { it.guide == guide } ?: return null
        pending.remove(owner)
        (entry.web.context as? MutableContextWrapper)?.baseContext = context
        return entry
    }

    fun discard(guide: AccountExportGuide, owner: String) {
        val entry = pending[owner]?.takeIf { it.guide == guide } ?: return
        pending.remove(owner)
        bound.remove(entry.web)
        entry.download.close()
        entry.web.stopLoading()
        entry.web.destroy()
    }

    suspend fun start(
        web: WebView, accountId: String, guide: AccountExportGuide, profileName: String,
        profile: String, page: PageSnapshot, ready: MetaReadyEvidence, requestedRange: MetaRequestedExport?,
        destinationRejected: () -> Boolean,
    ): MetaReadyResult {
        val download = Channel<ArchiveDownloadSignal>(1)
        val entry = Pending(accountId, guide, profileName, profile, ready, page, web, download, destinationRejected)
        web.setDownloadListener { url, agent, _, _, _ ->
            if (!url.isNullOrBlank() && !agent.isNullOrBlank()) download.trySend(ArchiveDownloadSignal(url, agent))
        }
        if (ready.key != null) {
            val range = requestedRange?.takeIf { it.requestedOn == ready.requested && it.start != null }
            observeProviderArchive(accountId, ready.key, "ready", ready.requested, rangeStart = range?.start, rangeEnd = range?.end)
        }
        val script = ExportBrowser.clickScript(exportPolicy(guide), page, ready.control, allowSubmit = false, exactPage = true)
        if (web.readyEvaluate(script) != "true") {
            download.close()
            return MetaReadyResult.Failure("page")
        }
        android.util.Log.i("MuxProviderExport", "${guide.network} ready download selected")
        val result = await(entry, visible = false)
        if (result == MetaReadyResult.Password || result == MetaReadyResult.Checkpoint) {
            pending.put(accountId, entry)?.let {
                it.download.close()
                it.web.stopLoading()
                it.web.destroy()
            }
        } else {
            download.close()
            bound.remove(web)
        }
        return result
    }

    suspend fun importVisible(
        web: WebView, owner: String, guide: AccountExportGuide, name: String, profile: String,
        page: PageSnapshot, ready: MetaReadyEvidence, downloads: Channel<ArchiveDownloadSignal>,
        manual: Boolean, onStatus: (String) -> Unit, reimport: Boolean = false, reimportCollectionKey: String? = null,
        appFileToken: String? = null,
    ) {
        val entry = Pending(owner, guide, name, profile, ready, page, web, downloads, { false }, reimport, reimportCollectionKey)
        entry.appFileToken = appFileToken
        ready.key?.let { key ->
            observeProviderArchive(owner, key, "ready", ready.requested)
        }
        bound[web] = entry
        onStatus("Waiting for ${guide.provider} to start the archive download…")
        if (!manual) {
            val option = ExportBrowser.clickScript(exportPolicy(guide), page, ready.control, allowSubmit = false, exactPage = true)
            if (currentMetaSession(guide)?.profile != profile) throw ReadyArchiveFailure("sign_in")
            try {
                if (web.readyEvaluate(option) != "true") throw ReadyArchiveFailure("page")
            } catch (failure: ReadyArchiveFailure) {
                if (failure.issue != "link_timeout") throw failure
                // The click may have run. Watch this exact pickup without clicking again.
                entry.manualOnly = true
            }
        }
        when (val result = await(entry, visible = true, onStatus = onStatus)) {
            MetaReadyResult.Imported -> Unit
            is MetaReadyResult.Failure -> throw ReadyArchiveFailure(result.reason, result.guidance)
            else -> throw ReadyArchiveFailure("confirmation")
        }
    }

    suspend fun await(
        entry: Pending, visible: Boolean, awaitingConfirmation: Boolean = false, onStatus: (String) -> Unit = {},
    ): MetaReadyResult {
        var confirming = awaitingConfirmation || entry.awaitingConfirmation
        var providerChallenge = ""
        var verifyingReturn = false
        var returnVerificationDeadline: Long? = null
        var handoffDeadline = SystemClock.elapsedRealtime() + 20_000L
        val policy = exportPolicy(entry.guide)
        bound[entry.web] = entry
        return try {
            withTimeoutOrNull(if (visible) 300_000L else 12_000L) {
                entry.collection?.refresh(entry.owner)
                while (true) {
                    val location = entry.web.url.orEmpty()
                    if (entry.invalidated) return@withTimeoutOrNull MetaReadyResult.Failure("collection")
                    if (entry.destinationRejected() || !policy.allows(location)) {
                        return@withTimeoutOrNull MetaReadyResult.Failure("link_origin")
                    }
                    val session = currentMetaSession(entry.guide)
                    if (session != null && session.profile != entry.profile) {
                        return@withTimeoutOrNull MetaReadyResult.Failure("sign_in")
                    }
                    var challenge = metaReadyChallenge(entry.web, entry.guide)
                    val files = if (challenge != "password" && challenge != "checkpoint")
                        decodeMetaArchiveParts(entry.web.readyEvaluate(MetaArchiveParts.snapshotScript(policy, entry.name)),
                            entry.guide, entry.name) else null
                    val rootPage = if (files == null && challenge != "password" && challenge != "checkpoint")
                        decodeAccountExportPage(entry.web.readyEvaluate(ExportBrowser.snapshotScript(policy))) else null
                    val root = rootPage?.let { metaReadyArchive(entry.guide, entry.name, it) }
                    if (root != null && root.operationKey != entry.evidence.operationKey) {
                        entry.invalidated = true
                        return@withTimeoutOrNull MetaReadyResult.Failure("page")
                    }
                    val collection = entry.collection
                    if (files != null && collection != null && !collection.matches(files, entry.profile)) {
                        entry.invalidated = true
                        return@withTimeoutOrNull MetaReadyResult.Failure("page")
                    }
                    if (challenge == "checkpoint_route") {
                        challenge = if (root?.operationKey == entry.evidence.operationKey ||
                            files != null && collection != null && collection.matches(files, entry.profile)) "" else "checkpoint"
                    }
                    if (challenge.isNotEmpty()) {
                        entry.confirmationKind = challenge
                        entry.manualOnly = true
                        if (!confirming) {
                            entry.selectedPart = null
                            entry.manualPart = null
                        }
                        if (!visible) return@withTimeoutOrNull if (challenge == "password")
                            MetaReadyResult.Password else MetaReadyResult.Checkpoint
                        if (!confirming || providerChallenge != challenge) {
                            setProviderExportPhase(entry.owner, "reauth_required",
                                detail = if (challenge == "checkpoint") "checkpoint" else "",
                                key = collection?.key ?: entry.evidence.operationKey)
                        }
                        confirming = true
                        entry.awaitingConfirmation = true
                        providerChallenge = challenge
                        verifyingReturn = false
                        returnVerificationDeadline = null
                        onStatus(if (challenge == "password") "Enter your password on the provider page."
                            else "Complete the provider’s security check.")
                    } else if (confirming) {
                        if (!verifyingReturn) {
                            onStatus("Verifying the provider account and ready archive…")
                            returnVerificationDeadline = SystemClock.elapsedRealtime() + 10_000L
                        }
                        verifyingReturn = true
                        if (SystemClock.elapsedRealtime() >= (returnVerificationDeadline ?: Long.MAX_VALUE))
                            return@withTimeoutOrNull MetaReadyResult.Failure("page",
                                "Mux couldn’t match the returned page to the selected archive. Keep this provider page open and continue the same import.")
                        val sameFiles = files != null && collection != null && collection.matches(files, entry.profile)
                        if (collection != null && root != null && entry.evidence.key == null) {
                            entry.invalidated = true
                            return@withTimeoutOrNull MetaReadyResult.Failure("collection")
                        }
                        val sameRoot = root?.operationKey == entry.evidence.operationKey &&
                            (collection == null || entry.evidence.key != null)
                        if (session?.profile == entry.profile && (sameFiles || sameRoot)) {
                            setProviderExportPhase(entry.owner, "waiting")
                            onStatus("Continuing the verified archive…")
                            confirming = false
                            entry.awaitingConfirmation = false
                            entry.confirmationKind = null
                            providerChallenge = ""
                            verifyingReturn = false
                            entry.manualOnly = entry.trustedFilesOnly
                            // A trusted file tap can report the verified return before this poll.
                            if (entry.manualPart == null) entry.selectedPart = null
                            if (!sameFiles && sameRoot && !entry.manualOnly && rootPage != null && root != null) {
                                val reopen = ExportBrowser.clickScript(policy, rootPage, root.control, allowSubmit = false, exactPage = true)
                                if (entry.web.readyEvaluate(reopen) != "true")
                                    return@withTimeoutOrNull MetaReadyResult.Failure("page")
                            }
                            handoffDeadline = SystemClock.elapsedRealtime() + 120_000L
                        }
                    }
                    if (!confirming) {
                        if (files != null && session?.profile == entry.profile) {
                            if (entry.collection == null) initializeCollection(entry, files)
                            val current = entry.collection!!
                            if (current.completed.size == files.parts.size) return@withTimeoutOrNull MetaReadyResult.Imported
                            if (entry.manualPart != null) {
                                entry.manualPart = null
                                handoffDeadline = SystemClock.elapsedRealtime() + 120_000L
                            } else if (entry.selectedPart == null && !entry.manualOnly) {
                                val next = entry.uncertainPart?.takeUnless { it in current.completed }
                                    ?: files.parts.first { it.index !in current.completed }.index
                                // Associate the callback before the provider's synchronous click handler can run.
                                entry.selectedPart = next
                                entry.uncertainPart = next
                                val token = entry.appFileToken.takeIf { visible && entry.guide != AccountExportGuide.LinkedIn }
                                entry.fileSelection = FileSelection(entry, next, files, awaitingAppClick = token != null)
                                entry.gestureRecovery.started(SystemClock.elapsedRealtime())
                                if (entry.web.readyEvaluate(MetaArchiveParts.clickScript(policy, files, next, token)) != "true") {
                                    entry.selectedPart = null
                                    return@withTimeoutOrNull MetaReadyResult.Failure("page")
                                }
                                handoffDeadline = SystemClock.elapsedRealtime() + 20_000L
                            }
                            onStatus(if (entry.gestureRecovery.offered) fileGuidance(entry)
                                ?: "${current.progress()} · Waiting for the provider…"
                                else entry.selectedPart?.let { "${current.progress()} · Waiting for file $it…" }
                                    ?: fileGuidance(entry) ?: "${current.progress()} · Checking the next file…")
                        }
                        claimNativeHandoff(entry)?.let { signal ->
                            readSignal(entry, signal, onStatus)?.let { return@withTimeoutOrNull it }
                            handoffDeadline = SystemClock.elapsedRealtime() + 120_000L
                        }
                        if (takeDestinationRejection(entry)) return@withTimeoutOrNull destinationFailure()
                        val link = entry.deferredSignal?.also { entry.deferredSignal = null }
                            ?: entry.download.tryReceive().getOrNull()
                        if (link != null) {
                            if (visible && entry.collection != null && link.selection == null) continue
                            if (link.selection != null && !currentSelection(entry, link.selection)) continue
                            readSignal(entry, link, onStatus)?.let { return@withTimeoutOrNull it }
                            handoffDeadline = SystemClock.elapsedRealtime() + 120_000L
                        }
                        if (visible && entry.collection != null && entry.selectedPart != null &&
                            entry.gestureRecovery.offerIfDue(SystemClock.elapsedRealtime())) {
                            entry.manualOnly = true
                            return@withTimeoutOrNull MetaReadyResult.Failure("link_timeout", fileGuidance(entry))
                        }
                        if (visible && SystemClock.elapsedRealtime() >= handoffDeadline) {
                            entry.selectedPart = null
                            entry.manualOnly = true
                            return@withTimeoutOrNull MetaReadyResult.Failure("link_timeout", fileGuidance(entry))
                        }
                    }
                    withTimeoutOrNull(400) { entry.navigationWake.receive() }
                }
                @Suppress("UNREACHABLE_CODE")
                MetaReadyResult.Failure("link_timeout")
            } ?: (if (!confirming) queuedTerminal(entry, onStatus) else null)
                ?: if (!confirming && takeDestinationRejection(entry)) destinationFailure()
            else MetaReadyResult.Failure(when {
                confirming && verifyingReturn -> "page"
                confirming -> "confirmation"
                else -> "link_timeout"
            }, fileGuidance(entry))
        } catch (failure: Exception) {
            if (failure is CancellationException) throw failure
            if (failure is ReadyArchiveFailure && failure.issue == "link_timeout") {
                (if (!confirming) queuedTerminal(entry, onStatus) else null)
                    ?: if (!confirming && takeDestinationRejection(entry)) destinationFailure()
                    else {
                        entry.manualOnly = true
                        entry.gestureRecovery.offerIfDue(SystemClock.elapsedRealtime())
                        MetaReadyResult.Failure("link_timeout", failure.guidance ?: fileGuidance(entry))
                    }
            } else MetaReadyResult.Failure((failure as? ReadyArchiveFailure)?.issue ?: "download", (failure as? ReadyArchiveFailure)?.guidance)
        }
    }

    private suspend fun import(entry: Pending, signal: ArchiveDownloadSignal): MetaReadyResult {
        if (entry.invalidated) return MetaReadyResult.Failure("collection")
        val url = runCatching { URI(signal.url) }.getOrNull() ?: return MetaReadyResult.Failure("link_origin")
        val collection = entry.collection
        val selectedPart = entry.selectedPart
        val instagram = entry.guide == AccountExportGuide.Instagram
        // Instagram always, and Facebook off its front hosts, use the browser-identical Android transfer.
        val delivery = instagram || usesBrowserDelivery(entry.guide, signal)
        providerExportLog(entry.guide.network, "archive destination " +
            "host_class=${metaArchiveHostClass(url)} delivery=$delivery")
        val cookies = if (delivery) {
            if (!isMetaArchiveDelivery(entry.guide, url) || exportPolicy(entry.guide).acceptsSetup(signal.url))
                return MetaReadyResult.Failure("link_origin")
            if (signal.instagramDelivery && (collection == null || signal.selection == null))
                return MetaReadyResult.Failure("collection")
            ""
        } else {
            val policy = exportPolicy(entry.guide)
            if (!policy.allows(signal.url) || url.rawFragment != null || policy.acceptsSetup(signal.url))
                return MetaReadyResult.Failure("link_origin")
            val destinationCookies = CookieManager.getInstance().getCookie(signal.url).orEmpty()
            if (metaSession(entry.guide, destinationCookies)?.profile != entry.profile)
                return MetaReadyResult.Failure("sign_in")
            destinationCookies
        }
        suspend fun ingest(fd: Int?): MetaReadyResult {
            if (collection != null) {
                val index = selectedPart ?: return MetaReadyResult.Failure("page")
                if (!instagram) setProviderExportPhase(entry.owner, "reading", detail = "reading", key = collection.key)
                val issue = collection.import(entry.owner, index, signal.url, cookies, signal.userAgent,
                    instagramDeliveryProfile = entry.profile.takeIf { delivery }, archiveFD = fd)
                if (issue.isNotEmpty()) {
                    entry.manualOnly = true
                    entry.selectedPart = null
                    return MetaReadyResult.Failure(issue)
                }
                return MetaReadyResult.Imported
            }
            if (!instagram) setProviderExportPhase(entry.owner, "reading", detail = "reading", key = entry.evidence.operationKey)
            // A ready card can omit the date range. An additive import preserves
            // earlier relationships until a full snapshot is explicitly verified.
            val failure = importReadyArchive(entry.owner, "", url, cookies, signal.userAgent,
                incremental = true, instagramDeliveryProfile = entry.profile.takeIf { delivery }, archiveFD = fd, onReceipt = {
                    entry.importedReceiptKey = it
                    observeProviderArchive(entry.owner, it, "ready", entry.evidence.requested)
                })
            if (failure == "unavailable") {
                entry.evidence.key?.let { observeProviderArchive(entry.owner, it, "unavailable", entry.evidence.requested) }
            }
            return if (failure.isEmpty()) MetaReadyResult.Imported else MetaReadyResult.Failure(failure)
        }
        if (!delivery) return ingest(null)
        setProviderExportPhase(entry.owner, "reading", detail = "reading", key = collection?.key ?: entry.evidence.operationKey)
        val result = downloadInstagramArchive(entry.web.context.cacheDir, entry.profile, signal, entry.guide) { fd ->
            if (entry.invalidated || entry.collection !== collection || entry.selectedPart != selectedPart)
                MetaReadyResult.Failure("collection")
            else if (currentMetaSession(entry.guide)?.profile != entry.profile)
                MetaReadyResult.Failure(metaArchiveSignInIssue(entry.guide))
            else ingest(fd)
        }
        // Every transfer outcome is logged; a failed part must not end silently.
        providerExportLog(entry.guide.network, "transfer result " +
            ((result as? MetaReadyResult.Failure)?.reason ?: "imported"))
        return result
    }
}

private suspend fun metaReadyChallenge(web: WebView, guide: AccountExportGuide): String {
    if (!exportPolicy(guide).allows(web.url.orEmpty())) return ""
    // Inspect only the type and visibility of password inputs. Never read a
    // value, copy a field, or submit the provider's authentication form.
    val raw = web.readyEvaluate("""(function(){
      var path=location.pathname, t=(document.body?.innerText||'').toLowerCase();
      function visibleField(e){
        if(e.disabled||e.closest('[inert],[aria-hidden=true]'))return false;
        if(typeof e.checkVisibility==='function'&&
           !e.checkVisibility({opacityProperty:true,visibilityProperty:true,contentVisibilityAuto:true}))return false;
        var r=e.getBoundingClientRect();if(!r.width||!r.height)return false;
        for(var p=e;p&&p!==document.documentElement;p=p.parentElement){
          var css=getComputedStyle(p);
          if(css.visibility!=='visible'||Number(css.opacity)===0||css.contentVisibility==='hidden')return false;
          if(p===e)continue;
          var clip=p.getBoundingClientRect();
          if(['hidden','clip'].includes(css.overflowX)&&(r.right<=clip.left||r.left>=clip.right))return false;
          if(['hidden','clip'].includes(css.overflowY)&&(r.bottom<=clip.top||r.top>=clip.bottom))return false;
        }
        return true;
      }
      var password=Array.from(document.querySelectorAll('input[type=password]')).some(visibleField);
      if(password&&(t.includes('password')||/reauth|checkpoint|login/.test(path)))return 'password';
      var checkpoint=Array.from(document.querySelectorAll('h1,h2,[role=heading]')).some(function(e){
        return visibleField(e)&&/^security check(?: required)?$/i.test(e.innerText.trim());
      });
      if(checkpoint)return 'checkpoint';
      if(/checkpoint|challenge/.test(path))return 'checkpoint_route';
      return '';
    })()""")
    return raw.trim('"')
}

private suspend fun WebView.readyEvaluate(script: String): String =
    providerProbeValue { reply -> evaluateJavascript(script) { reply(it) } }
        ?: throw ReadyArchiveFailure("link_timeout").also {
            android.util.Log.i("MuxProviderExport", "provider browser probe timed out")
        }

/** Facebook's export leaves its front hosts for bigzipfiles or a CDN; that hop needs the browser-identical transfer. */
internal fun usesBrowserDelivery(guide: AccountExportGuide, signal: ArchiveDownloadSignal): Boolean =
    guide == AccountExportGuide.Facebook && (signal.instagramDelivery || !exportPolicy(guide).allows(signal.url))

internal fun metaArchiveSignInIssue(guide: AccountExportGuide): String =
    if (guide == AccountExportGuide.Instagram) "instagram_archive_sign_in" else "sign_in"

/** Fixed host classes only; never a hostname or path. */
internal fun metaArchiveHostClass(url: URI): String {
    val host = url.host?.lowercase().orEmpty()
    return when {
        host == "bigzipfiles.facebook.com" || host == "bigzipfiles.instagram.com" -> "bigzipfiles"
        host.endsWith(".fbcdn.net") -> "fbcdn"
        host.endsWith(".fbsbx.com") -> "fbsbx"
        host.endsWith(".cdninstagram.com") -> "cdninstagram"
        host in setOf("www.facebook.com", "m.facebook.com", "facebook.com", "accountscenter.facebook.com") -> "facebook_front"
        host == "facebook.com" || host.endsWith(".facebook.com") -> "facebook_other"
        host == "instagram.com" || host.endsWith(".instagram.com") -> "instagram"
        else -> "other"
    }
}
