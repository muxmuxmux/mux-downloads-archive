package io.most.shared

import android.annotation.SuppressLint
import android.net.Uri
import android.view.ViewGroup
import android.webkit.CookieManager
import android.webkit.JavascriptInterface
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Surface
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.webkit.ProfileStore
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.webkit.UserAgentMetadata
import androidx.webkit.WebSettingsCompat
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import java.util.concurrent.ConcurrentHashMap

internal actual fun preferredMessengerBrowserFlow(loginId: String, flows: List<LoginFlow>): String? =
    preferredMessengerBrowserFlow(loginId, flows) { url ->
        runCatching { CookieManager.getInstance().getCookie(url) }.getOrNull()
    }

/**
 * Runs a bridgev2 cookies step (login-and-health.md) in a web view. Field values come from cookies,
 * local storage, the page's request headers and bodies, and the step's extract_js promise. The step
 * is submitted when every required field has a value and the URL matches wait_for_url_pattern, or
 * by hand once every required field is present.
 */
@Composable
actual fun CookieLoginView(params: CookiesParams, submitting: Boolean, failure: CookieFailure?,
    onCookies: (Map<String, String>) -> Unit, onCancel: () -> Unit, onRetry: () -> Unit, onFallback: () -> Unit) {
    // A new step (for example a reCAPTCHA after the password) gets a fresh web view and collector.
    key(params) {
        val collector = remember { CookieCollector(params) }
        DisposableEffect(collector) { onDispose { collector.dispose() } }
        // A failed submit leaves the step on screen; the values can be confirmed again.
        LaunchedEffect(submitting) { if (!submitting) collector.submitEnded() }
        // While a failure is shown, the step does not ask again by itself (login-and-health.md "Login errors").
        LaunchedEffect(failure) { collector.held = failure != null }
        if (params.hidden) {
            // A hidden step finishes a login in the background; it still asks before submitting.
            Column {
                Text("Finishing the login…", style = MaterialTheme.typography.bodySmall)
                CircularProgressIndicator(Modifier.padding(8.dp))
                AndroidView(modifier = Modifier.fillMaxWidth().height(1.dp), factory = { ctx -> collector.createWebView(ctx, onCookies) })
            }
            if (collector.asking) ConfirmAccountDialog(collector, params, onCookies)
        } else {
            CookieLoginWindow(collector, params, submitting, failure, onCookies, onCancel, onRetry, onFallback)
        }
    }
}

@Composable
private fun CookieLoginWindow(collector: CookieCollector, params: CookiesParams, submitting: Boolean, failure: CookieFailure?,
    onCookies: (Map<String, String>) -> Unit, onCancel: () -> Unit, onRetry: () -> Unit, onFallback: () -> Unit) {
    run {
        // The page gets the whole screen in its own window (login-and-health.md "The login browser"):
        // full width, edge to edge inside the system bars and the keyboard, no scrolling parent, and
        // it keeps its page across rotation because the activity handles configuration changes.
        Dialog(
            onDismissRequest = onCancel,
            properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false,
                dismissOnBackPress = false, dismissOnClickOutside = false),
        ) {
            BackHandler { if (!collector.goBack()) onCancel() }
            Surface(Modifier.fillMaxSize()) {
                Column(Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing)) {
                    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth().padding(horizontal = 4.dp)) {
                        TextButton(onClick = onCancel) { Text("Cancel") }
                        Text(collector.currentUrl.ifBlank { "Loading…" }, style = MaterialTheme.typography.labelSmall,
                            maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                        TextButton(onClick = { collector.reload() }) { Text("Reload") }
                        if (params.userAgent.isNotBlank()) {
                            TextButton(onClick = { collector.switchSite() }) { Text(if (collector.desktop) "Phone site" else "Desktop site") }
                        }
                    }
                    // A failed submit is shown here, not on the login screen this window covers.
                    failure?.let { f ->
                        CookieFailureBlock(f, params.networkLabel, submitting,
                            onRetry = { onRetry(); collector.retry() }, onFallback = onFallback)
                    }
                    Column(Modifier.padding(horizontal = 12.dp)) {
                        val instruction = when {
                            collector.otherMessengerAccount() -> "This site shows a different account. Switch to the Messenger account you’re reconnecting."
                            params.messengerReconnect != null -> "Continue on the provider page. If you’re already signed in here, confirm the linked account when it’s ready."
                            else -> "Log in below. mux reads only the login values the network's bridge needs, and asks you before it uses them."
                        }
                        Text(instruction, style = MaterialTheme.typography.bodySmall)
                        loginStepWarning(params.networkId, "cookies")?.let {
                            Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
                        }
                        collector.error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
                        if (collector.appPage) {
                            Text("The site offered its phone app, so mux opened its web version as a desktop site.",
                                style = MaterialTheme.typography.bodySmall)
                        }
                        if (collector.googleBlocked) {
                            Text(CookieCollector.GOOGLE_BLOCKED_HINT, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
                        }
                    }
                    AndroidView(modifier = Modifier.fillMaxWidth().weight(1f), factory = { ctx -> collector.createWebView(ctx, onCookies) })
                    val required = params.fields.filter { it.required }
                    val have = required.count { !collector.values[it.id].isNullOrEmpty() }
                    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 4.dp)) {
                        Column(Modifier.weight(1f)) {
                            if (required.isNotEmpty()) Text("Found $have of ${required.size} required login values.", style = MaterialTheme.typography.bodySmall)
                            // A network's phone site may never send some values (LinkedIn's sign-in
                            // headers come from its desktop web app), so Continue would stay off.
                            if (params.userAgent.isNotBlank() && !collector.desktop && have < required.size) {
                                Text("The phone site may not give every login value. If Continue stays off after you sign in, switch to the desktop site.",
                                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
                            }
                        }
                        // By hand it can be confirmed again, for example after the network rejected a first try.
                        Button(enabled = collector.canConfirm() && !submitting && !collector.asking, onClick = { collector.ask(byHand = true) }) {
                            Text("Continue")
                        }
                    }
                }
            }
            if (collector.asking) ConfirmAccountDialog(collector, params, onCookies)
        }
    }
}

