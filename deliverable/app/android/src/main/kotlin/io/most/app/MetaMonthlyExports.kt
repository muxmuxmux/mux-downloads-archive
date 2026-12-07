package io.most.app

import android.annotation.SuppressLint
import android.content.Context
import android.content.MutableContextWrapper
import android.content.SharedPreferences
import android.view.View
import android.webkit.CookieManager
import android.webkit.RenderProcessGoneDetail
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
import java.security.MessageDigest
import java.time.Instant
import java.time.LocalDate
import java.time.format.DateTimeFormatter
import java.time.format.ResolverStyle
import java.util.Locale
import kotlin.coroutines.resume
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

private const val META_PROBE_TIME_MS = 40_000L
private const val META_POLL_INTERVAL_MS = 400L
private const val META_RECEIPT_GRACE_SECONDS = 30 * 60L

@Serializable
internal data class MetaRequestedExport(val requestedOn: String, val start: String?, val end: String)

@Serializable
internal data class MetaMonthlyAttempt(val end: String, val submittedOn: String, val submittedAt: Long) {
    fun acceptsReceipt(date: LocalDate?): Boolean = date?.toString() == submittedOn

    fun awaitingReceipt(now: Instant): Boolean = now.epochSecond - submittedAt in 0 until META_RECEIPT_GRACE_SECONDS
}

@Serializable
internal data class MetaMonthlySchedule(
    val network: String,
    val owner: String,
    val profileName: String,
    val providerProfile: String,
    val session: String,
    val allInformation: Boolean,
    val coveredThrough: String,
    val nextRequest: String,
    val attempt: MetaMonthlyAttempt? = null,
    val lastRequested: MetaRequestedExport? = null,
    val monthlyEnabled: Boolean = true,
    val importedReadyOperation: String? = null,
) {
    internal fun dueRange(today: LocalDate): MetaExportDateRange? {
        if (!monthlyEnabled || attempt != null || today.isBefore(LocalDate.parse(nextRequest))) return null
        val start = LocalDate.parse(coveredThrough).plusDays(1)
        val end = today.minusDays(1)
        return if (end.isBefore(start)) null else MetaExportDateRange(start, end)
    }

    fun confirm(attempt: MetaMonthlyAttempt): MetaMonthlySchedule = copy(
        coveredThrough = attempt.end,
        nextRequest = LocalDate.parse(attempt.submittedOn).plusMonths(1).toString(),
        attempt = null,
        importedReadyOperation = null,
        lastRequested = MetaRequestedExport(
            attempt.submittedOn, LocalDate.parse(coveredThrough).plusDays(1).toString(), attempt.end,
        ),
    )
}

internal data class MetaCoreExportStatus(val state: String, val issue: String, val archiveKey: String = "") {
    val hasConsent: Boolean get() = state in setOf("connected", "waiting", "complete")
    val canSubmit: Boolean get() = (state == "waiting" || state == "complete") && issue.isEmpty()
}

internal data class MetaSession(val profile: String, val session: String)

private fun metaDigest(value: String): String =
    MessageDigest.getInstance("SHA-256").digest(value.toByteArray(Charsets.UTF_8))
        .joinToString("") { "%02x".format(it) }

internal fun metaSession(guide: AccountExportGuide, cookies: String?): MetaSession? {
    val (profileKey, sessionKey) = when (guide) {
        AccountExportGuide.Facebook -> "c_user" to "xs"
        AccountExportGuide.Instagram -> "ds_user_id" to "sessionid"
        AccountExportGuide.LinkedIn -> return null
    }
    val fields = cookies?.split(';')?.map(String::trim) ?: return null
    fun get(key: String): String? = fields.mapNotNull { field ->
        field.takeIf { it.substringBefore('=') == key }?.substringAfter('=', "")?.takeIf(String::isNotEmpty)
    }.distinct().singleOrNull()
    val profile = get(profileKey)?.takeIf { it.all(Char::isDigit) } ?: return null
    val session = get(sessionKey) ?: return null
    return MetaSession(metaDigest("${guide.network}/profile\n$profile"), metaDigest("${guide.network}/session\n$profile\n$session"))
}

