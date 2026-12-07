package io.most.app

import android.accessibilityservice.AccessibilityServiceInfo
import android.app.Activity
import android.app.Application
import android.app.Instrumentation
import android.content.Context
import android.content.Intent
import android.database.sqlite.SQLiteDatabase
import android.graphics.Rect
import android.os.Build
import android.os.Bundle
import android.os.SystemClock
import android.view.InputDevice
import android.view.MotionEvent
import android.view.accessibility.AccessibilityNodeInfo
import android.view.accessibility.AccessibilityWindowInfo
import android.view.inputmethod.InputMethodManager
import android.webkit.WebView
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import java.net.InetSocketAddress
import java.net.Socket
import javax.net.ssl.SSLSocket
import javax.net.ssl.SSLSocketFactory
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import org.json.JSONArray
import org.json.JSONObject
import kotlin.coroutines.resume

/**
 * Opt-in synthetic Import UX verification. The host must independently lease and verify the
 * exact disposable no-egress AVD, fresh offline Meta seed, ordinary TLS and fixture reverse.
 * This runner never configures a device, injects login credentials, dispatches a raw import or
 * substitutes focus for actual IME visibility. Pointer events are instrumentation, not human QA.
 */
class ImportUxInstrumentation : Instrumentation() {
    private lateinit var arguments: Bundle
    @Volatile private var activity: Activity? = null
    private var mainActivity: Activity? = null
    private var activityObserver: Application.ActivityLifecycleCallbacks? = null
    private var checkpoint = "synthetic-safety"
    private var fixtureVerified = false
    private var paneDifferences = "none"
    private var historyCounts = "not-observed"
    private var entryControls = "not-observed"
    private val provider get() = arguments.getString("provider") ?: "Instagram"
    private val owner get() = when(provider) { "Instagram" -> "fixture-instagram"; "Facebook" -> "fixture-messenger"; "LinkedIn" -> "fixture-linkedin"; else -> error("Unknown synthetic provider") }
    private val host get() = when(provider) { "Instagram" -> "accountscenter.instagram.com"; "Facebook" -> "accountscenter.facebook.com"; "LinkedIn" -> "www.linkedin.com"; else -> error("Unknown synthetic provider") }
    private val accountName get() = "Alice $provider Fixture"
    private val scenario get() = arguments.getString("scenario") ?: "ime-signed-out"
    private val scenarios = setOf("ime-signed-out", "ime-ready-list", "ime-bound-import", "import-reimport",
        "availability", "login-routing", "short-window-request", "accounts-entry")

    override fun onCreate(arguments: Bundle?) { this.arguments = arguments ?: Bundle(); start() }

    override fun onStart() {
        val report = Bundle()
        var result = Activity.RESULT_CANCELED
        try {
            runBlocking { withTimeout(180_000L) { verify() } }
            report.putString("result", "passed")
            report.putString("scenario", scenario)
            report.putString("provider", provider)
            report.putString("evidence", "synthetic native Import UX; actual system IME; no live-provider or human QA")
            result = Activity.RESULT_OK
        } catch (error: Throwable) {
            report.putString("result", "failed")
            report.putString("checkpoint", checkpoint)
            report.putString("failure_class", error.javaClass.simpleName)
            if(fixtureVerified) {
                report.putString("pane_changed_fields", paneDifferences)
                report.putString("history_counts", historyCounts)
                report.putString("entry_controls", entryControls)
                if(scenario == "accounts-entry") captureSyntheticEntryFailure(report)
            }
            report.putString("failure_location", error.stackTrace.filter { it.className.startsWith("io.most.app.") }
                .take(4).joinToString(";") { "${it.className.substringAfterLast('.')}.${it.methodName}:${it.lineNumber}" })
        } finally {
            runOnMainSync {
                activity?.let { current ->
                    current.window.decorView.findFocus()?.let { view ->
                        (current.getSystemService(Context.INPUT_METHOD_SERVICE) as InputMethodManager)
                            .hideSoftInputFromWindow(view.windowToken, 0)
                    }
                    if (!current.isFinishing) current.finish()
                }
                mainActivity?.takeUnless { it.isFinishing }?.finish()
                activityObserver?.let { (targetContext.applicationContext as Application).unregisterActivityLifecycleCallbacks(it) }
            }
        }
        finish(result, report)
    }