/**
 * A cookie step's failed submit in the login browser (login-and-health.md "Login errors"): what the
 * network said, Try again, and the network's other way to sign in when it has one.
 */
@Composable
private fun CookieFailureBlock(f: CookieFailure, networkLabel: String, submitting: Boolean, onRetry: () -> Unit, onFallback: () -> Unit) {
    var open by remember(f) { mutableStateOf(false) }
    androidx.compose.material3.Card(
        colors = androidx.compose.material3.CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.errorContainer),
        modifier = Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 4.dp),
    ) {
        Column(Modifier.padding(12.dp)) {
            androidx.compose.foundation.text.selection.SelectionContainer {
                Text(cookieFailureMessage(networkLabel, f.problem), color = MaterialTheme.colorScheme.onErrorContainer)
            }
            if (open && f.problem.details.isNotBlank()) {
                androidx.compose.foundation.text.selection.SelectionContainer {
                    Text(f.problem.details, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onErrorContainer,
                        modifier = Modifier.padding(top = 6.dp))
                }
            }
            Row(verticalAlignment = Alignment.CenterVertically) {
                Button(enabled = !submitting, onClick = onRetry) { Text("Try again") }
                if (f.fallbackName.isNotBlank()) {
                    TextButton(enabled = !submitting, onClick = onFallback, modifier = Modifier.padding(start = 8.dp)) {
                        Text(fallbackButtonLabel(f.fallbackName))
                    }
                }
                if (f.problem.details.isNotBlank() && f.problem.details != f.problem.message) {
                    TextButton(onClick = { open = !open }) { Text(if (open) "Hide details" else "Details") }
                }
            }
        }
    }
}

/**
 * The confirmation every cookie step ends with (login-and-health.md "Confirming the account"): which
 * account was found, a choice when several are signed in, and Confirm or Cancel. Nothing is
 * submitted without Confirm. The accounts are shown here only, never logged or sent to the core.
 */
@Composable
private fun ConfirmAccountDialog(collector: CookieCollector, params: CookiesParams, onCookies: (Map<String, String>) -> Unit) {
    val found = collector.accounts
    var chosen by remember(found) { mutableStateOf(found?.let { preselectedAccount(it, params.accountPicker) }) }
    val network = params.networkLabel.ifBlank { "this network" }
    AlertDialog(
        onDismissRequest = { collector.decline() },
        title = { Text(if (params.messengerReconnect != null) "Reconnect Messenger?" else "Use this $network account?") },
        text = {
            Column {
                val reconnect = params.messengerReconnect
                when {
                    reconnect != null -> Text(reconnect.name.takeIf { it.isNotBlank() }?.let { "Reconnect $it using the sign-in on this site." }
                        ?: "Reconnect the linked account using the sign-in on this site.")
                    collector.probing -> Row(verticalAlignment = Alignment.CenterVertically) {
                        CircularProgressIndicator(Modifier.size(18.dp).padding(end = 8.dp))
                        Text("Checking which account is signed in…")
                    }
                    found != null && found.accounts.size > 1 -> {
                        Text("Several accounts are signed in here. Pick the one mux should use.")
                        for (acct in found.accounts) {
                            Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth().clickable { chosen = acct }) {
                                RadioButton(selected = chosen == acct, onClick = { chosen = acct })
                                Text(acct.label)
                            }
                        }
                    }
                    found != null && found.accounts.size == 1 -> Text("Signed in as ${found.accounts[0].label}.")
                    else -> Text("mux couldn't tell which account this is. Check that the page shows the account you mean.")
                }
                val choice = accountChoice(params.accountPicker, chosen)
                if (choice is AccountChoice.SwitchTo) {
                    Text("$network in mux can use only the first account signed in here. Confirm signs this login browser out, " +
                        "and you sign in again to only ${chosen?.label ?: "that account"}.",
                        style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 8.dp))
                }
            }
        },
        confirmButton = {
            Button(enabled = !collector.probing && collector.canConfirm(), onClick = {
                when (val choice = accountChoice(params.accountPicker, chosen)) {
                    AccountChoice.Submit -> collector.confirm(onCookies)
                    is AccountChoice.SwitchTo -> collector.switchAccount(choice.url)
                }
            }) { Text("Confirm") }
        },
        dismissButton = { TextButton(onClick = { collector.decline() }) { Text("Cancel") } },
    )
}