internal fun currentMetaSession(guide: AccountExportGuide): MetaSession? {
    if (guide == AccountExportGuide.LinkedIn) return null
    val manager = CookieManager.getInstance()
    val host = URI(guide.url).host.removePrefix("accountscenter.")
    val setup = metaSession(guide, manager.getCookie(guide.url))
    val provider = metaSession(guide, manager.getCookie("https://www.$host/"))
    if (setup != null && provider != null && setup.profile != provider.profile) return null
    return setup ?: provider
}

private val metaSpace = Regex("[\\s\\u00a0]+")
private fun String.metaLine() = replace(metaSpace, " ").trim()
private val metaReceiptDate = DateTimeFormatter.ofPattern("M/d/uu", Locale.US).withResolverStyle(ResolverStyle.STRICT)
private val metaReceiptLongDate = DateTimeFormatter.ofPattern("M/d/uuuu", Locale.US).withResolverStyle(ResolverStyle.STRICT)

internal fun parseMetaReceiptDate(date: String): LocalDate? =
    listOf(metaReceiptDate, metaReceiptLongDate).firstNotNullOfOrNull { formatter ->
        runCatching { LocalDate.parse(date, formatter) }.getOrNull()
    }

internal fun metaRequestedDate(guide: AccountExportGuide, accountName: String, page: PageSnapshot): LocalDate? {
    if (accountName.isBlank() || !exportPolicy(guide).acceptsSetup(page.url)) return null
    val lines = page.text.lineSequence().map { it.metaLine() }.filter(String::isNotEmpty).toList()
    val profile = "${accountName.metaLine()} (${guide.provider})"
    if (!lines.containsAll(listOf("Export your information", "Requested", "Your information is being prepared for export."))) {
        return null
    }
    val card = lines.indices.singleOrNull { lines[it] == profile } ?: return null
    if (lines.getOrNull(card + 2) != "Export to Device · Once · JSON") return null
    val date = lines.getOrNull(card + 3)?.takeIf { it.startsWith("Requested on ") }?.removePrefix("Requested on ")
        ?: return null
    return parseMetaReceiptDate(date)
}

private fun isMetaSignIn(guide: AccountExportGuide, url: String): Boolean =
    exportPolicy(guide).allows(url) && URI(url).path.orEmpty().trim('/').let { path ->
        path == "login.php" || path == "login" || path == "accounts/login" ||
            path.startsWith("login/") || path.startsWith("accounts/login/") ||
            path == "checkpoint" || path.startsWith("checkpoint/") || path.startsWith("challenge/")
    }

internal object MetaMonthlyExports {
    private val lock = Mutex()

    // All setup activity lifecycle callbacks and browser probes run on the main thread.
    private var openSetups = 0
    fun setupOpened() { openSetups++ }
    fun setupClosed() { if (openSetups > 0) openSetups-- }

    private fun preferences(context: Context) = context.getSharedPreferences("meta_monthly_exports", Context.MODE_PRIVATE)
    private fun decode(raw: String): MetaMonthlySchedule? =
        runCatching { MostJson.decodeFromString(MetaMonthlySchedule.serializer(), raw) }.getOrNull()

    private fun SharedPreferences.schedule(accountId: String): MetaMonthlySchedule? =
        getString(metaDigest(accountId), null)?.let(::decode)

    private fun SharedPreferences.schedules(): List<MetaMonthlySchedule> =
        all.values.filterIsInstance<String>().mapNotNull(::decode)

    private suspend fun SharedPreferences.removeSchedule(accountId: String) = withContext(Dispatchers.IO) {
        edit().remove(metaDigest(accountId)).commit()
    }

    private suspend fun SharedPreferences.save(schedule: MetaMonthlySchedule): Boolean = withContext(Dispatchers.IO) {
        edit().putString(metaDigest(schedule.owner), MostJson.encodeToString(MetaMonthlySchedule.serializer(), schedule)).commit()
    }

    fun hasSchedule(context: Context, accountId: String, guide: AccountExportGuide): Boolean =
        preferences(context).schedule(accountId)?.let { it.network == guide.network && it.monthlyEnabled } == true

    fun lastRequested(context: Context, accountId: String, guide: AccountExportGuide): MetaRequestedExport? =
        preferences(context).schedule(accountId)?.takeIf { it.network == guide.network }?.lastRequested

    suspend fun forget(context: Context, accountId: String, guide: AccountExportGuide) {
        lock.withLock {
            val storage = preferences(context)
            if (storage.schedule(accountId)?.network == guide.network) storage.removeSchedule(accountId)
            withContext(Dispatchers.Main.immediate) { MetaReadyPickup.discard(guide, accountId) }
        }
    }

