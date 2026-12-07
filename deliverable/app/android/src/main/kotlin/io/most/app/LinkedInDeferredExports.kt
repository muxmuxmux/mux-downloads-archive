package io.most.app

import android.annotation.SuppressLint
import android.content.Context
import android.os.SystemClock
import android.webkit.CookieManager
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import io.most.shared.AccountExportGuide
import io.most.shared.MostJson
import io.most.shared.PageSnapshot
import java.net.URI
import java.time.Instant
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.coroutines.resume

private val linkedin = AccountExportGuide.LinkedIn
private val policy = exportPolicy(linkedin)
private val requestClaims = Mutex()
private const val PROBE_TIMEOUT_MS = 20_000L
private const val PROBE_INTERVAL_MS = 400L

private fun linkedInSession(cookies: String?): String? = cookies?.split(';')
    ?.map(String::trim)?.singleOrNull { it.startsWith("li_at=") && it.length > "li_at=".length }
    ?.let { linkedInArchiveKey("linkedin-browser-session\n" + it) }

private fun currentLinkedInSession(): String? =
    linkedInSession(CookieManager.getInstance().getCookie(linkedin.url))

private fun isLinkedInSignIn(url: String): Boolean =
    policy.allows(url) && URI(url).path.orEmpty().let { path ->
        path in setOf("/login", "/uas/login", "/authwall") || path.startsWith("/checkpoint/")
    }

internal fun hasLinkedInBrowserSession(): Boolean = currentLinkedInSession() != null

internal fun linkedInBrowserSessionFingerprint(): String? = currentLinkedInSession()

internal suspend fun verifyLinkedInBrowserAccount(accountId: String, userAgent: String): Boolean {
    val before = currentLinkedInSession() ?: return false
    val cookies = CookieManager.getInstance().getCookie(linkedin.url) ?: return false
    return verifyLinkedInExportProfile(accountId, cookies, userAgent) && before == currentLinkedInSession()
}

internal fun linkedInDesktopUserAgent(userAgent: String): String =
    userAgent.replaceFirst(Regex("\\([^)]*\\)"), "(X11; Linux x86_64)")
        .replace(" Mobile ", " ").replace(" Version/4.0", "")

internal suspend fun acceptLinkedInExport(context: Context, accountId: String, userAgent: String, connectedOnly: Boolean = false) =
    LinkedInDeferredExports.accept(context, accountId, userAgent, connectedOnly)

/** Record a request attempt before clicking. An ambiguous result cannot repeat after reopening. */
internal suspend fun claimLinkedInArchiveRequest(context: Context, accountId: String, requestKey: String): Boolean {
    if (accountId.isBlank() || requestKey.isBlank()) return false
    if (!withContext(Dispatchers.Main.immediate) { hasLinkedInBrowserSession() }) return false
    return requestClaims.withLock {
        withContext(Dispatchers.IO) {
            val storage = context.getSharedPreferences("linkedin_export_requests", Context.MODE_PRIVATE)
            val key = linkedInArchiveKey(accountId + "\n" + requestKey)
            if (storage.contains(key)) false else storage.edit().putBoolean(key, true).commit()
        }
    }
}

internal object LinkedInDeferredExports {
    private val lock = Mutex()
    private val lastCheck = mutableMapOf<String, Long>()
    private var openSetups = 0

    fun setupOpened() { openSetups++ }
    fun setupClosed() { openSetups-- }

    @Serializable
    private data class ExportPickup(val accountId: String, val waiting: Boolean, val completed: Boolean = false)

    private fun bindings(context: Context) =
        context.getSharedPreferences("linkedin_export_sessions", Context.MODE_PRIVATE)

    suspend fun forget(context: Context, accountId: String) = lock.withLock {
        withContext(Dispatchers.IO) { bindings(context).edit().remove(linkedInArchiveKey(accountId)).commit() }
        lastCheck.remove(accountId)
    }