private class CookieCollector(val params: CookiesParams) {
    /** Every value found so far, by field id. Only touched on the main thread. */
    val values = mutableStateMapOf<String, String>()
    var error by mutableStateOf<String?>(null)
    /** Set when Google refuses to sign in inside the web view ("disallowed_useragent"). */
    var googleBlocked by mutableStateOf(false)
    var submitted by mutableStateOf(false)
    /** The confirmation sheet is open. */
    var asking by mutableStateOf(false)
        private set
    /** The account probe is running. */
    var probing by mutableStateOf(false)
        private set
    /** What the probe found, or null before it ran or when the network has none. */
    var accounts by mutableStateOf<DetectedAccounts?>(null)
        private set
    private val gate = CookieConfirmGate()
    /** A failed submit is shown: the step asks again only by hand or after Try again. */
    var held by mutableStateOf(false)
    private var probeRun = 0
    /** The step's cookie store: its own web view profile when the network asks for one. */
    private var cookieStore: CookieManager = CookieManager.getInstance()
    private var isolated = false
    private var messengerDocumentUrl by mutableStateOf<String?>(null)
    private var messengerPageCheck = 0
    /** The page's address, shown above the web view. Set on the main thread. */
    var currentUrl by mutableStateOf("")
        private set
    /** Whether the step's own user agent (a desktop one) is in use rather than the web view's. */
    var desktop by mutableStateOf(params.userAgent.isNotBlank())
        private set
    /** The network's phone-app page was shown; the step reloads its web client as a desktop site. */
    var appPage by mutableStateOf(false)
        private set
    /** Whether the current page is one of the step's desktop pages (DesktopPages). */
    private var desktopPage = false
    private var webView: WebView? = null
    private var defaultClientHints: UserAgentMetadata? = null

    /** Applies the step's user agent and its client hints, or the web view's own. */
    private fun applyUserAgent(view: WebView) {
        val metadata = WebViewFeature.isFeatureSupported(WebViewFeature.USER_AGENT_METADATA)
        if (metadata && defaultClientHints == null) defaultClientHints = WebSettingsCompat.getUserAgentMetadata(view.settings)
        val desktopAgent = if (desktopPage) params.desktop?.userAgent.orEmpty() else if (desktop) params.userAgent else ""
        if (desktopAgent.isNotBlank()) {
            view.settings.userAgentString = desktopAgent
            if (metadata) desktopClientHints(desktopAgent)?.let { WebSettingsCompat.setUserAgentMetadata(view.settings, it) }
        } else {
            view.settings.userAgentString = null // the web view's own
            if (metadata) defaultClientHints?.let { WebSettingsCompat.setUserAgentMetadata(view.settings, it) }
        }
    }

    fun reload() {
        val view = webView ?: return
        if (currentUrl.isBlank() || currentUrl == "about:blank") view.loadUrl(params.url) else view.reload()
    }

    /** Switches between the desktop and the phone site and starts the page again. */
    fun switchSite() {
        val view = webView ?: return
        desktop = !desktop
        // Browser headers seen so far belong to the other user agent.
        captured.clear()
        values.clear()
        applyUserAgent(view)
        view.loadUrl(params.url)
    }

    /** Values from requests and extract_js, which arrive on background threads. */
    private val captured = ConcurrentHashMap<String, String>()

    /**
     * For fields read from a request's Cookie header: the latest matching request URL. The web view
     * never shows that header to the app, so the value is read from the cookie store for this URL,
     * fresh on every refresh, and so holds the cookies set by signing in (login-and-health.md).
     */
    private val cookieHeaderUrls = ConcurrentHashMap<String, String>()

    private fun isCookieHeader(src: CookieSource) = src.type == "request_header" && src.name.equals("Cookie", ignoreCase = true)

    /** Records a request URL for a Cookie-header field; true when the field saw its first one. */
    private fun noteCookieRequest(field: CookieField, src: CookieSource, url: String): Boolean =
        isCookieHeader(src) && urlMatches(src.requestUrlRegex, url) && cookieHeaderUrls.put(field.id, url) == null

    // A User-Agent field is the current page's user agent, read in refresh; never a request's seen
    // earlier, which on a step with desktop pages would be the phone sign-in page's (login-and-health.md).
    private val requestSources = params.fields.flatMap { f ->
        f.sources.filter { (it.type == "request_header" && !isUserAgentHeader(it)) || it.type == "request_body" }.map { f to it }
    }
    private val requestRegexes = requestSources.map { it.second.requestUrlRegex }.distinct()

    fun complete() = params.fields.filter { it.required }.all { !values[it.id].isNullOrEmpty() }