    suspend fun finishReadySession(context: Context, accountId: String, guide: AccountExportGuide, operationKey: String) = lock.withLock {
        val storage = preferences(context)
        val schedule = storage.schedule(accountId) ?: return@withLock
        val session = withContext(Dispatchers.Main.immediate) { currentMetaSession(guide) } ?: return@withLock
        if (schedule.network == guide.network && schedule.providerProfile == session.profile) {
            storage.save(schedule.copy(session = session.session, importedReadyOperation = operationKey))
        }
    }

    fun canReconnect(context: Context, accountId: String, guide: AccountExportGuide): Boolean {
        val schedule = preferences(context).schedule(accountId) ?: return false
        val session = currentMetaSession(guide) ?: return false
        return schedule.network == guide.network && session.profile == schedule.providerProfile && session.session != schedule.session
    }

    suspend fun accept(
        context: Context,
        accountId: String,
        guide: AccountExportGuide,
        accountName: String,
        allInformation: Boolean,
        page: PageSnapshot,
    ): Boolean = lock.withLock {
        if (accountId.isBlank() || guide == AccountExportGuide.LinkedIn) return@withLock false
        val session = withContext(Dispatchers.Main.immediate) { currentMetaSession(guide) } ?: return@withLock false
        if (!verifyMetaExportProfile(accountId, session.profile)) return@withLock false
        val date = metaRequestedDate(guide, accountName, page) ?: return@withLock false
        val today = LocalDate.now()
        if (date < today.minusDays(1) || date > today) return@withLock false
        val storage = preferences(context)
        val previous = storage.schedule(accountId)
        if (previous != null && (previous.network != guide.network || previous.providerProfile != session.profile)) return@withLock false
        if (previous?.monthlyEnabled == true && exportStatus(accountId)?.hasConsent == true) return@withLock false
        for (other in storage.schedules()) {
            if (other.owner != accountId && other.providerProfile == session.profile &&
                exportStatus(other.owner)?.hasConsent == true
            ) return@withLock false
        }
        // Include the request day in the first follow-up, since the first export may cover part of it.
        val schedule = MetaMonthlySchedule(
            guide.network, accountId, accountName, session.profile, session.session, allInformation,
            date.minusDays(1).toString(), date.plusMonths(1).toString(),
            lastRequested = MetaRequestedExport(date.toString(), null, date.toString()),
        )
        if (!storage.save(schedule)) return@withLock false
        try {
            AndroidCore.call("directory.accept_export", buildJsonObject { put("account_id", accountId) })
            true
        } catch (failure: Exception) {
            // Keep the schedule if the Core call was cancelled while committing its acceptance.
            if (failure is CancellationException) throw failure
            if (previous == null) storage.removeSchedule(accountId) else storage.save(previous)
            false
        }
    }

    suspend fun reconnect(context: Context, accountId: String, guide: AccountExportGuide): Boolean = lock.withLock {
        val storage = preferences(context)
        val schedule = storage.schedule(accountId) ?: return@withLock false
        val session = withContext(Dispatchers.Main.immediate) { currentMetaSession(guide) } ?: return@withLock false
        if (schedule.network != guide.network || schedule.providerProfile != session.profile) return@withLock false
        if (!verifyMetaExportProfile(accountId, session.profile)) return@withLock false
        if (!storage.save(schedule.copy(session = session.session))) return@withLock false
        setState(accountId, "waiting")
        true
    }