    private suspend fun verify() {
        require(arguments.getString("fixture") == "synthetic-import-ux")
        require(provider in setOf("Instagram", "Facebook", "LinkedIn"))
        require(provider == "Instagram" || scenario == "import-reimport")
        require(arguments.getString("egress") == "verified-denied" && scenario in scenarios)
        require(Build.HARDWARE in setOf("ranchu", "goldfish") || Build.FINGERPRINT.contains("emulator"))
        require(property("ro.kernel.qemu") == "1" && property("ro.boot.qemu.avd_name") == "MuxProviderGesture684")
        val allowed = setOf("fixture-messenger", "fixture-instagram", "fixture-linkedin", "messenger:75310001",
            "instagram:96320002", "linkedin:fixture-member", "tracking:device", "androidcontacts:device")
        val database = targetContext.filesDir.resolve("most/most.db")
        SQLiteDatabase.openDatabase(database.path, null, SQLiteDatabase.OPEN_READONLY).use { db ->
            db.rawQuery("SELECT id FROM most_account", null).use { rows ->
                var found = false
                while (rows.moveToNext()) { require(rows.getString(0) in allowed); if(rows.getString(0) == owner) found = true }
                require(found)
            }
            if(provider == "Instagram") db.rawQuery("SELECT metadata FROM user_login WHERE bridge_id='instagram' AND id='96320002'", null).use { rows ->
                require(rows.moveToFirst() && JSONObject(rows.getString(0)).getString("igid") == "75310002")
            }
        }
        val service = uiAutomation.serviceInfo
        service.flags = service.flags or AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS or
            AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS
        uiAutomation.serviceInfo = service
        val initial = stats()
        require(initial.getString("scenario") == scenario && initial.getString("provider") == provider && requestAttempts(initial) == 0)
        if (scenario == "import-reimport") require(initial.getInt("range_delay_ms") in 1_500..2_500)
        fixtureVerified = true
        onMain { AndroidCore.ensureStarted(targetContext) }
        require(history().none { it.long("imported_at") > 0L })
        onMain { WebView(targetContext).apply { clearCache(true); destroy() } }
        if (scenario == "accounts-entry") openFromAccounts() else activity = startActivitySync(Intent().setClassName(targetContext, "io.most.app.AccountExportBrowserActivity")
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK).putExtra("guide", provider)
            .putExtra("account_id", owner).putExtra("account_name", accountName).putExtra("mode", "Check"))
        val web = onMain { field(requireNotNull(activity), "web") as WebView }
        until { evaluate(web, "true") == "true" && visibleTag("provider-export-pane") != null }
        when (scenario) {
            "ime-signed-out" -> signedOutIme(web)
            "ime-ready-list" -> readyListIme(web)
            "ime-bound-import" -> boundImportIme(web)
            "import-reimport" -> importAndReimport(web)
            "availability" -> availability()
            "login-routing" -> loginRouting(web)
            "short-window-request" -> shortWindowRequest(web)
            "accounts-entry" -> {
                until { visibleAction("Import") != null }
                imeCycle(web)
                require(requestAttempts(stats()) == 0 && count(stats(), "attachment") == 0)
            }
        }
        checkpoint = "verified"
    }

    private suspend fun openFromAccounts() {
        checkpoint = "synthetic-main-first-launch-preconditions"
        require(fixtureVerified && scenario == "accounts-entry" && provider == "Instagram")
        require(targetContext.packageName == "io.most.app")
        // The disposable fixture does not test unrelated first-launch system prompts. Mark
        // the battery prompt as already asked without granting any battery exemption.
        require(targetContext.getSharedPreferences("most", Context.MODE_PRIVATE).edit()
            .putBoolean("asked_battery", true).commit())
        if(Build.VERSION.SDK_INT >= 33) {
            uiAutomation.grantRuntimePermission(targetContext.packageName, android.Manifest.permission.POST_NOTIFICATIONS)
            require(targetContext.checkSelfPermission(android.Manifest.permission.POST_NOTIFICATIONS) ==
                android.content.pm.PackageManager.PERMISSION_GRANTED)
        }
        checkpoint = "normal-main-more-accounts-entry"
        val application = targetContext.applicationContext as Application
        val observer = object : Application.ActivityLifecycleCallbacks {
            override fun onActivityCreated(current: Activity, savedInstanceState: Bundle?) = Unit
            override fun onActivityStarted(current: Activity) = Unit
            override fun onActivityResumed(current: Activity) {
                if(current.javaClass.name == "io.most.app.AccountExportBrowserActivity") activity = current
            }
            override fun onActivityPaused(current: Activity) = Unit
            override fun onActivityStopped(current: Activity) = Unit
            override fun onActivitySaveInstanceState(current: Activity, state: Bundle) = Unit
            override fun onActivityDestroyed(current: Activity) = Unit
        }
        activityObserver = observer
        onMain { application.registerActivityLifecycleCallbacks(observer) }
        checkpoint = "normal-entry-start-main"
        mainActivity = startActivitySync(Intent().setClassName(targetContext, "io.most.app.MainActivity")
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        checkpoint = "normal-entry-wait-more"
        tapUniqueLabel("More")
        checkpoint = "normal-entry-wait-accounts-menu"
        tapUniqueLabel("Accounts")
        val exactRow = "account-provider-import-fixture-instagram"
        // Only scroll the actual Accounts list; never infer the owner from label or row order.
        checkpoint = "normal-entry-find-exact-import-row"
        var scrolls = 0
        while(visibleTag(exactRow) == null && scrolls++ < 15) {
            recordEntryControls()
            val scroll = nodes().firstOrNull { visible(it) && it.isScrollable }
            if(scroll != null) scroll.performAction(AccessibilityNodeInfo.ACTION_SCROLL_FORWARD)
            delay(200)
        }
        checkpoint = "normal-entry-wait-exact-import-row"
        recordEntryControls()
        tapTag(exactRow)
        checkpoint = "normal-entry-wait-browser-resumed"
        until { activity != null }
        checkpoint = "normal-entry-verify-browser-intent"
        onMain {
            val opened = requireNotNull(activity)
            require(opened.intent.getStringExtra("account_id") == "fixture-instagram")
            require(opened.intent.getStringExtra("guide") == "Instagram")
            require(opened.intent.getStringExtra("mode") == "Check")
        }
    }

    private suspend fun tapUniqueLabel(label: String) {
        fun candidates() = nodes().filter { visible(it) && effectivelyEnabled(it) &&
            (matchesEntryLabel(it.text?.toString(), label) || matchesEntryLabel(it.contentDescription?.toString(), label)) }
            .distinctBy { bounds(it).toShortString() }
        until { recordEntryControls(); candidates().isNotEmpty() }
        val matches = candidates()
        require(matches.size == 1)
        tap(matches.single())
    }

    private fun captureSyntheticEntryFailure(report: Bundle) {
        // Synthetic DB, exact emulator and authenticated fixture guards already passed.
        // Capture before finishing Main; do not accept/dismiss any system dialog here.
        runCatching {
            val tree = nodes().filter(::visible)
            val labels = tree.mapNotNull { it.text?.toString() }
            val systemPermission = tree.any {
                it.packageName?.toString() in setOf("com.android.permissioncontroller", "com.google.android.permissioncontroller", "com.android.packageinstaller") ||
                    it.viewIdResourceName?.substringAfterLast('/') in setOf("permission_allow_button", "permission_deny_button", "permission_message")
            }
            val onboarding = labels.any { it in setOf("Set up mux", "Set up without restoring", "Restore and open mux") }
            val loading = labels.any { it in setOf("Loading…", "Loading...", "Starting…", "Starting...", "Starting networks…") }
            val mainError = labels.any { it.startsWith("mux could not start:") }
            val systemPrompt = tree.any { it.packageName?.toString() == "com.android.settings" }
            report.putString("entry_surface", "systempermission=$systemPermission,onboarding=$onboarding,mainloading=$loading,mainerror=$mainError,systemprompt=$systemPrompt")
            val screenshot = uiAutomation.takeScreenshot()
            if(screenshot != null) {
                try {
                    val destination = targetContext.filesDir.resolve("synthetic-import-ux-accounts-entry-failure.png")
                    destination.outputStream().use { require(screenshot.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, it)) }
                    report.putString("entry_screenshot", "synthetic-import-ux-accounts-entry-failure.png")
                } finally { screenshot.recycle() }
            } else report.putString("entry_screenshot", "unavailable")
        }.onFailure { report.putString("entry_diagnostic_failure", it.javaClass.simpleName) }
    }

    private fun matchesEntryLabel(value: String?, label: String): Boolean = value == label ||
        (label == "More" && value?.matches(Regex("More, (1 new update|[2-9][0-9]* new updates|1[0-9]+ new updates)")) == true)

    private fun recordEntryControls() {
        // Fixed allowlist presence only: never return the screen's arbitrary labels or text.
        val tree = nodes().filter { visible(it) && effectivelyEnabled(it) }
        fun has(label: String) = tree.any { matchesEntryLabel(it.text?.toString(), label) || matchesEntryLabel(it.contentDescription?.toString(), label) }
        entryControls = "More=" + has("More") + ",Accounts=" + has("Accounts") +
            ",exactImportRow=" + tree.any { matchesTag(it, "account-provider-import-fixture-instagram") }
    }

    private suspend fun signedOutIme(web: WebView) {
        checkpoint = "signed-out-concrete-login-blocker"
        until { tagText("provider-export-request-blocker").contains("log in", true) }
        require(visibleText("Import") == null)
        imeCycle(web)
        checkpoint = "same-webview-login-after-ime"
        completeFixtureLogin(web)
        assertSameWebView(web)
        require(requestAttempts(stats()) == 0)
    }

    private suspend fun readyListIme(web: WebView) {
        checkpoint = "linked-long-list-before-ime"
        until { visibleAction("Import") != null }
        val scroll = tag("provider-export-list")?.let { descendants(it).firstOrNull { node -> node.isScrollable } }
        require(scroll != null && scroll.performAction(AccessibilityNodeInfo.ACTION_SCROLL_FORWARD))
        delay(250)
        imeCycle(web)
        tapTag("provider-export-expand-toggle")
        until { tagText("provider-export-expand-toggle").contains("Expand", true) }
        imeCycle(web)
        require(tagText("provider-export-expand-toggle").contains("Expand", true))
        require(requestAttempts(stats()) == 0)
    }

    private suspend fun boundImportIme(web: WebView) {
        checkpoint = "bound-import-file-recovery-before-ime"
        until { visibleAction("Import") != null }
        tap(visibleAction("Import")!!)
        until { state("phase") == "AwaitDownload" && tagText("provider-export-status").contains("file 1", true) }
        require(field(requireNotNull(activity), "selectedExportKey") != null)
        imeCycle(web)
        require(tagText("provider-export-status").contains("file 1", true))
        require(requestAttempts(stats()) == 0 && count(stats(), "attachment") == 0)
    }

    private suspend fun importAndReimport(web: WebView) {
        checkpoint = "ready-not-yet-imported"
        until { visibleAction("Import") != null && paneText().contains("Not yet imported", true) }
        tap(visibleAction("Import")!!)
        until(75) { importReadTerminal() && completedImportActionState() && paneText().contains("Imported", true) }
        // Listing observations (part_count zero) are valid public history alongside receipts.
        // Wait for a committed receipt, then preserve the entire history across Re-import.
        until(15) { val rows = history(); recordHistoryCounts(rows); rows.any { it.long("imported_at") > 0L } }
        val firstHistory = history()
        recordHistoryCounts(firstHistory)
        require(firstHistory.count { it.long("imported_at") > 0L } == 1)
        require(firstHistory.none { it.int("part_count") > 0 && it.long("imported_at") == 0L })
        val statusBefore = importStatus()
        val projectionBefore = listOf("people", "messages", "invitations").associateWith { statusBefore.int(it) }
        val before = stats()
        require(count(before, "attachment") == 1 && count(before, "range") > 0)
        if(provider == "Facebook") closeCompletedFilesAndRescan(web, firstHistory)
        checkpoint = "one-use-reimport-during-busy-double-tap"
        val reimport = requireNotNull(enabledRowAction("Re-import"))
        val coordinates = bounds(reimport)
        pointer(coordinates.exactCenterX(), coordinates.exactCenterY())
        // A second pointer at the same old action while its bounded read is active must not
        // acquire or reuse a second authorization. Exact ticket replay is covered by root's
        // ticket unit tests; this case verifies the actual native action/busy boundary.
        delay(100)
        pointer(coordinates.exactCenterX(), coordinates.exactCenterY())
        until(75) {
            val observed = stats()
            importReadTerminal() && completedImportActionState() &&
                count(observed, "attachment") == 2 && completedRanges(observed) > completedRanges(before)
        }
        require(completedRanges(stats()) > completedRanges(before))
        val afterHistory = history()
        recordHistoryCounts(afterHistory)
        require(afterHistory == firstHistory)
        val statusAfter = importStatus()
        require(listOf("people", "messages", "invitations").associateWith { statusAfter.int(it) } == projectionBefore)
        if(provider == "Facebook") closeCompletedFilesAndRescan(web, firstHistory)
        val complete = stats()
        tapTag("provider-export-refresh")
        until { importReadTerminal() && enabledRowAction("Re-import") != null }
        delay(500)
        require(count(stats(), "attachment") == count(complete, "attachment"))
        require(requestAttempts(stats()) == 0)
        assertSameWebView(web)
    }

    private fun completedImportActionState(): Boolean = if(provider == "Facebook")
        visibleText("Re-import") != null && enabledRowAction("Re-import") == null && paneText().contains("Close Download your files", true)
        else enabledRowAction("Re-import") != null

    private suspend fun closeCompletedFilesAndRescan(web: WebView, expectedHistory: List<JsonObject>) {
        checkpoint = "facebook-completed-files-explicit-close-recovery"
        require(enabledRowAction("Re-import") == null)
        require(paneText().contains("Close Download your files", true) && paneText().contains("Scan again", true))
        val before = stats()
        tapTag("provider-export-refresh")
        delay(700)
        require(history() == expectedHistory)
        require(visibleText("Re-import") != null && enabledRowAction("Re-import") == null && paneText().contains("Close Download your files", true))
        val early = stats()
        require(listOf("attachment", "range", "range-start", "selection", "file-selection").all { count(early, it) == count(before, it) })
        require(requestAttempts(early) == 0)
        checkpoint = "facebook-missing-file-control-is-not-dialog-closure"
        tapFixture(web, "#fixture-hide-file")
        until { evaluate(web, "document.querySelector('#files').style.display!=='none'&&document.querySelector('#fixture-file').style.display==='none'") == "true" }
        delay(2_200) // More than two foreground polling intervals; the dialog remains visible.
        val facebook = io.most.shared.AccountExportGuide.Facebook
        require(decodeMetaArchiveParts(web.evaluateProviderPage(MetaArchiveParts.snapshotScript(exportPolicy(facebook), accountName)), facebook, accountName) == null)
        require(completedImportActionState())
        require(visibleTag("provider-export-request")?.let(::effectivelyEnabled) == false)
        require(history() == expectedHistory)
        val hidden = stats()
        require(listOf("attachment", "range", "range-start", "selection", "file-selection").all { count(hidden, it) == count(before, it) })
        require(requestAttempts(hidden) == 0)
        checkpoint = "facebook-positive-provider-close-then-scan"
        tapFixture(web, "#fixture-close")
        until { evaluate(web, "document.querySelector('#files').style.display==='none'") == "true" }
        tapTag("provider-export-refresh")
        until { importReadTerminal() && enabledRowAction("Re-import") != null }
        require(history() == expectedHistory)
        val closed = stats()
        require(listOf("attachment", "range", "range-start", "selection", "file-selection").all { count(closed, it) == count(before, it) })
        require(requestAttempts(closed) == 0)
        assertSameWebView(web)
    }

    private suspend fun availability() {
        checkpoint = "processing-and-unavailable-do-not-offer-import"
        until { paneText().contains("Processing") && paneText().contains("Unavailable") }
        require(visibleAction("Import") == null && visibleAction("Continue") == null && visibleAction("Re-import") == null)
        require(requestAttempts(stats()) == 0 && count(stats(), "attachment") == 0)
    }

    private suspend fun loginRouting(web: WebView) {
        checkpoint = "wrong-account-concrete-recovery"
        until {
            val reason = tagText("provider-export-request-blocker")
            reason.contains("linked account", true) || reason.contains("correct account", true)
        }
        require(visibleAction("Import") == null)
        completeFixtureLogin(web)
        assertSameWebView(web)
        require(requestAttempts(stats()) == 0)
    }

    private suspend fun completeFixtureLogin(web: WebView) {
        val previousSerial = evaluate(web, "window.__fixtureDocumentSerial")
        tapFixture(web, "#fixture-login")
        var readySamples = 0
        until(35) {
            delay(400)
            // Route identity is checked only in process; never included in diagnostics.
            val officialVerified = onMain {
                val location = android.net.Uri.parse(web.url.orEmpty())
                location.scheme == "https" && location.host == host &&
                    location.path?.trimEnd('/') == "/info_and_permissions" &&
                    stateValue("accountVerified") == true
            }
            val observed = stats()
            val ready = officialVerified && visibleAction("Import") != null &&
                observed.getString("auth") == "linked" && count(observed, "auth-transition") == 1 &&
                evaluate(web, "window.__fixtureDocumentSerial") != previousSerial
            require(requestAttempts(observed) == 0)
            readySamples = if(ready) readySamples + 1 else 0
            readySamples >= 5
        }
        assertSameWebView(web)
    }

    private suspend fun shortWindowRequest(web: WebView) {
        checkpoint = "request-sticky-in-short-window"
        until { visibleAction("Import") != null }
        val current = requireNotNull(activity)
        val original = onMain { current.window.attributes.let { it.width to it.height } }
        val fullHeight = onMain { current.window.decorView.height }
        val heightDp = arguments.getInt("short_height_dp", 420)
        require(heightDp in 320..540)
        try {
            onMain { current.window.setLayout(-1, (heightDp * current.resources.displayMetrics.density).toInt()) }
            until { onMain { current.window.decorView.height < fullHeight } }
            val request = requireNotNull(visibleTag("provider-export-request"))
            require(effectivelyEnabled(request))
            tapTag("provider-export-expand-toggle")
            until { tagText("provider-export-expand-toggle").contains("Expand", true) }
            require(visibleTag("provider-export-request") != null)
            tapTag("provider-export-request")
            until { visibleTag("provider-export-confirm-request") != null }
            require(requestAttempts(stats()) == 0)
            tapTag("provider-export-confirm-request")
            until(45) { count(stats(), "request-success") == 1 }
            require(requestAttempts(stats()) == 1)
            assertSameWebView(web)
            delay(500)
            require(requestAttempts(stats()) == 1 && count(stats(), "request-success") == 1)
        } finally { onMain { current.window.setLayout(original.first, original.second) } }
    }

    private data class PaneSnapshot(val expanded: String, val firstRow: String?, val selected: Any?,
        val phase: String?, val progress: String, val blocker: String, val receipts: Any?)

    private suspend fun imeCycle(web: WebView) {
        checkpoint = "actual-ime-hides-entire-pane"
        until { !actualImeVisible() && visibleTag("provider-export-pane") != null }
        val before = settledPaneSnapshot()
        val serial = evaluate(web, "window.__fixtureDocumentSerial")
        val documents = count(stats(), "document")
        val priorBounds = onMain { Rect().also { web.getGlobalVisibleRect(it) } }
        tapFixture(web, "#fixture-input")
        onMain {
            (web.context.getSystemService(Context.INPUT_METHOD_SERVICE) as InputMethodManager)
                .showSoftInput(web, InputMethodManager.SHOW_IMPLICIT)
        }
        until(15) { actualImeVisible() && inputMethodWindowVisible() }
        until { paneHidden() }
        require(listOf("provider-export-list", "provider-export-status", "provider-export-guidance", "provider-export-request")
            .all { visibleTag(it) == null })
        require(onMain { web.height > 0 })
        require(evaluate(web, "window.__fixtureDocumentSerial") == serial)
        assertSameWebView(web)
        checkpoint = "ime-dismissal-restores-state-with-focus-retained"
        onMain {
            (web.context.getSystemService(Context.INPUT_METHOD_SERVICE) as InputMethodManager)
                .hideSoftInputFromWindow(web.windowToken, 0)
        }
        until { !actualImeVisible() && visibleTag("provider-export-pane") != null &&
            onMain { Rect().also { web.getGlobalVisibleRect(it) }.height() == priorBounds.height() } }
        require(evaluate(web, "document.activeElement&&document.activeElement.id==='fixture-input'") == "true")
        val after = settledPaneSnapshot()
        paneDifferences = listOfNotNull(
            "expanded".takeIf { after.expanded != before.expanded },
            "firstRow".takeIf { after.firstRow != before.firstRow },
            "selected".takeIf { after.selected != before.selected },
            "phase".takeIf { after.phase != before.phase },
            "progress".takeIf { after.progress != before.progress },
            "blocker".takeIf { after.blocker != before.blocker },
            "receipts".takeIf { after.receipts != before.receipts }).joinToString(",").ifEmpty { "none" }
        require(after == before)
        require(evaluate(web, "window.__fixtureDocumentSerial") == serial && count(stats(), "document") == documents)
        val restored = onMain { Rect().also { web.getGlobalVisibleRect(it) } }
        require(restored.height() == priorBounds.height())
        assertSameWebView(web)
    }

    private suspend fun settledPaneSnapshot(): PaneSnapshot {
        var previous = paneSnapshot()
        var equalSamples = 0
        until(8) {
            delay(250)
            val next = paneSnapshot()
            equalSamples = if(next == previous) equalSamples + 1 else 0
            previous = next
            equalSamples >= 3
        }
        return previous
    }

    private suspend fun paneSnapshot(): PaneSnapshot {
        // One accessibility tree per snapshot avoids mixing unrelated refresh generations.
        val tree = nodes()
        fun tagged(id: String) = tree.firstOrNull { matchesTag(it, id) && visible(it) }?.let(::text).orEmpty()
        val model = onMain { Triple(field(requireNotNull(activity), "selectedExportKey"), state("phase"), stateValue("browserReceipts")) }
        return PaneSnapshot(tagged("provider-export-expand-toggle"),
            tree.filter { visible(it) && it.viewIdResourceName?.contains("provider-export-row-action-") == true }
                .minByOrNull { bounds(it).top }?.viewIdResourceName,
            model.first, model.second, tagged("provider-export-status"),
            tree.filter { visible(it) && it.viewIdResourceName?.contains("blocker") == true }
                .sortedBy { it.viewIdResourceName }.joinToString("\n") { text(it) }, model.third)
    }

    private fun recordHistoryCounts(rows: List<JsonObject>) {
        historyCounts = "imported=" + rows.count { it.long("imported_at") > 0L } +
            ",partial=" + rows.count { it.int("part_count") > 0 && it.long("imported_at") == 0L } +
            ",observation=" + rows.count { it.int("part_count") == 0 && it.long("imported_at") == 0L }
    }

    private suspend fun actualImeVisible(): Boolean = onMain {
        ViewCompat.getRootWindowInsets(requireNotNull(activity).window.decorView)?.isVisible(WindowInsetsCompat.Type.ime()) == true
    }
    private fun inputMethodWindowVisible() = uiAutomation.windows.any {
        it.type == AccessibilityWindowInfo.TYPE_INPUT_METHOD && it.root?.isVisibleToUser == true
    }
    private fun paneHidden(): Boolean = tag("provider-export-pane")?.let { !visible(it) || bounds(it).height() == 0 } ?: true
    private suspend fun assertSameWebView(web: WebView) = onMain {
        require(activity?.isFinishing == false && field(requireNotNull(activity), "web") === web)
    }
    private fun state(name: String): String? {
        val run = field(requireNotNull(activity), "exportRun") ?: return null
        val getter = "get" + name.replaceFirstChar(Char::uppercase)
        return run.javaClass.getMethod(getter).invoke(run)?.toString()
    }
    private fun stateValue(name: String): Any? =
        (field(requireNotNull(activity), name + "\$delegate") as? androidx.compose.runtime.State<*>)?.value
    private fun field(value: Any, name: String): Any? = value.javaClass.getDeclaredField(name).apply { isAccessible = true }.get(value)
    private fun property(name: String) = Runtime.getRuntime().exec(arrayOf("getprop", name)).inputStream.bufferedReader().use { it.readText().trim() }
    private suspend fun history() = (AndroidCore.call("directory.archive_history", buildJsonObject { put("account_id", owner) }) as JsonArray).map { it.jsonObject }
    private suspend fun importStatus() = AndroidCore.call("directory.import_status", buildJsonObject { put("account_id", owner) }).jsonObject
    private fun JsonObject.long(key: String) = this[key]?.jsonPrimitive?.content?.toLongOrNull() ?: 0L
    private fun JsonObject.int(key: String) = long(key).toInt()

    private suspend fun stats(): JSONObject = operatorGet("/fixture-stats")
    private suspend fun operatorGet(path: String): JSONObject = withContext(Dispatchers.IO) {
        Socket().use { plain ->
            plain.connect(InetSocketAddress("127.0.0.1", 443), 5_000)
            ((SSLSocketFactory.getDefault() as SSLSocketFactory).createSocket(plain, host, 443, true) as SSLSocket).use { tls ->
                tls.soTimeout = 5_000
                val parameters = tls.sslParameters;parameters.endpointIdentificationAlgorithm = "HTTPS";tls.sslParameters = parameters
                tls.startHandshake()
                tls.outputStream.write(("GET $path HTTP/1.1\r\nHost: $host\r\nX-Mux-Fixture-Operator: local-controlled-probe\r\nConnection: close\r\n\r\n").toByteArray(Charsets.US_ASCII));tls.outputStream.flush()
                val output = java.io.ByteArrayOutputStream();val buffer = ByteArray(4096)
                while (true) { val n=tls.inputStream.read(buffer);if(n<0)break;require(output.size()+n<=65536);output.write(buffer,0,n) }
                val response=output.toString("UTF-8");require(response.startsWith("HTTP/1.1 200 ")||response.startsWith("HTTP/1.0 200 "))
                JSONObject(response.substringAfter("\r\n\r\n")).also { require(it.getString("fixture")=="synthetic-import-ux-v1") }
            }
        }
    }
    private fun count(value: JSONObject, kind: String): Int = value.getJSONArray("counts").let { rows ->
        (0 until rows.length()).sumOf { i -> rows.getJSONObject(i).let { if(it.getString("kind")==kind)it.getInt("count")else 0 } }
    }
    private fun completedRanges(value: JSONObject): Int = value.getJSONArray("counts").let { rows ->
        (0 until rows.length()).sumOf { i -> rows.getJSONObject(i).let {
            if(it.getString("kind") == "range" && it.getInt("status") == 206) it.getInt("count") else 0
        } }
    }
    private suspend fun importReadTerminal(): Boolean = onMain {
        state("phase")?.let { it !in setOf("Saving", "Running") } == true
    }
    private fun enabledRowAction(label: String): AccessibilityNodeInfo? = nodes().firstOrNull {
        // The row-action wrapper itself stays enabled while its actual button is disabled.
        visible(it) && it.isClickable && effectivelyEnabled(it) && text(it).trim() == label &&
            it.viewIdResourceName?.contains("provider-export-ingest-") == true
    }
    private fun requestAttempts(value: JSONObject): Int = count(value, "request-attempt") + count(value, "blocked-mutation")
    private fun nodes(): List<AccessibilityNodeInfo> {
        if (Build.VERSION.SDK_INT >= 33) uiAutomation.clearCache()
        return uiAutomation.rootInActiveWindow?.let(::descendants).orEmpty()
    }
    private fun descendants(root: AccessibilityNodeInfo): List<AccessibilityNodeInfo> {
        val result=mutableListOf<AccessibilityNodeInfo>()
        fun visit(node: AccessibilityNodeInfo) { result+=node;repeat(node.childCount){node.getChild(it)?.let(::visit)} }
        visit(root);return result
    }
    private fun bounds(node: AccessibilityNodeInfo) = Rect().also(node::getBoundsInScreen)
    private fun visible(node: AccessibilityNodeInfo) = node.isVisibleToUser && !bounds(node).isEmpty
    private fun effectivelyEnabled(node: AccessibilityNodeInfo): Boolean {
        var current: AccessibilityNodeInfo?=node
        while(current!=null){if(!current.isEnabled)return false;current=current.parent}
        return true
    }
    private fun text(node: AccessibilityNodeInfo) = descendants(node).flatMap { listOfNotNull(it.text?.toString(),it.contentDescription?.toString()) }.joinToString("\n")
    private fun matchesTag(node: AccessibilityNodeInfo, id: String): Boolean {
        if(node.viewIdResourceName == id || node.viewIdResourceName?.substringAfterLast('/') == id) return true
        val key = "androidx.compose.ui.semantics.testTag"
        if(node.extras.getCharSequence(key)?.toString() == id) return true
        // Common Compose rows expose the public test-tag extra without Android resource IDs.
        // Request lazy extra data only when this node advertises the supported key.
        if(Build.VERSION.SDK_INT >= 26 && key in node.availableExtraData) {
            node.refreshWithExtraData(key, Bundle())
            return node.extras.getCharSequence(key)?.toString() == id
        }
        return false
    }
    private fun tag(id: String) = nodes().firstOrNull { matchesTag(it, id) }
    private fun visibleTag(id: String) = tag(id)?.takeIf(::visible)
    private fun tagText(id: String) = visibleTag(id)?.let(::text).orEmpty()
    private fun paneText() = tagText("provider-export-pane")
    private fun visibleText(label: String) = nodes().firstOrNull { visible(it)&&(it.text?.toString()==label||it.contentDescription?.toString()==label) }
    private fun visibleAction(label: String) = nodes().firstOrNull {
        visible(it)&&effectivelyEnabled(it)&&it.viewIdResourceName?.contains("provider-export-row-action-")==true&&text(it).trim()==label
    } ?: visibleText(label)?.takeIf(::effectivelyEnabled)
    private suspend fun tapTag(id: String) { until { visibleTag(id)?.let(::effectivelyEnabled)==true };tap(requireNotNull(visibleTag(id))) }
    private suspend fun tap(node: AccessibilityNodeInfo) { val r=bounds(node);require(!r.isEmpty);pointer(r.exactCenterX(),r.exactCenterY()) }
    private suspend fun pointer(x: Float,y: Float) {
        val down=SystemClock.uptimeMillis()
        for(action in listOf(MotionEvent.ACTION_DOWN,MotionEvent.ACTION_UP)){
            val e=MotionEvent.obtain(down,SystemClock.uptimeMillis(),action,x,y,0);e.source=InputDevice.SOURCE_TOUCHSCREEN
            try{sendPointerSync(e)}finally{e.recycle()};if(action==MotionEvent.ACTION_DOWN)delay(80)
        };waitForIdleSync()
    }
    private suspend fun tapFixture(web: WebView,selector: String) {
        require(selector in setOf("#fixture-input","#fixture-login","#fixture-close","#fixture-hide-file"))
        val point=JSONArray(kotlinx.serialization.json.Json.parseToJsonElement(evaluate(web,"""(function(){var e=document.querySelector(${JsonPrimitive(selector)});if(!e)return null;e.scrollIntoView({block:'center'});var r=e.getBoundingClientRect();return JSON.stringify([r.left+r.width/2,r.top+r.height/2]);})()""")).jsonPrimitive.content)
        val xy=onMain { val p=IntArray(2);web.getLocationOnScreen(p);@Suppress("DEPRECATION") val scale=web.scale;floatArrayOf(p[0]+point.getDouble(0).toFloat()*scale,p[1]+point.getDouble(1).toFloat()*scale) }
        pointer(xy[0],xy[1])
    }
    private suspend fun evaluate(web: WebView,expression: String): String = withTimeout(8_000) { withContext(Dispatchers.Main) {
        suspendCancellableCoroutine { value -> web.evaluateJavascript("""(function(){if(window.__muxImportUxFixture!=='synthetic-import-ux-v1')return null;return ($expression);})()""") { raw -> if(value.isActive)value.resume(raw.orEmpty()) } }
    } }
    private suspend fun <T> onMain(block: () -> T): T = withContext(Dispatchers.Main) { block() }
    private suspend fun until(seconds: Long=35,condition: suspend () -> Boolean) { withTimeout(seconds*1000){while(!condition())delay(150)} }
}