    fun otherMessengerAccount(): Boolean {
        val target = params.messengerReconnect ?: return false
        val userId = values["c_user"] ?: return false
        return userId != target.userLoginId
    }

    fun canConfirm(): Boolean {
        if (!complete()) return false
        val target = params.messengerReconnect ?: return true
        val active = webView?.url
        return active != null && messengerDocumentUrl == active && values["c_user"] == target.userLoginId
    }

    /**
     * Opens the confirmation sheet and, where the network has one, runs its account probe. A cookie
     * step never submits without the user's Confirm (login-and-health.md "Confirming the account").
     */
    fun ask(byHand: Boolean = false) {
        if (!canConfirm() || asking) return
        if (byHand) gate.reopen() else if (!gate.shouldAsk(values.toMap(), true, true)) return
        asking = true
        accounts = null
        val probe = params.accountPicker?.probe.orEmpty()
        val view = webView
        if (probe.isBlank() || view == null) return
        probing = true
        val run = ++probeRun
        view.evaluateJavascript(
            "(function(){try{Promise.resolve(($probe)).then(function(r){window.$BRIDGE.onAccounts(JSON.stringify(r||{}));}," +
                "function(){window.$BRIDGE.onAccounts('{}');});}catch(e){window.$BRIDGE.onAccounts('{}');}})()", null)
        view.postDelayed({ if (run == probeRun && probing) probing = false }, 10_000)
    }

    /** What the account probe reported. */
    fun probed(json: String) {
        accounts = runCatching { MostJson.decodeFromString(DetectedAccounts.serializer(), json) }.getOrNull() ?: DetectedAccounts()
        probing = false
    }

    /** Confirm: the values go to the network, once. */
    fun confirm(onCookies: (Map<String, String>) -> Unit) {
        if (!canConfirm()) return
        if (params.messengerReconnect != null && params.fields.any { field ->
                field.required && field.sources.singleOrNull { it.type == "cookie" }?.let(::cookieFieldValue) != values[field.id]
            }) {
            decline()
            webView?.let { refresh(it, onCookies) }
            return
        }
        gate.confirm()
        asking = false
        submitted = true
        onCookies(values.toMap() + (COOKIE_NAMES_FIELD to cookieNames()))
    }

    /**
     * The names, never the values, of the cookies this step's store holds for each of its cookie
     * domains and the page's host; the core logs them and drops them (login-and-health.md).
     */
    private fun cookieNames(): String {
        val domains = params.fields.flatMap { f -> f.sources.filter { it.type == "cookie" } }
            .map { it.cookieDomain.ifBlank { Uri.parse(params.url).host.orEmpty() }.trimStart('.') }
            .plus(Uri.parse(currentUrl).host.orEmpty())
            .filter { it.isNotBlank() }.distinct()
        return cookieNamesSummary(domains.map { it to runCatching { cookieStore.getCookie("https://$it/") }.getOrNull() })
    }

    /** Try again after a failed submit: load the page again and ask once every value is there. */
    fun retry() {
        held = false
        submitted = false
        gate.reopen()
        reload()
    }

    /** Cancel: the sheet closes, the page stays; these same values are not asked about again. */
    fun decline() {
        gate.decline(values.toMap())
        asking = false
        probing = false
        probeRun++
    }

    /** The submit finished without leaving the step: the values may be confirmed again. */
    fun submitEnded() {
        if (submitted) {
            submitted = false
            gate.reopen()
        }
    }

    /** Signs the login browser in to only the account the user picked (AccountChoice.SwitchTo). */
    fun switchAccount(url: String) {
        asking = false
        probing = false
        probeRun++
        values.clear()
        captured.clear()
        cookieHeaderUrls.clear()
        gate.reopen()
        val view = webView ?: return
        desktopPage = false
        applyUserAgent(view)
        view.loadUrl(url)
    }

    /** The web view's Back: true when it went back a page. */
    fun goBack(): Boolean {
        val view = webView ?: return false
        if (!view.canGoBack()) return false
        view.goBack()
        return true
    }

    /** An isolated step leaves no session behind in its profile. */
    fun dispose() {
        if (isolated) {
            cookieStore.removeAllCookies(null)
            cookieStore.flush()
        }
    }

    private fun accept(field: CookieField, value: String?): Boolean {
        if (value.isNullOrEmpty()) return false
        if (field.pattern.isNotBlank() && runCatching { !Regex(field.pattern).containsMatchIn(value) }.getOrDefault(false)) return false
        return true
    }

