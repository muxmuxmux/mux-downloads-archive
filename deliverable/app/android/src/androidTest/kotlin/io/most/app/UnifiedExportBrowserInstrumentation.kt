package io.most.app

import android.accessibilityservice.AccessibilityServiceInfo
import android.app.Activity
import android.app.Instrumentation
import android.content.Intent
import android.database.sqlite.SQLiteDatabase
import android.graphics.Rect
import android.os.Build
import android.os.Bundle
import android.os.SystemClock
import android.view.InputDevice
import android.view.MotionEvent
import android.view.accessibility.AccessibilityNodeInfo
import android.webkit.CookieManager
import android.webkit.WebView
import io.most.shared.AccountExportGuide
import java.io.ByteArrayOutputStream
import java.io.File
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
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import org.json.JSONArray
import org.json.JSONObject
import kotlin.coroutines.resume

/**
 * Opt-in synthetic-only end-to-end runner for the unified native export list. The host must
 * independently verify an egress-denied disposable rooted AVD and install its isolated fixture
 * trust before launch. This runner never changes device settings, trust, proxy or account data.
 *
 * Native and WebView pointer events below are instrumentation, not a human/live-provider claim.
 * Use a fresh fictional seed for each action. Fixture GET counters distinguish observing or
 * retrying from the separately confirmed synthetic export POST.
 */
class UnifiedExportBrowserInstrumentation : Instrumentation() {
    private lateinit var args: Bundle
    private var activity: Activity? = null
    private var checkpoint = "synthetic-safety"
    private var fixtureVerified = false
    private val guide get() = AccountExportGuide.valueOf(args.getString("provider") ?: "Facebook")
    private val mode get() = args.getString("mode") ?: if (guide == AccountExportGuide.LinkedIn) "ready" else "normal7"
    private val action get() = args.getString("action") ?: "observe"
    private val owner get() = when (guide) {
        AccountExportGuide.Facebook -> "fixture-messenger"
        AccountExportGuide.Instagram -> "fixture-instagram"
        AccountExportGuide.LinkedIn -> "fixture-linkedin"
    }
    private val name get() = "Alice ${guide.provider} Fixture"
    private val origin get() = when (guide) {
        AccountExportGuide.Facebook -> "https://accountscenter.facebook.com"
        AccountExportGuide.Instagram -> "https://accountscenter.instagram.com"
        AccountExportGuide.LinkedIn -> "https://www.linkedin.com"
    }
    private val modes = setOf("ready", "normal7", "spa-password", "empty", "pending", "unavailable",
        "unknown-labels", "moved-labels", "ambiguous", "unsupported-version", "old-ready", "fetch500",
        "ingested", "dedup", "no_ranges", "changed_account", "changed_archive", "trusted-required", "disabled-first",
        "empty-canonical", "empty-orphan", "pending-control", "pending-status")

    override fun onCreate(arguments: Bundle?) {
        args = arguments ?: Bundle()
        start()
    }