    suspend fun accept(context: Context, accountId: String, userAgent: String, connectedOnly: Boolean) = lock.withLock {
        check(accountId.isNotBlank())
        val cookies = withContext(Dispatchers.Main.immediate) { CookieManager.getInstance().getCookie(linkedin.url) }
            ?: error("LinkedIn needs you to sign in")
        val session = linkedInSession(cookies)
            ?: error("LinkedIn needs you to sign in")
        check(verifyLinkedInExportProfile(accountId, cookies, userAgent)) { "Sign in with the LinkedIn account connected to Mux" }
        val storage = bindings(context)
        val key = linkedInArchiveKey(accountId)
        val previous = storage.getString(key, null)
        // One cookie session must never retrieve archives for two local account owners.
        check(storage.all.none { (owner, value) -> owner != key && value == session })
        withContext(Dispatchers.IO) { check(storage.edit().putString(key, session).commit()) }
        try {
            AndroidCore.call("directory.accept_export", buildJsonObject {
                put("account_id", accountId)
                if (connectedOnly) put("connected_only", true)
            })
            lastCheck.remove(accountId)
        } catch (failure: Exception) {
            storage.edit().putString(key, previous).apply()
            throw failure
        }
    }

    suspend fun scan(context: Context, onlyAccount: String? = null): Boolean {
        if (onlyAccount != null) lock.lock()
        else if (!lock.tryLock()) return false
        try {
            if (withContext(Dispatchers.Main.immediate) { openSetups != 0 }) return false
            var checked = false
            val result = AndroidCore.call("directory.linkedin_export_pickups", buildJsonObject {})
            val waiting = MostJson.decodeFromJsonElement(
                kotlinx.serialization.builtins.ListSerializer(ExportPickup.serializer()), result,
            )
            lastCheck.keys.retainAll(waiting.mapTo(mutableSetOf()) { it.accountId })
            for (owner in waiting) {
                if (onlyAccount != null && owner.accountId != onlyAccount) continue
                val now = SystemClock.elapsedRealtime()
                if (onlyAccount == null && lastCheck[owner.accountId]?.let { now - it < 120_000L } == true) continue
                lastCheck[owner.accountId] = now
                checked = checkAccount(context.applicationContext, owner) || checked
            }
            return checked
        } catch (failure: Exception) {
            if (failure is CancellationException || onlyAccount != null) throw failure
            return false
        } finally {
            lock.unlock()
        }
    }

    private suspend fun checkAccount(context: Context, owner: ExportPickup): Boolean {
        val accountId = owner.accountId
        val session = bindings(context).getString(linkedInArchiveKey(accountId), null)
        if (!owner.waiting && session == null) return false
        val result = if (session == null) LinkedInDownloadCheck.SignIn else withContext(Dispatchers.Main.immediate) {
            if (currentLinkedInSession() != session) LinkedInDownloadCheck.SignIn
            else probeLinkedInArchive(context, accountId, session, owner.waiting, owner.completed) { partial ->
                if (partial) setExportState(accountId, "waiting")
                setExportState(accountId, "reading", detail = "reading")
            }
        }
        when (result) {
            LinkedInDownloadCheck.Waiting -> Unit
            LinkedInDownloadCheck.Pending -> if (!owner.completed) setExportState(accountId, "waiting") else Unit
            LinkedInDownloadCheck.SignIn -> setExportState(accountId, "sign_in")
            is LinkedInDownloadCheck.Failure -> setExportState(accountId, "error", detail = result.issue)
            is LinkedInDownloadCheck.Imported -> {
                if (!result.partial) setExportState(accountId, "complete", result.archiveKey)
            }
        }
        return true
    }

    private suspend fun setExportState(accountId: String, state: String, archiveKey: String? = null, detail: String = "") {
        AndroidCore.call("directory.set_export_state", buildJsonObject {
            put("account_id", accountId)
            put("state", state)
            archiveKey?.let { put("archive_key", it) }
            if (detail.isNotEmpty()) put("detail", detail)
        })
    }
}

private sealed interface LinkedInDownloadCheck {
    data object Waiting : LinkedInDownloadCheck
    data object Pending : LinkedInDownloadCheck
    data object SignIn : LinkedInDownloadCheck
    data class Failure(val issue: String) : LinkedInDownloadCheck
    data class Imported(val archiveKey: String, val partial: Boolean) : LinkedInDownloadCheck
}

private data class LinkedInDownloadResponse(val url: String, val agent: String, val issue: String? = null)