    @SuppressLint("SetJavaScriptEnabled", "JavascriptInterface")
    fun createWebView(ctx: android.content.Context, onCookies: (Map<String, String>) -> Unit): WebView {
        val view = WebView(ctx)
        // A network that asks for it gets its own web view profile, so the sign-ins of other steps
        // and of the user's other in-app browsers are not in this one (login-and-health.md).
        if (params.accountPicker?.isolated == true && WebViewFeature.isFeatureSupported(WebViewFeature.MULTI_PROFILE)) {
            val name = "most-login-" + params.networkId.ifBlank { "isolated" }
            val profile = ProfileStore.getInstance().getOrCreateProfile(name)
            WebViewCompat.setProfile(view, name)
            cookieStore = profile.cookieManager
            isolated = true
            // Every attempt starts signed out.
            cookieStore.removeAllCookies(null)
        }
        val cookies = cookieStore
        cookies.setAcceptCookie(true)
        for (c in params.initialCookies.takeIf { params.messengerReconnect == null }.orEmpty()) {
            val domain = c.domain.ifBlank { Uri.parse(params.url).host.orEmpty() }
            val path = c.path.ifBlank { "/" }
            val attrs = buildString {
                append(c.name).append('=').append(c.value)
                if (c.domain.isNotBlank()) append("; Domain=").append(c.domain)
                append("; Path=").append(path)
                if (c.secure) append("; Secure")
                if (c.httpOnly) append("; HttpOnly")
            }
            cookies.setCookie("https://" + domain.trimStart('.') + path, attrs)
        }
        cookies.flush()
        return view.apply {
            // AndroidView leaves a view's layout params at wrap-content, and a wrap-content WebView
            // lays pages out with a zero viewport height: 100vh and 100dvh become 0, and a page
            // whose shell is sized by them, such as LinkedIn's sign-in page, shows nothing but its
            // background. The Compose modifier still decides the actual size.
            layoutParams = ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT)
            settings.javaScriptEnabled = true
            settings.domStorageEnabled = true
            // Bridges ask for a desktop user agent, so the page is laid out wide: fit it to the
            // screen and allow pinch zoom, or its buttons end up off screen.
            settings.useWideViewPort = true
            settings.loadWithOverviewMode = true
            settings.setSupportZoom(true)
            settings.builtInZoomControls = true
            settings.displayZoomControls = false
            applyUserAgent(this)
            // The X-Requested-With header names this app on every request, which no desktop
            // browser sends; send it nowhere.
            if (WebViewFeature.isFeatureSupported(WebViewFeature.REQUESTED_WITH_HEADER_ALLOW_LIST)) {
                WebSettingsCompat.setRequestedWithHeaderOriginAllowList(settings, emptySet())
            }
            webView = this
            cookies.setAcceptThirdPartyCookies(this, true)
            addJavascriptInterface(Bridge(this, onCookies), BRIDGE)
            val script = pageScript()
            val docStart = script != null && WebViewFeature.isFeatureSupported(WebViewFeature.DOCUMENT_START_SCRIPT)
            if (docStart) WebViewCompat.addDocumentStartJavaScript(this, script!!, setOf("*"))
            webViewClient = object : WebViewClient() {
                // App links (intent:, linkedin:, slack:) would replace the sign-in page with an error
                // page; the web view stays on the page instead (login-and-health.md).
                override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                    if (request.url.scheme?.lowercase() !in WEB_SCHEMES) return true
                    val pages = params.desktop ?: return false
                    if (!request.isForMainFrame || request.method != "GET") return false
                    val url = request.url.toString()
                    // A link to the app's store page leaves the web client: load it as a desktop site.
                    if (pages.isAppPage(url)) {
                        showAppPage(view, pages)
                        return true
                    }
                    // Only the network's desktop pages get the desktop user agent; sign-in pages keep
                    // the web view's own (login-and-health.md).
                    val want = pages.wants(url)
                    if (want == desktopPage) return false
                    desktopPage = want
                    applyUserAgent(view)
                    view.loadUrl(url)
                    return true
                }

                override fun onPageStarted(view: WebView, url: String, favicon: android.graphics.Bitmap?) {
                    if (params.messengerReconnect != null) {
                        messengerDocumentUrl = null
                        messengerPageCheck++
                        if (asking) decline()
                    }
                    currentUrl = url
                    // An error belongs to the page that reported it.
                    error = null
                }

                // Single-page navigations change the address without a new page.
                override fun doUpdateVisitedHistory(view: WebView, url: String, isReload: Boolean) {
                    val moved = currentUrl != url
                    currentUrl = url
                    if (moved && params.messengerReconnect != null) checkMessengerDocument(view, url, onCookies)
                }

                override fun onPageFinished(view: WebView, url: String) {
                    currentUrl = url
                    checkGoogleBlocked(view, url)
                    checkAppPage(view, url)
                    // Without document-start scripts, inject late; the page guard keeps it to one run.
                    if (script != null && !docStart) view.evaluateJavascript(script, null)
                    if (params.messengerReconnect != null) checkMessengerDocument(view, url, onCookies)
                    else refresh(view, onCookies)
                }

                override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? {
                    captureHeaders(request.url.toString(), request.requestHeaders.orEmpty())?.let { view.post { refresh(view, onCookies) } }
                    return null
                }
            }
            loadUrl(params.url)
        }
    }

    /**
     * Notes Google's refusal to sign in inside the web view, "disallowed_useragent" or "This browser
     * or app may not be secure" (its /signin/rejected page), so the step can suggest another sign-in.
     */
    private fun checkGoogleBlocked(view: WebView, url: String) {
        if (Uri.parse(url).host?.endsWith("google.com") != true) return
        if (isGoogleRejection(url)) {
            googleBlocked = true
            return
        }
        view.evaluateJavascript(
            "(function(){try{var t = document.body ? document.body.innerText : '';" +
                "return t.indexOf('disallowed_useragent') >= 0 || t.indexOf('browser or app may not be secure') >= 0;}catch(e){return false;}})()"
        ) { if (it == "true") googleBlocked = true }
    }

    /** Loads the network's web client as a desktop site in place of its phone-app page, once. */
    private fun showAppPage(view: WebView, pages: DesktopPages) {
        if (appPage && desktopPage) {
            error = "The page still offers the app instead of the web client. Go back and choose to paste from a desktop browser."
            return
        }
        appPage = true
        desktopPage = true
        applyUserAgent(view)
        view.loadUrl(pages.url)
    }

    /** Notes a page that offers the network's phone app instead of its web client (DesktopPages). */
    private fun checkAppPage(view: WebView, url: String) {
        val pages = params.desktop ?: return
        if (pages.appPagePattern.isBlank() || submitted) return
        view.evaluateJavascript(
            "(function(){try{return (document.body ? document.body.innerText : '') + ' ' + " +
                "Array.prototype.map.call(document.querySelectorAll('a[href]'), function(a){return a.href;}).join(' ');}catch(e){return '';}})()"
        ) { raw ->
            val text = runCatching { (MostJson.parseToJsonElement(raw ?: "null") as? JsonPrimitive)?.content }.getOrNull().orEmpty()
            if (pages.isAppPage(text) && !submitted && webView?.url == url) showAppPage(view, pages)
        }
    }

    /**
     * The bound route waits for the connector's signed-in URL and a page without a visible sign-in
     * or verification form. The provider's own page handles challenges.
     */
    private fun checkMessengerDocument(view: WebView, url: String, onCookies: (Map<String, String>) -> Unit) {
        messengerDocumentUrl = null
        if (asking) decline()
        val attempt = ++messengerPageCheck
        val page = Uri.parse(url)
        val host = Uri.parse(params.url).host
        val originOk = host in setOf("www.messenger.com", "www.facebook.com") &&
            page.scheme == "https" && page.encodedAuthority == host
        if (!originOk || params.waitForUrlPattern.isBlank() || !urlMatches(params.waitForUrlPattern, url)) {
            refresh(view, onCookies)
            return
        }
        view.evaluateJavascript("""
            (function(){
                if (!document.body || document.readyState === 'loading') return false;
                var fields = document.querySelectorAll('input[type=password],form[action*="/login"],form[action*="/checkpoint"],form[action*="/challenge"],form[action*="/consent"]');
                return !Array.from(fields).some(function(e) {
                    var r = e.getBoundingClientRect();
                    return r.width > 0 && r.height > 0 && getComputedStyle(e).visibility === 'visible';
                });
            })()
        """.trimIndent()) { ready ->
            if (attempt == messengerPageCheck && view.url == url) {
                if (ready == "true") messengerDocumentUrl = url
                refresh(view, onCookies)
            }
        }
    }

    private fun cookieFieldValue(src: CookieSource): String? {
        val domain = src.cookieDomain.ifBlank { Uri.parse(params.url).host.orEmpty() }.trimStart('.')
        if (params.messengerReconnect != null) {
            val site = Uri.parse(params.url).host?.removePrefix("www.")
            if (domain != site || domain !in setOf("messenger.com", "facebook.com")) return null
        }
        val all = cookieStore.getCookie("https://$domain/") ?: return null
        val raw = if (params.messengerReconnect != null) messengerCookieValue(all, src.name)
        else all.split(';').map { it.trim() }.firstOrNull { it.startsWith(src.name + "=") }?.substringAfter('=')
        return raw?.let(Uri::decode)
    }

    /** Request headers seen by the web view itself (navigations, subresources). */
    private fun captureHeaders(url: String, headers: Map<String, String>): Unit? {
        var found = false
        for ((field, src) in requestSources) {
            if (isCookieHeader(src)) {
                if (noteCookieRequest(field, src, url)) found = true
                continue
            }
            if (src.type != "request_header" || !urlMatches(src.requestUrlRegex, url)) continue
            val v = headers.entries.firstOrNull { it.key.equals(src.name, ignoreCase = true) }?.value
            if (accept(field, v) && captured.putIfAbsent(field.id, v!!) == null) found = true
        }
        return if (found) Unit else null
    }

    private fun urlMatches(regex: String, url: String) =
        regex.isBlank() || runCatching { Regex(regex).containsMatchIn(url) }.getOrDefault(false)

    /** Re-reads cookies and local storage, merges captured values and submits when ready. */
    fun refresh(view: WebView, onCookies: (Map<String, String>) -> Unit) {
        if (submitted) return
        val found = HashMap<String, String>(captured)
        val pendingStorage = mutableListOf<Pair<CookieField, String>>()
        for (field in params.fields) {
            if (found.containsKey(field.id)) continue
            for (src in field.sources) {
                when (src.type) {
                    "cookie" -> {
                        val v = cookieFieldValue(src)
                        if (accept(field, v)) found[field.id] = v!!
                    }
                    "local_storage" -> pendingStorage += field to src.name
                    "request_header" -> if (isCookieHeader(src)) {
                        val url = cookieHeaderUrls[field.id] ?: continue
                        val v = cookieStore.getCookie(url)
                        if (accept(field, v)) found[field.id] = v!!
                    } else if (src.name.equals("User-Agent", ignoreCase = true)) {
                        // The web view may not show its requests' User-Agent header; it is the user
                        // agent the page was loaded with (login-and-health.md).
                        val v = view.settings.userAgentString
                        if (accept(field, v)) found[field.id] = v!!
                    }
                }
                if (found.containsKey(field.id)) break
            }
        }
        fun finish() {
            if (params.messengerReconnect != null) values.keys.retainAll(found.keys)
            for ((k, v) in found) values[k] = v
            val urlOk = params.waitForUrlPattern.isBlank() || urlMatches(params.waitForUrlPattern, currentUrl)
            if (!held && gate.shouldAsk(values.toMap(), complete(), urlOk)) ask()
        }
        val storage = pendingStorage.filterNot { found.containsKey(it.first.id) }
        if (storage.isEmpty()) {
            finish(); return
        }
        var remaining = storage.size
        for ((field, key) in storage) {
            view.evaluateJavascript("(function(){try{return localStorage.getItem(${jsString(key)});}catch(e){return null;}})()") { raw ->
                // The result is JSON: a quoted string or null.
                val v = runCatching { (MostJson.parseToJsonElement(raw ?: "null") as? JsonPrimitive)?.takeIf { it.isString }?.content }.getOrNull()
                if (accept(field, v) && !found.containsKey(field.id)) found[field.id] = v!!
                remaining--
                if (remaining == 0) finish()
            }
        }
    }

    /** The JavaScript side: request capture for header/body sources and the step's extract_js. */
    private inner class Bridge(private val view: WebView, private val onCookies: (Map<String, String>) -> Unit) {
        @JavascriptInterface
        fun onRequest(url: String, headersJson: String, bodyJson: String) {
            val headers = parseFlat(headersJson)
            val body = parseFlat(bodyJson)
            var found = false
            for ((field, src) in requestSources) {
                if (isCookieHeader(src)) {
                    if (noteCookieRequest(field, src, url)) found = true
                    continue
                }
                if (!urlMatches(src.requestUrlRegex, url)) continue
                val v = when (src.type) {
                    "request_header" -> headers.entries.firstOrNull { it.key.equals(src.name, ignoreCase = true) }?.value
                    else -> body[src.name]
                }
                if (accept(field, v) && captured.putIfAbsent(field.id, v!!) == null) found = true
            }
            if (found) view.post { refresh(view, onCookies) }
        }

        @JavascriptInterface
        fun onExtract(resultJson: String) {
            val result = parseFlat(resultJson)
            var found = false
            for (field in params.fields) {
                val v = result[field.id]
                if (accept(field, v)) {
                    captured[field.id] = v!!
                    found = true
                }
            }
            if (found) view.post { refresh(view, onCookies) }
        }

        @JavascriptInterface
        fun onAccounts(json: String) {
            view.post { probed(json) }
        }

        @JavascriptInterface
        fun onExtractError(message: String) {
            view.post { error = "The login page reported an error: $message" }
        }
    }

    private fun parseFlat(json: String): Map<String, String> {
        val obj = runCatching { MostJson.parseToJsonElement(json) as? JsonObject }.getOrNull() ?: return emptyMap()
        return obj.mapNotNull { (k, v) ->
            when (v) {
                is JsonPrimitive -> if (v.isString) k to v.content else k to v.toString()
                else -> k to v.toString()
            }
        }.toMap()
    }

    /** The script injected into every page, or null when the step needs none. */
    fun pageScript(): String? {
        val wantRequests = requestRegexes.isNotEmpty()
        if (!wantRequests && params.extractJs.isBlank()) return null
        val regexes = JsonArray(requestRegexes.map { JsonPrimitive(it) }).toString()
        val requestHook = if (!wantRequests) "" else """
  var RX = $regexes;
  function want(u) {
    for (var i = 0; i < RX.length; i++) {
      if (!RX[i]) return true;
      try { if (new RegExp(RX[i]).test(u)) return true; } catch (e) { return true; }
    }
    return false;
  }
  function hdrs(h) {
    var o = {};
    try {
      if (!h) return o;
      if (typeof Headers !== 'undefined' && h instanceof Headers) h.forEach(function (v, k) { o[k.toLowerCase()] = v; });
      else if (Array.isArray(h)) h.forEach(function (p) { o[String(p[0]).toLowerCase()] = String(p[1]); });
      else for (var k in h) o[k.toLowerCase()] = String(h[k]);
    } catch (e) {}
    return o;
  }
  function body(b) {
    var o = {};
    try {
      if (b == null) return o;
      if (typeof b === 'string') {
        try {
          var j = JSON.parse(b);
          if (j && typeof j === 'object') { for (var k in j) o[k] = typeof j[k] === 'string' ? j[k] : JSON.stringify(j[k]); return o; }
        } catch (e) {}
        new URLSearchParams(b).forEach(function (v, k) { o[k] = v; });
      } else if (b instanceof URLSearchParams || (typeof FormData !== 'undefined' && b instanceof FormData)) {
        b.forEach(function (v, k) { if (typeof v === 'string') o[k] = v; });
      }
    } catch (e) {}
    return o;
  }
  function report(u, h, b) {
    try { u = new URL(u, location.href).href; if (want(u)) B.onRequest(u, JSON.stringify(h), JSON.stringify(b)); } catch (e) {}
  }
  var of = window.fetch;
  if (of) window.fetch = function (input, init) {
    try {
      var u = typeof input === 'string' ? input : (input && input.url) || String(input);
      var h = hdrs(input && input.headers), ih = hdrs(init && init.headers);
      for (var k in ih) h[k] = ih[k];
      report(u, h, body(init && init.body));
    } catch (e) {}
    return of.apply(this, arguments);
  };
  var X = XMLHttpRequest.prototype, xo = X.open, xh = X.setRequestHeader, xs = X.send;
  X.open = function (m, u) { this.__mostUrl = u; this.__mostH = {}; return xo.apply(this, arguments); };
  X.setRequestHeader = function (k, v) { try { this.__mostH[String(k).toLowerCase()] = String(v); } catch (e) {} return xh.apply(this, arguments); };
  X.send = function (b) { try { report(this.__mostUrl, this.__mostH || {}, body(b)); } catch (e) {} return xs.apply(this, arguments); };
"""
        // extract_js is an expression evaluating to a promise. It is pasted in, not eval'd, so a
        // page's Content-Security-Policy against eval does not stop it. The script is injected at
        // document start, before the page has a head or body, so extract_js runs once both exist
        // (login-and-health.md).
        val extract = if (params.extractJs.isBlank()) "" else """
  var extracted = false;
  function extract() {
    if (extracted || !document.head || !document.body) return;
    extracted = true;
    try {
      Promise.resolve((
${params.extractJs}
      )).then(function (r) { B.onExtract(JSON.stringify(r || {})); },
              function (e) { B.onExtractError(String((e && e.message) || e)); });
    } catch (e) { B.onExtractError(String((e && e.message) || e)); }
  }
  extract();
  if (!extracted) {
    document.addEventListener('DOMContentLoaded', extract);
    window.addEventListener('load', extract);
  }
"""
        return """
(function () {
  if (window.__mostLogin) return;
  window.__mostLogin = true;
  var B = window.$BRIDGE;
  if (!B) return;
$requestHook
$extract
})();
"""
    }

    companion object {
        const val BRIDGE = "MostLogin"
        const val GOOGLE_BLOCKED_HINT =
            "Google doesn't allow signing in from this embedded browser. Go back and use another way to sign in, " +
                "such as your email address, or for Google Chat, Paste from a desktop browser."
        val WEB_SCHEMES = setOf("http", "https", "about", "data", "blob", "javascript")
    }
}