    override fun onStart() {
        val report = Bundle()
        var code = Activity.RESULT_CANCELED
        try {
            runBlocking { withTimeout(240_000L) { verify() } }
            report.putString("result", "passed")
            report.putString("provider", guide.name)
            report.putString("mode", mode)
            report.putString("action", action)
            report.putString("evidence", "synthetic unified-list instrumentation; no live provider or human QA")
            code = Activity.RESULT_OK
        } catch (error: Throwable) {
            report.putString("result", "failed")
            report.putString("failure_class", error.javaClass.simpleName)
            report.putString("checkpoint", checkpoint)
            report.putBoolean("guidance_tag_present", findTag("provider-export-guidance") != null)
            report.putBoolean("visible_password_guidance", nativeGuidanceText().contains("password", true))
            report.putBoolean("chrome_password_guidance", nativeChromeText().contains("password", true))
            report.putBoolean("account_verified", (activity as? AccountExportBrowserActivity)?.accountVerified == true)
            val listing = (activity as? AccountExportBrowserActivity)?.exportList
            report.putString("listing_state", listing?.state?.name)
            report.putString("listing_issue", listing?.issue)
            report.putInt("listing_entries", listing?.entries?.size ?: 0)
            report.putInt("native_ingest_controls", ingestControls().size)
            if (fixtureVerified) runCatching {
                val image = uiAutomation.takeScreenshot()
                if (image != null) targetContext.filesDir.resolve("synthetic-export-failure.png").outputStream().use {
                    image.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, it)
                }
            }

            runCatching { runBlocking { onMain {
                val current = AccountExportBrowserActivity::class.java.getDeclaredField("exportRun").run {
                    isAccessible = true; get(activity) as? AccountExportRun
                }
                report.putBoolean("model_password_guidance", current?.status?.contains("password", true) == true)
                report.putString("model_phase", current?.phase?.name)
                report.putString("page_phase", AccountExportBrowserActivity::class.java.getDeclaredMethod("getPageLoad").run {
                    isAccessible = true; invoke(activity).toString()
                })
                val progress = AccountExportBrowserActivity::class.java.getDeclaredMethod("getForegroundProgress").run {
                    isAccessible = true; invoke(activity) as? String
                }
                report.putBoolean("progress_password_guidance", progress?.contains("password", true) == true)
            } } }
            report.putString("failure_location", error.stackTrace.filter { it.className.startsWith("io.most.app.") }
                .take(4).joinToString(";") { "${it.className.substringAfterLast('.')}.${it.methodName}:${it.lineNumber}" })
        } finally {
            runOnMainSync { activity?.takeUnless { it.isFinishing }?.finish() }
        }
        finish(code, report)
    }

    private suspend fun verify() {
        require(args.getString("fixture") == "synthetic-unified-export-list")
        val service = uiAutomation.serviceInfo
        service.flags = service.flags or AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS
        uiAutomation.serviceInfo = service
        require(mode in modes)
        require(action in setOf("observe", "ingest", "manual", "request", "retry", "dedup", "request-after-failure"))
        require(args.getString("egress") == "verified-denied")
        require(Build.HARDWARE in setOf("ranchu", "goldfish") || Build.FINGERPRINT.contains("emulator"))
        val qemu = Runtime.getRuntime().exec(arrayOf("getprop", "ro.kernel.qemu"))
            .inputStream.bufferedReader().use { it.readText().trim() }
        require(qemu == "1")
        require(Runtime.getRuntime().exec(arrayOf("getprop", "ro.boot.qemu.avd_name"))
            .inputStream.bufferedReader().use { it.readText().trim() } == "MuxProviderGesture684")
        // The host separately verifies IPv4 and IPv6 kernel egress denial before launch.
        // A virtual default network may remain present for Android's production resolver.
        val host = origin.removePrefix("https://")
        require(File("/system/etc/hosts").readLines().any { line ->
            val fields = line.substringBefore('#').trim().split(Regex("\\s+"))
            fields.firstOrNull() == "127.0.0.1" && host in fields.drop(1)
        })
        val allowed = setOf("fixture-messenger", "fixture-instagram", "fixture-linkedin", "messenger:75310001",
            "instagram:96320002", "linkedin:fixture-member", "tracking:device", "androidcontacts:device")
        val db = targetContext.filesDir.resolve("most/most.db")
        require(db.isFile)
        SQLiteDatabase.openDatabase(db.path, null, SQLiteDatabase.OPEN_READONLY).use { database ->
            database.rawQuery("SELECT id,network FROM most_account", null).use { rows ->
                var found = false
                while (rows.moveToNext()) {
                    require(rows.getString(0) in allowed)
                    if (rows.getString(0) == owner && rows.getString(1) == guide.network) found = true
                }
                require(found)
            }
            // Instagram's web identity must be the stored original IGID, not its distinct EIMU.
            if (guide == AccountExportGuide.Instagram) database.rawQuery(
                "SELECT metadata FROM user_login WHERE bridge_id='instagram' AND id='96320002'", null,
            ).use { rows -> require(rows.moveToFirst() && JSONObject(rows.getString(0)).getString("igid") == "75310002") }
        }
        val initial = fixtureStats()
        require(initial.getString("fixture") == "synthetic-unified-export-v1")
        require(initial.getString("provider") == guide.provider && initial.getString("mode") == mode)
        require(createCount(initial) == 0)
        require(requestAttemptCount(initial) == 0)
        fixtureVerified = true
        onMain { AndroidCore.ensureStarted(targetContext) }
        require(importedHistory().isEmpty())
        onMain { WebView(targetContext).apply { clearCache(true); destroy() } }
        checkpoint = "unified-activity"
        activity = startActivitySync(Intent(targetContext, AccountExportBrowserActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            .putExtra("guide", guide.name).putExtra("account_id", owner)
            .putExtra("account_name", name).putExtra("mode", "Check"))
        val web = onMain { AccountExportBrowserActivity::class.java.getDeclaredField("web").run {
            isAccessible = true
            get(activity) as WebView
        } }
        until { evaluate(web, "window.__muxUnifiedFixture==='synthetic-unified-export-v1'") == "true" }
        val cookies = onMain { CookieManager.getInstance().getCookie(guide.url).orEmpty() }
        val expectedCookie = when (guide) {
            AccountExportGuide.Facebook -> "c_user=75310001"
            AccountExportGuide.Instagram -> "ds_user_id=75310002"
            AccountExportGuide.LinkedIn -> "li_at=mux-fixture-linkedin"
        }
        require(expectedCookie in cookies.split(';').map(String::trim))
        checkpoint = "native-export-list"
        until { nativeListText().isNotBlank() }
        if (action == "observe" || action == "retry") {
            verifyObservedState()
            if (action == "retry") {
                repeat(3) {
                    val refresh = findTag("provider-export-refresh")
                    if (refresh != null) tapNative(refresh) else onMain { web.reload() }
                    until { evaluate(web, "window.__muxUnifiedFixture==='synthetic-unified-export-v1'") == "true" }
                    verifyObservedState()
                }
            }
            require(createCount(fixtureStats()) == 0)
            require(requestAttemptCount(fixtureStats()) == 0)
            require(importedHistory().isEmpty())
            assertSameOpenWebView(web)
            checkpoint = "observed-without-create"
            return
        }
        if (action == "request-after-failure") {
            require(guide == AccountExportGuide.LinkedIn && mode == "fetch500")
            checkpoint = "failed-download-without-new-request"
            until { ingestControls().singleOrNull()?.isEnabled == true }
            tapNative(ingestControls().single())
            until { fixtureStats().getJSONArray("requests").let { rows ->
                (0 until rows.length()).map(rows::getJSONObject).any {
                    it.getString("kind") == "provider-error" && it.getInt("status") == 500 && it.getInt("count") > 0
                }
            } }
            until { nativeGuidanceText().contains("prepare the download", true) }
            require(importedHistory().isEmpty() && requestAttemptCount(fixtureStats()) == 0)
        }
        if (action == "request" || action == "request-after-failure") {
            checkpoint = "request-row-is-not-submission"
            tapTag("provider-export-request")
            until { findTag("provider-export-confirm-request") != null }
            require(createCount(fixtureStats()) == 0)
            require(requestAttemptCount(fixtureStats()) == 0)
            checkpoint = "explicit-confirmed-synthetic-request"
            tapTag("provider-export-confirm-request")
            until { createCount(fixtureStats()) == 1 }
            require(requestAttemptCount(fixtureStats()) == 1)
            onMain { web.reload() }
            until { evaluate(web, "window.__muxUnifiedFixture==='synthetic-unified-export-v1'") == "true" }
            require(createCount(fixtureStats()) == 1)
            require(requestAttemptCount(fixtureStats()) == 1)
            require(importedHistory().isEmpty())
            assertSameOpenWebView(web)
            checkpoint = "request-created-once"
            return
        }
        checkpoint = "ready-ingest-authorization"
        until { ingestControls().singleOrNull()?.isEnabled == true }
        require(ingestControls().size == 1)
        val rowControl = ingestControls().single()
        val selectedProviderDate = onMain { (activity as AccountExportBrowserActivity).exportList?.entries?.singleOrNull()?.providerDate }
        if (action == "manual") tapFixture(web, "#download-archive") else tapNative(rowControl)
        if (mode == "spa-password") {
            checkpoint = "password-stays-on-provider"
            until { evaluate(web, "getComputedStyle(document.getElementById('challenge')).visibility==='visible'") == "true" }
            until { nativeGuidanceText().contains("password", ignoreCase = true) ||
                nativeGuidanceText().contains("confirm", ignoreCase = true) }
            val partial = importedHistory()
            require(partial.none { it["state"]?.jsonPrimitive?.content == "complete" })
            // Fixture button never reads, fills or submits a password value.
            tapFixture(web, "#challenge button")
            until { evaluate(web, "getComputedStyle(document.getElementById('files')).display!=='none'") == "true" }
            tapFixture(web, "#files li:nth-child(2) button")
        }
        checkpoint = "durable-receipt-retained-webview"
        until(100) { importedHistory().isNotEmpty() && nativeListText().contains("Imported", ignoreCase = true) }
        assertSameOpenWebView(web)
        require(createCount(fixtureStats()) == 0)
        require(requestAttemptCount(fixtureStats()) == 0)
        val before = importedHistory()
        if (guide != AccountExportGuide.LinkedIn) {
            require(before.any { it["part_count"]?.jsonPrimitive?.content == "7" &&
                it["completed_parts"]?.jsonPrimitive?.content == "7" &&
                it["requested"]?.jsonPrimitive?.content == selectedProviderDate && !selectedProviderDate.isNullOrBlank() })
            val stats = fixtureStats()
            for (part in 1..7) require(stats.getJSONArray("requests").let { rows ->
                (0 until rows.length()).map(rows::getJSONObject).any { row ->
                    row.getString("kind") == "range" && row.optInt("part") == part && row.getInt("count") > 0
                }
            })
        }
        val beforeReads = rangeCount(fixtureStats())
        if (action == "dedup") {
            checkpoint = "completed-part-dedup"
            if (guide != AccountExportGuide.LinkedIn) tapFixture(web, "#files > button")
            tapFixture(web, "#download-archive")
            delay(1200)
            require(importedHistory() == before)
            require(rangeCount(fixtureStats()) == beforeReads)
            require(createCount(fixtureStats()) == 0)
            require(requestAttemptCount(fixtureStats()) == 0)
            assertSameOpenWebView(web)
        }
        checkpoint = "verified"
    }

    private suspend fun verifyObservedState() {
        val expected = when (mode) {
            "empty", "empty-canonical" -> "No exports"
            "empty-orphan" -> if (guide == AccountExportGuide.LinkedIn) null else "No exports"
            "pending", "pending-control", "pending-status" -> "Processing"
            "unavailable" -> "Unavailable"
            "unknown-labels", "ambiguous", "unsupported-version" -> null
            else -> "Ready"
        }
        until {
            val text = nativeListText()
            if (expected != null) text.contains(expected, ignoreCase = true)
            else text.isNotBlank() && !text.contains("No exports", ignoreCase = true) &&
                listOf("recogn", "ambiguous", "unsupported", "review", "couldn’t be verified", "couldn't be verified")
                    .any { text.contains(it, ignoreCase = true) }
        }
        if (expected == "Ready") require(ingestControls().size == 1)
        if (expected == null) require(ingestControls().isEmpty())
    }

    private suspend fun assertSameOpenWebView(original: WebView) {
        require(onMain { activity?.isFinishing == false && activity?.isDestroyed == false })
        require(onMain { AccountExportBrowserActivity::class.java.getDeclaredField("web").run {
            isAccessible = true
            get(activity) === original
        } })
    }

    private suspend fun importedHistory() =
        (AndroidCore.call("directory.archive_history", buildJsonObject { put("account_id", owner) }) as JsonArray)
            .map { it.jsonObject }.filter { (it["imported_at"]?.jsonPrimitive?.content?.toLongOrNull() ?: 0L) > 0L }

    private suspend fun fixtureStats(): JSONObject = withContext(Dispatchers.IO) {
        // Admin counters bypass DNS only for this explicit loopback connection. Production
        // WebView and Core networking stay unchanged. Default CA and HTTPS peer checks stay on.
        val host = origin.removePrefix("https://")
        Socket().use { plain ->
            plain.connect(InetSocketAddress("127.0.0.1", 443), 5_000)
            val factory = SSLSocketFactory.getDefault() as SSLSocketFactory
            (factory.createSocket(plain, host, 443, true) as SSLSocket).use { socket ->
                socket.soTimeout = 5_000
                val parameters = socket.sslParameters
                parameters.endpointIdentificationAlgorithm = "HTTPS"
                socket.sslParameters = parameters
                socket.startHandshake()
                socket.outputStream.write(("GET /fixture-stats HTTP/1.1\r\n" +
                    "Host: $host\r\n" +
                    "X-Mux-Fixture-Operator: local-controlled-probe\r\n" +
                    "Connection: close\r\n\r\n").toByteArray(Charsets.US_ASCII))
                socket.outputStream.flush()
                val result = ByteArrayOutputStream()
                val buffer = ByteArray(4_096)
                while (true) {
                    val read = socket.inputStream.read(buffer)
                    if (read < 0) break
                    require(result.size() + read <= 65_536)
                    result.write(buffer, 0, read)
                }
                val response = result.toString("UTF-8")
                require(response.startsWith("HTTP/1.1 200 ") || response.startsWith("HTTP/1.0 200 "))
                require(response.contains("\r\n\r\n"))
                JSONObject(response.substringAfter("\r\n\r\n")).also {
                    require(it.getString("fixture") == "synthetic-unified-export-v1")
                    require(it.getString("provider") == guide.provider)
                }
            }
        }
    }

    private fun createCount(stats: JSONObject): Int = count(stats, "create")
    private fun requestAttemptCount(stats: JSONObject): Int {
        val rows = stats.getJSONArray("requests")
        return (0 until rows.length()).sumOf { i -> rows.getJSONObject(i).let { row ->
            if (row.getString("method") in setOf("POST", "PUT", "PATCH", "DELETE")) row.getInt("count") else 0
        } }
    }
    private fun rangeCount(stats: JSONObject): Int = count(stats, "range")
    private fun count(stats: JSONObject, kind: String): Int {
        val rows = stats.getJSONArray("requests")
        return (0 until rows.length()).sumOf { i -> rows.getJSONObject(i).let { if (it.getString("kind") == kind) it.getInt("count") else 0 } }
    }

    private fun nativeChromeText(): String = nodes().filter { node ->
        var ancestor: AccessibilityNodeInfo? = node
        var web = false
        while (ancestor != null) {
            if (ancestor.className?.contains("WebView") == true) web = true
            ancestor = ancestor.parent
        }
        node.isVisibleToUser && !web
    }.mapNotNull { it.text?.toString() }.joinToString("\n")
    private fun nativeGuidanceText(): String = nativeTextWithin("provider-export-guidance")
    private fun nativeTextWithin(tag: String): String {
        val bar = findTag(tag) ?: return ""
        val bounds = Rect().also(bar::getBoundsInScreen)
        return nodes().filter { node ->
            val child = Rect().also(node::getBoundsInScreen)
            node.isVisibleToUser && !child.isEmpty && bounds.contains(child)
        }.mapNotNull { it.text?.toString() }.joinToString("\n")
    }
    private fun nativeListText(): String = nativeTextWithin("provider-export-list")
    private fun ingestControls(): List<AccessibilityNodeInfo> {
        val all = nodes()
        val tagged = all.filter { it.viewIdResourceName?.substringAfterLast('/')?.startsWith("provider-export-ingest-") == true }
        return tagged.ifEmpty { all.filter { it.isVisibleToUser && it.text?.toString() == "Ingest" } }
    }
    private fun findTag(tag: String): AccessibilityNodeInfo? = nodes().firstOrNull {
        it.viewIdResourceName == tag || it.viewIdResourceName?.substringAfterLast('/') == tag
    }
    private fun nodes(): List<AccessibilityNodeInfo> {
        uiAutomation.clearCache()
        val root = uiAutomation.rootInActiveWindow ?: return emptyList()
        val out = mutableListOf<AccessibilityNodeInfo>()
        fun visit(n: AccessibilityNodeInfo) {
            out += n
            repeat(n.childCount) { n.getChild(it)?.let(::visit) }
        }
        visit(root)
        return out
    }
    private fun subtreeText(root: AccessibilityNodeInfo): String {
        val parts = mutableListOf<String>()
        fun visit(n: AccessibilityNodeInfo) {
            n.text?.toString()?.let(parts::add)
            n.contentDescription?.toString()?.let(parts::add)
            repeat(n.childCount) { n.getChild(it)?.let(::visit) }
        }
        visit(root)
        return parts.joinToString("\n")
    }
    private suspend fun tapTag(tag: String) {
        until { findTag(tag)?.let { it.isEnabled && it.isVisibleToUser } == true }
        tapNative(requireNotNull(findTag(tag)))
    }
    private suspend fun tapNative(node: AccessibilityNodeInfo) {
        val bounds = Rect()
        node.getBoundsInScreen(bounds)
        require(!bounds.isEmpty)
        pointer(bounds.exactCenterX(), bounds.exactCenterY())
    }
    private suspend fun pointer(x: Float, y: Float) {
        val down = SystemClock.uptimeMillis()
        for (action in listOf(MotionEvent.ACTION_DOWN, MotionEvent.ACTION_UP)) {
            val event = MotionEvent.obtain(down, SystemClock.uptimeMillis(), action, x, y, 0)
            event.source = InputDevice.SOURCE_TOUCHSCREEN
            try { sendPointerSync(event) } finally { event.recycle() }
            if (action == MotionEvent.ACTION_DOWN) delay(80)
        }
        waitForIdleSync()
    }
    private suspend fun tapFixture(web: WebView, selector: String) {
        require(selector in setOf("#download-archive", "#challenge button", "#files li:nth-child(2) button", "#files > button"))
        val raw = evaluate(web, """(function(){
 if(window.__muxUnifiedFixture!=='synthetic-unified-export-v1')return null;
 var e=document.querySelector(${JsonPrimitive(selector)});if(!e)return null;
 e.scrollIntoView({block:'center'});var r=e.getBoundingClientRect();if(!r.width||!r.height)return null;
 return JSON.stringify([r.left+r.width/2,r.top+r.height/2]);
})()""")
        val encoded = kotlinx.serialization.json.Json.parseToJsonElement(raw).jsonPrimitive.content
        val point = JSONArray(encoded)
        val xy = onMain {
            val screen = IntArray(2); web.getLocationOnScreen(screen)
            @Suppress("DEPRECATION") val scale = web.scale
            floatArrayOf(screen[0] + point.getDouble(0).toFloat() * scale, screen[1] + point.getDouble(1).toFloat() * scale)
        }
        pointer(xy[0], xy[1])
    }
    private suspend fun evaluate(web: WebView, script: String): String = withContext(Dispatchers.Main) {
        suspendCancellableCoroutine { continuation ->
            web.evaluateJavascript(script) { raw -> if (continuation.isActive) continuation.resume(raw.orEmpty()) }
        }
    }
    private suspend fun <T> onMain(block: () -> T): T = withContext(Dispatchers.Main) { block() }
    private suspend fun until(seconds: Long = 40, condition: suspend () -> Boolean) {
        withTimeout(seconds * 1000) { while (!condition()) delay(180) }
    }
}