internal suspend fun importLinkedInReadyInBrowser(
    context: Context, accountId: String, web: WebView, page: PageSnapshot,
    downloads: Channel<ArchiveDownloadSignal>, manual: Boolean, onStatus: (String) -> Unit,
    reimport: Boolean = false,
) {
    val ready = linkedInArchiveAction(page, Instant.now()) as? LinkedInArchiveAction.Ready
        ?: throw ReadyArchiveFailure("page")
    val key = ready.archiveKey ?: throw ReadyArchiveFailure("page")
    try {
        acceptLinkedInExport(context, accountId, web.settings.userAgentString, connectedOnly = true)
    } catch (failure: CancellationException) {
        throw failure
    } catch (_: Exception) {
        throw ReadyArchiveFailure("account")
    }
    val session = currentLinkedInSession() ?: throw ReadyArchiveFailure("sign_in")
    if (!reimport && linkedInArchiveImported(accountId, key)) return
    observeProviderArchive(accountId, key, "ready", ready.requestTime)
    if (currentLinkedInSession() != session) throw ReadyArchiveFailure("sign_in")
    onStatus(if (manual) "Waiting for the LinkedIn file…" else "Starting the LinkedIn download…")
    val download = withTimeoutOrNull(PROBE_TIMEOUT_MS) {
        if (!manual) {
            if (web.linkedInPage() != page ||
                web.evaluateLinkedIn(linkedInExactPageClickScript(page, ready.control, allowSubmit = false)) != "true") {
                throw ReadyArchiveFailure("page")
            }
            android.util.Log.i("MuxProviderExport", "linkedin assisted download control clicked")
        }
        downloads.receive()
    } ?: throw ReadyArchiveFailure("link_timeout")
    download.issue?.let { throw ReadyArchiveFailure(it) }
    val url = verifiedLinkedInDownloadUrl(download.url, page.url) ?: throw ReadyArchiveFailure("link_origin")
    val cookies = CookieManager.getInstance().getCookie(url.toString())
    if (linkedInSession(cookies) != session || cookies == null) throw ReadyArchiveFailure("sign_in")
    onStatus("Reading the LinkedIn archive…")
    if (ready.partial) setProviderExportPhase(accountId, "waiting")
    setProviderExportPhase(accountId, "reading", detail = "reading", key = key)
    downloadLinkedInArchive(context, accountId, key, url, cookies, download.userAgent, ready.partial, reimport = reimport)
    if (!ready.partial) setProviderExportPhase(accountId, "complete", key = key)
}