/** Whether a Google page's address is its refusal to sign in inside an embedded browser. */
internal fun isGoogleRejection(url: String): Boolean =
    url.contains("disallowed_useragent") || url.contains("/signin/rejected")

/**
 * Client hints that match a desktop Chrome user agent: not mobile, its platform and its Chrome
 * version (login-and-health.md). Null for a mobile or non-Chrome user agent, which keeps the web
 * view's own hints.
 */
internal fun desktopClientHints(userAgent: String): UserAgentMetadata? {
    if (userAgent.contains("Mobile") || userAgent.contains("Android")) return null
    val major = Regex("Chrome/(\\d+)").find(userAgent)?.groupValues?.get(1) ?: return null
    val platform = when {
        userAgent.contains("Windows") -> "Windows"
        userAgent.contains("Macintosh") -> "macOS"
        userAgent.contains("CrOS") -> "Chrome OS"
        userAgent.contains("Linux") || userAgent.contains("X11") -> "Linux"
        else -> return null
    }
    fun brand(name: String, version: String) =
        UserAgentMetadata.BrandVersion.Builder().setBrand(name).setMajorVersion(version).setFullVersion("$version.0.0.0").build()
    return UserAgentMetadata.Builder()
        .setBrandVersionList(listOf(brand("Chromium", major), brand("Google Chrome", major), brand("Not-A.Brand", "99")))
        .setFullVersion("$major.0.0.0")
        .setPlatform(platform)
        .setPlatformVersion("")
        .setArchitecture("x86")
        .setModel("")
        .setMobile(false)
        .setBitness(64)
        .setWow64(false)
        .build()
}

private fun jsString(s: String) = JsonPrimitive(s).toString()