    suspend fun acceptExisting(
        context: Context, accountId: String, guide: AccountExportGuide, accountName: String, page: PageSnapshot,
        connectedOnly: Boolean = false,
    ): Boolean = lock.withLock {
        if (accountId.isBlank() || guide == AccountExportGuide.LinkedIn) return@withLock false
        val ready = metaReadyArchive(guide, accountName, page)
        if (ready == null && !connectedOnly) return@withLock false
        val status = exportStatus(accountId) ?: return@withLock false
        if (status.issue == "reauth_required" && status.archiveKey != ready?.operationKey) return@withLock false
        val session = withContext(Dispatchers.Main.immediate) { currentMetaSession(guide) } ?: return@withLock false
        if (!verifyMetaExportProfile(accountId, session.profile)) return@withLock false
        val storage = preferences(context)
        val previous = storage.schedule(accountId)
        if (previous != null && (previous.network != guide.network || previous.providerProfile != session.profile)) return@withLock false
        for (other in storage.schedules()) {
            if (other.owner != accountId && other.providerProfile == session.profile &&
                exportStatus(other.owner)?.hasConsent == true) return@withLock false
        }
        val binding = previous?.copy(session = session.session,
            importedReadyOperation = previous.importedReadyOperation.takeIf { connectedOnly }) ?: MetaMonthlySchedule(
            guide.network, accountId, accountName, session.profile, session.session, false, "", "", monthlyEnabled = false,
        )
        if (!storage.save(binding)) return@withLock false
        try {
            AndroidCore.call("directory.accept_export", buildJsonObject {
                put("account_id", accountId)
                if (connectedOnly) put("connected_only", true)
            })
            true
        } catch (failure: Exception) {
            if (failure is CancellationException) throw failure
            if (previous == null) storage.removeSchedule(accountId) else storage.save(previous)
            false
        }
    }

    suspend fun scan(context: Context, accountId: String? = null, allowMonthlyRequest: Boolean = false): Boolean {
        require(!allowMonthlyRequest || accountId == null)
        if (accountId != null) lock.lock()
        else if (!lock.tryLock()) return false
        try {
            if (withContext(Dispatchers.Main.immediate) { openSetups != 0 }) return false
            var checked = false
            val storage = preferences(context)
            for (schedule in storage.schedules()) {
                if (accountId != null && accountId != schedule.owner) continue
                val guide = AccountExportGuide.forNetwork(schedule.network) ?: continue
                if (guide == AccountExportGuide.LinkedIn) continue
                val state = exportStatus(schedule.owner) ?: continue
                if (!state.hasConsent) {
                    storage.removeSchedule(schedule.owner)
                    continue
                }
                if (state.issue == "reauth_required") continue
                checked = true
                val result = withContext(Dispatchers.Main.immediate) {
                    checkSchedule(context.applicationContext, storage, guide, schedule, state, allowMonthlyRequest)
                }
                when (result) {
                    MetaProbe.Waiting -> Unit
                    MetaProbe.SignIn -> setState(schedule.owner, "sign_in")
                    MetaProbe.Review -> setState(schedule.owner, "error")
                }
            }
            return checked
        } catch (failure: Exception) {
            if (failure is CancellationException || accountId != null) throw failure
            return false
        } finally {
            lock.unlock()
        }
    }

    private suspend fun checkSchedule(
        context: Context,
        storage: SharedPreferences,
        guide: AccountExportGuide,
        schedule: MetaMonthlySchedule,
        status: MetaCoreExportStatus,
        allowMonthlyRequest: Boolean,
    ): MetaProbe {
        if (openSetups != 0) return MetaProbe.Waiting
        val today = LocalDate.now()
        val range = schedule.dueRange(today).takeIf { status.canSubmit && allowMonthlyRequest }
        if (currentMetaSession(guide)?.session != schedule.session) return MetaProbe.SignIn
        if (!verifyMetaExportProfile(schedule.owner, schedule.providerProfile)) {
            setProviderExportPhase(schedule.owner, "error", detail = "account")
            return MetaProbe.Waiting
        }
        return probe(context, storage, guide, schedule, today, range)
    }

    private suspend fun setState(owner: String, state: String) {
        AndroidCore.call("directory.set_export_state", buildJsonObject {
            put("account_id", owner)
            put("state", state)
        })
    }

    private suspend fun exportStatus(owner: String): MetaCoreExportStatus? {
        val status = try {
            AndroidCore.call("directory.import_status", buildJsonObject { put("account_id", owner) }).jsonObject
        } catch (failure: Exception) {
            if (failure is CancellationException) throw failure
            return null
        }
        return MetaCoreExportStatus(
            status["export_state"]?.jsonPrimitive?.content.orEmpty(),
            status["export_issue"]?.jsonPrimitive?.content.orEmpty(),
            status["export_archive_key"]?.jsonPrimitive?.content.orEmpty(),
        )
    }

    private enum class MetaProbe { Waiting, SignIn, Review }