@SuppressLint("SetJavaScriptEnabled")
private suspend fun probeLinkedInArchive(
    context: Context, accountId: String, expectedSession: String, waiting: Boolean, completed: Boolean,
    onDownload: suspend (Boolean) -> Unit,
): LinkedInDownloadCheck {
    var pageFailed = false
    var transportFailed = false
    var downloadDestinationRejected = false
    val response = Channel<LinkedInDownloadResponse>(1)
    val web = WebView(context)
    try {
        web.settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true
            allowContentAccess = false
            allowFileAccess = false
            mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
            userAgentString = linkedInDesktopUserAgent(userAgentString)
        }
        // Give the unattached WebView a desktop-sized viewport so responsive settings can render.
        web.layout(0, 0, 1280, 900)
        web.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean =
                (request.isForMainFrame && !policy.allows(request.url.toString())).also { blocked ->
                    if (blocked) downloadDestinationRejected = true
                }

            override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
                if (request.isForMainFrame) {
                    pageFailed = true
                    transportFailed = true
                }
            }

            override fun onReceivedHttpError(view: WebView, request: WebResourceRequest, error: WebResourceResponse) {
                if (request.isForMainFrame) {
                    pageFailed = true
                    transportFailed = error.statusCode >= 500
                } else if (request.method == "GET") {
                    linkedInArchiveHttpIssue(request.url.toString(), error.statusCode)?.let {
                        response.trySend(LinkedInDownloadResponse("", "", it))
                    }
                }
            }
        }
        web.loadUrl(linkedin.url)
        var terminal: LinkedInDownloadCheck = if (waiting) LinkedInDownloadCheck.Failure("page") else LinkedInDownloadCheck.Waiting
        val candidate = withTimeoutOrNull(PROBE_TIMEOUT_MS) {
            var ready: Pair<PageSnapshot, LinkedInArchiveAction.Ready>? = null
            while (ready == null) {
                delay(PROBE_INTERVAL_MS)
                if (currentLinkedInSession() != expectedSession || isLinkedInSignIn(web.url.orEmpty())) {
                    terminal = LinkedInDownloadCheck.SignIn
                    break
                }
                if (pageFailed) {
                    if (transportFailed) terminal = LinkedInDownloadCheck.Failure("download")
                    break
                }
                val readablePage = web.linkedInPage() ?: continue
                when (val state = linkedInArchiveAction(readablePage, Instant.now())) {
                    LinkedInArchiveAction.Unverified -> Unit
                    LinkedInArchiveAction.Pending -> {
                        terminal = LinkedInDownloadCheck.Pending
                        break
                    }
                    is LinkedInArchiveAction.RequestNew -> {
                        state.archiveKey?.let { observeProviderArchive(accountId, it, "unavailable", state.requestTime) }
                        if (waiting) terminal = LinkedInDownloadCheck.Failure("expired")
                        break
                    }
                    is LinkedInArchiveAction.Ready -> ready = readablePage to state
                }
            }
            ready
        } ?: return terminal
        val (page, ready) = candidate
        if (completed && ready.partial) return LinkedInDownloadCheck.Waiting
        val archiveKey = ready.archiveKey ?: return LinkedInDownloadCheck.Failure("page")
        if (linkedInArchiveImported(accountId, archiveKey)) return LinkedInDownloadCheck.Imported(archiveKey, ready.partial)
        if (currentLinkedInSession() != expectedSession) return LinkedInDownloadCheck.SignIn
        web.setDownloadListener { url, userAgent, _, _, _ ->
            if (url != null && userAgent != null) response.trySend(LinkedInDownloadResponse(url, userAgent))
        }
        val clicked = web.evaluateLinkedIn(
            linkedInExactPageClickScript(page, ready.control, allowSubmit = false),
        ) == "true"
        if (!clicked) return LinkedInDownloadCheck.Failure("page")
        android.util.Log.i("MuxProviderExport", "linkedin ready download selected")
        val download = withTimeoutOrNull(PROBE_TIMEOUT_MS) { response.receive() }
            ?: return LinkedInDownloadCheck.Failure(if (downloadDestinationRejected) "link_origin" else "link_timeout")
        download.issue?.let { return LinkedInDownloadCheck.Failure(it) }
        android.util.Log.i("MuxProviderExport", "linkedin browser reported download")
        val url = verifiedLinkedInDownloadUrl(download.url, page.url) ?: return LinkedInDownloadCheck.Failure("link_origin")
        val cookies = CookieManager.getInstance().getCookie(url.toString())
        if (cookies == null || linkedInSession(cookies) != expectedSession) return LinkedInDownloadCheck.SignIn
        observeProviderArchive(accountId, archiveKey, "ready", ready.requestTime)
        onDownload(ready.partial)
        downloadLinkedInArchive(context, accountId, archiveKey, url, cookies, download.agent, ready.partial)
        return LinkedInDownloadCheck.Imported(archiveKey, ready.partial)
    } catch (failure: ReadyArchiveFailure) {
        if (failure.issue == "sign_in") return LinkedInDownloadCheck.SignIn
        return LinkedInDownloadCheck.Failure(failure.issue)
    } catch (failure: Exception) {
        if (failure is CancellationException) throw failure
        return LinkedInDownloadCheck.Failure("archive")
    } finally {
        response.close()
        web.stopLoading()
        web.destroy()
    }
}

private suspend fun WebView.linkedInPage(): PageSnapshot? {
    if (!policy.acceptsSetup(url.orEmpty())) return null
    return decodeAccountExportPage(evaluateLinkedIn(ExportBrowser.snapshotScript(policy)))
}

private suspend fun WebView.evaluateLinkedIn(script: String): String = suspendCancellableCoroutine { continuation ->
    evaluateJavascript(script) { result ->
        if (continuation.isActive) continuation.resume(result.orEmpty())
    }
}