    @SuppressLint("SetJavaScriptEnabled")
    private suspend fun probe(
        context: Context,
        storage: SharedPreferences,
        guide: AccountExportGuide,
        schedule: MetaMonthlySchedule,
        today: LocalDate,
        range: MetaExportDateRange?,
    ): MetaProbe {
        val policy = exportPolicy(guide)
        var failed = false
        var authenticationRejected = false
        var transportFailed = false
        var rendererGone = false
        var downloadDestinationRejected = false
        val web = WebView(MutableContextWrapper(context))
        var retainWeb = false
        try {
            web.settings.apply {
                javaScriptEnabled = true
                domStorageEnabled = true
                allowContentAccess = false
                allowFileAccess = false
                mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
                useWideViewPort = true
                loadWithOverviewMode = true
            }
            web.measure(
                View.MeasureSpec.makeMeasureSpec(1280, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(900, View.MeasureSpec.EXACTLY),
            )
            web.layout(0, 0, 1280, 900)
            web.webViewClient = object : WebViewClient() {
                override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean =
                    (request.isForMainFrame && !policy.allows(request.url.toString())).also { blocked ->
                        if (blocked) {
                            failed = true
                            downloadDestinationRejected = true
                        }
                    }

                override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
                    if (request.isForMainFrame) {
                        failed = true
                        transportFailed = true
                    }
                }

                override fun onReceivedHttpError(view: WebView, request: WebResourceRequest, error: WebResourceResponse) {
                    if (request.isForMainFrame && request.method == "GET" &&
                        MetaReadyPickup.httpPartFailure(view, request.url.toString(), error.statusCode) != null) return
                    if (request.isForMainFrame) {
                        failed = true
                        authenticationRejected = error.statusCode == 401
                        transportFailed = error.statusCode >= 500
                    }
                }

                override fun onRenderProcessGone(view: WebView, detail: RenderProcessGoneDetail): Boolean {
                    rendererGone = true
                    failed = true
                    return true
                }
            }
            web.loadUrl(guide.url)
            var attempt = schedule.attempt
            return withTimeoutOrNull(META_PROBE_TIME_MS) {
                val applied = mutableSetOf<String>()
                var snapshotsWithNoActivity = 0
                while (!failed) {
                    delay(META_POLL_INTERVAL_MS)
                    if (openSetups != 0) return@withTimeoutOrNull MetaProbe.Waiting
                    val location = web.url.orEmpty()
                    if (currentMetaSession(guide)?.session != schedule.session || isMetaSignIn(guide, location)) {
                        return@withTimeoutOrNull MetaProbe.SignIn
                    }
                    if (!policy.acceptsSetup(location)) continue
                    val page = decodeAccountExportPage(web.evaluate(ExportBrowser.snapshotScript(policy))) ?: continue
                    if (page.url != web.url) continue
                    val ready = metaReadyArchive(guide, schedule.profileName, page)
                    if (ready != null && openSetups == 0 && currentMetaSession(guide)?.session == schedule.session) {
                        if (ready.key != null && ready.key == schedule.importedReadyOperation) return@withTimeoutOrNull MetaProbe.Waiting
                        when (val outcome = MetaReadyPickup.start(web, schedule.owner, guide, schedule.profileName,
                            schedule.providerProfile, page, ready, schedule.lastRequested, { downloadDestinationRejected })) {
                            MetaReadyResult.Imported -> storage.save(schedule.copy(importedReadyOperation = ready.key.orEmpty()))
                            MetaReadyResult.Password, MetaReadyResult.Checkpoint -> {
                                retainWeb = true
                                val detail = if (outcome == MetaReadyResult.Checkpoint) "checkpoint" else ""
                                setProviderExportPhase(schedule.owner, "reauth_required", detail = detail, key = ready.operationKey)
                            }
                            is MetaReadyResult.Failure -> {
                                if (outcome.reason == "sign_in") return@withTimeoutOrNull MetaProbe.SignIn
                                setProviderExportPhase(schedule.owner, "error", detail = outcome.reason)
                            }
                        }
                        return@withTimeoutOrNull MetaProbe.Waiting
                    }
                    if (containsMetaReadyDownloads(page)) {
                        setProviderExportPhase(schedule.owner, "error", detail = "page")
                        return@withTimeoutOrNull MetaProbe.Waiting
                    }
                    val receiptDate = metaRequestedDate(guide, schedule.profileName, page)
                    val pending = attempt
                    if (pending?.acceptsReceipt(receiptDate) == true) {
                        // Keep the pending receipt until Core records that the next archive is awaited.
                        setState(schedule.owner, "waiting")
                        val confirmed = schedule.confirm(pending)
                        val requested = checkNotNull(confirmed.lastRequested)
                        observeProviderArchive(schedule.owner, metaReadyKey(guide, schedule.profileName, requested.requestedOn),
                            "pending", requested.requestedOn, requested.start, requested.end)
                        return@withTimeoutOrNull if (storage.save(confirmed)) MetaProbe.Waiting else MetaProbe.Review
                    }
                    if (receiptDate != null && pending == null) {
                        val date = receiptDate.toString()
                        val range = schedule.lastRequested?.takeIf { it.requestedOn == date && it.start != null }
                        observeProviderArchive(schedule.owner, metaReadyKey(guide, schedule.profileName, date),
                            "pending", date, range?.start, range?.end)
                        if (schedule.importedReadyOperation != null) storage.save(schedule.copy(importedReadyOperation = null))
                        return@withTimeoutOrNull MetaProbe.Waiting
                    }

                    val entry = metaExportEntry(guide, page)
                    if (entry != null && applied.add("meta-entry")) {
                        val script = ExportBrowser.clickScript(
                            policy, page, entry.control, entry.requiredLines, allowSubmit = false, requireNoDialog = true,
                        )
                        if (web.evaluate(script) != "true") return@withTimeoutOrNull MetaProbe.Review
                        continue
                    }
                    // On a restart after an uncertain submit, inspect receipt status without submitting again.
                    if (range == null || attempt != null) {
                        if (page.dialogOpen && page.text.lineSequence().any { it.trim() == "Export your information" } &&
                            ++snapshotsWithNoActivity >= 5) {
                            return@withTimeoutOrNull MetaProbe.Waiting
                        }
                        continue
                    }
                    val step = metaGuidedExportStep(guide, schedule.profileName, page, schedule.allInformation, range)
                    val script = when (step) {
                        is GuidedExportStep.SetDates -> {
                            if (!applied.add("meta-fill-dates")) continue
                            ExportBrowser.setMetaDateRangeScript(policy, page, step)
                        }
                        is GuidedExportStep.Click -> {
                            if (!applied.add(step.key)) continue
                            val option = step.option
                            ExportBrowser.clickScript(
                                policy, page, option.control, option.requiredLines, allowSubmit = step.submit,
                                requireNoDialog = step.requireNoDialog, requiredControl = option.requiredControl,
                                exactPage = step.submit || option.exactPage, requiredDates = option.requiredDates,
                            )
                        }
                        else -> continue
                    }
                    if (openSetups != 0) return@withTimeoutOrNull MetaProbe.Waiting
                    if (currentMetaSession(guide)?.session != schedule.session) return@withTimeoutOrNull MetaProbe.SignIn
                    if (step is GuidedExportStep.Click && step.submit) {
                        if (exportStatus(schedule.owner)?.canSubmit != true) return@withTimeoutOrNull MetaProbe.Waiting
                        val claim = MetaMonthlyAttempt(range.end.toString(), today.toString(), Instant.now().epochSecond)
                        if (!storage.save(schedule.copy(attempt = claim))) return@withTimeoutOrNull MetaProbe.Review
                        attempt = claim
                        // No provider action has run if the app opened setup or switched sessions while saving.
                        if (openSetups != 0 || currentMetaSession(guide)?.session != schedule.session) {
                            if (!storage.save(schedule)) return@withTimeoutOrNull MetaProbe.Review
                            return@withTimeoutOrNull if (openSetups != 0) MetaProbe.Waiting else MetaProbe.SignIn
                        }
                    }
                    if (web.evaluate(script) != "true" && attempt == null) return@withTimeoutOrNull MetaProbe.Review
                }
                null
            } ?: when {
                authenticationRejected || isMetaSignIn(guide, web.url.orEmpty()) -> MetaProbe.SignIn
                transportFailed || attempt?.awaitingReceipt(Instant.now()) == true -> MetaProbe.Waiting
                else -> MetaProbe.Review
            }
        } catch (failure: Exception) {
            if (failure is CancellationException) throw failure
            return MetaProbe.Review
        } finally {
            if (!retainWeb) {
                if (!rendererGone) web.stopLoading()
                web.destroy()
            }
        }
    }
}

private suspend fun WebView.evaluate(script: String): String = suspendCancellableCoroutine { continuation ->
    evaluateJavascript(script) { result ->
        if (continuation.isActive) continuation.resume(result.orEmpty())
    }
}
