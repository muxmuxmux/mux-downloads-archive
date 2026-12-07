package io.most.app

import android.app.Activity
import android.app.Application
import android.app.Instrumentation
import android.content.Intent
import android.database.sqlite.SQLiteDatabase
import android.os.Build
import android.os.Bundle
import android.os.SystemClock
import android.provider.Settings
import android.view.InputDevice
import android.view.MotionEvent
import android.webkit.WebView
import io.most.shared.AccountExportGuide
import java.net.HttpURLConnection
import java.net.URL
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
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Synthetic-only regression for provider buttons that ignore programmatic clicks. Requires an
 * independently egress-denied rooted disposable AVD, fresh fictional seed and loopback TLS.
 * This runner does not configure a device, start real providers or read authentication fields.
 * Its pointer events are instrumented; they are not human or live-provider verification.
 */
class ProviderFileGestureInstrumentation : Instrumentation() {
    private lateinit var args: Bundle
    private var activity: Activity? = null
    private var checkpoint = "synthetic-safety"
    private val stopped = AtomicBoolean(false)
    private val destroyed = AtomicBoolean(false)
    private var lifecycleApplication: Application? = null
    private val lifecycleCallbacks = object : Application.ActivityLifecycleCallbacks {
        override fun onActivityCreated(value: Activity, state: Bundle?) = Unit
        override fun onActivityStarted(value: Activity) = Unit
        override fun onActivityResumed(value: Activity) = Unit
        override fun onActivityPaused(value: Activity) = Unit
        override fun onActivitySaveInstanceState(value: Activity, state: Bundle) = Unit
        override fun onActivityStopped(value: Activity) { if (value === activity) stopped.set(true) }
        override fun onActivityDestroyed(value: Activity) { if (value === activity) destroyed.set(true) }
    }
    private val mode get() = args.getString("mode") ?: "trusted-required"
    private val action get() = args.getString("action") ?: "recover"
    private val owner = "fixture-messenger"
    private val name = "Alice Facebook Fixture"
    private val origin = "https://accountscenter.facebook.com"

    override fun onCreate(arguments: Bundle?) { args = arguments ?: Bundle(); start() }

    override fun onStart() {
        val report = Bundle()
        var result = Activity.RESULT_CANCELED
        try {
            runBlocking { withTimeout(130_000L) { verify() } }
            result = Activity.RESULT_OK
            report.putString("result", "passed")
            report.putString("mode", mode)
            report.putString("action", action)
            report.putString("evidence", if (action == "early-native")
                "synthetic precollection and callback-boundary injection; actual bounded native 1-of-7 receipt, not a native file callback"
                else if (action in setOf("native-close", "native-background"))
                "synthetic already-dispatched native part read; same Core process kept alive; no durable-worker or process-death claim"
                else "synthetic seven-part production-WebView gesture instrumentation")
        } catch (error: Throwable) {
            report.putString("result", "failed")
            report.putString("failure_class", error.javaClass.simpleName)
            report.putString("checkpoint", checkpoint)
            report.putString("failure_location", error.stackTrace.filter { it.className.startsWith("io.most.app.") }
                .take(4).joinToString(";") { "${it.className.substringAfterLast('.')}.${it.methodName}:${it.lineNumber}" })
        } finally {
            runOnMainSync {
                activity?.takeUnless { it.isFinishing }?.finish()
                lifecycleApplication?.unregisterActivityLifecycleCallbacks(lifecycleCallbacks)
            }
        }
        finish(result, report)
    }

    private suspend fun verify() {
        require(args.getString("fixture") == "synthetic-file-gesture")
        require(args.getString("egress") == "verified-denied")
        require(mode in setOf("trusted-required", "disabled-first"))
        require(action in setOf("recover", "timeout", "late-duplicate", "native-close", "native-background", "early-native"))
        if (action in setOf("native-close", "native-background")) require(mode == "trusted-required")
        require(Build.HARDWARE in setOf("ranchu", "goldfish") || Build.FINGERPRINT.contains("emulator"))
        require(Runtime.getRuntime().exec(arrayOf("getprop", "ro.kernel.qemu")).inputStream.bufferedReader()
            .use { it.readText().trim() } == "1")
        require(Runtime.getRuntime().exec(arrayOf("getprop", "ro.boot.qemu.avd_name")).inputStream.bufferedReader()
            .use { it.readText().trim() } == "MuxProviderGesture684")
        // The harness independently verifies kernel IPv4/IPv6 egress denial. A virtual
        // default network can be present so Android's resolver serves loopback hosts.
        val allowed = setOf("fixture-messenger", "fixture-instagram", "fixture-linkedin", "messenger:75310001",
            "instagram:96320002", "linkedin:fixture-member", "tracking:device", "androidcontacts:device")
        val file = targetContext.filesDir.resolve("most/most.db")
        require(file.isFile)
        SQLiteDatabase.openDatabase(file.path, null, SQLiteDatabase.OPEN_READONLY).use { db ->
            db.rawQuery("SELECT id,network FROM most_account", null).use { rows ->
                var found = false
                while (rows.moveToNext()) {
                    require(rows.getString(0) in allowed)
                    if (rows.getString(0) == owner && rows.getString(1) == "messenger") found = true
                }
                require(found)
            }
        }
        checkpoint = "synthetic-host-mapping"
        require(java.io.File("/system/etc/hosts").readText().contains("accountscenter.facebook.com"))
        checkpoint = "synthetic-loopback-stats"
        require(stats().getString("mode") == mode)
        require(count(stats(), "create") == 0)
        if (action in setOf("native-close", "native-background")) {
            require(stats().getInt("range_delay_ms") in 2_000..2_500)
            require(count(stats(), "range-start") == 0)
            onMain {
                lifecycleApplication = targetContext.applicationContext as Application
                lifecycleApplication!!.registerActivityLifecycleCallbacks(lifecycleCallbacks)
            }
        }
        onMain { AndroidCore.ensureStarted(targetContext) }
        require(collections().isEmpty())
        onMain { WebView(targetContext).apply { clearCache(true); destroy() } }
        checkpoint = "root-ready"
        activity = startActivitySync(Intent(targetContext, AccountExportBrowserActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK).putExtra("guide", AccountExportGuide.Facebook.name)
            .putExtra("account_id", owner).putExtra("account_name", name).putExtra("mode", "Check"))
        val web = onMain { AccountExportBrowserActivity::class.java.getDeclaredField("web").run {
            isAccessible = true; get(activity) as WebView
        } }
        until { evaluate(web, "window.__muxUnifiedFixture==='synthetic-unified-export-v1'&&typeof showFiles==='function'&&(typeof window.__muxArchiveGestureToken==='string'||typeof window.__muxExportListGestureToken==='string')") == "true" }
        if (evaluate(web, "typeof window.__muxExportListGestureToken==='string'") == "true") {
            val info = uiAutomation.serviceInfo
            info.flags = info.flags or android.accessibilityservice.AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS
            uiAutomation.serviceInfo = info
            until {
                uiAutomation.clearCache()
                fun ready(node: android.view.accessibility.AccessibilityNodeInfo): Boolean {
                    val bounds = android.graphics.Rect()
                    node.getBoundsInScreen(bounds)
                    val ingest = node.viewIdResourceName?.contains("provider-export-ingest-") == true ||
                        node.text?.toString() == "Ingest" || node.contentDescription?.toString() == "Ingest"
                    return (ingest && node.isEnabled && node.isVisibleToUser && !bounds.isEmpty) ||
                        (0 until node.childCount).any { node.getChild(it)?.let(::ready) == true }
                }
                uiAutomation.rootInActiveWindow?.let(::ready) == true
            }
        }
        val start = SystemClock.elapsedRealtime()
        tap(web, "#download-archive")
        checkpoint = "verified-seven-file-descendant"
        until { evaluate(web, "document.querySelectorAll('#files li').length===7&&getComputedStyle(document.getElementById('files')).display!=='none'") == "true" }
        if (mode == "disabled-first") {
            until { onMain { run().phase != ExportRunPhase.Saving } }
            require(collections().all { it.int("completed_parts") == 0 && it.long("imported_at") == 0L })
            require(count(stats(), "range") == 0 && count(stats(), "create") == 0)
            require(onMain { run().status.isNotBlank() && !run().status.contains("No exports", true) })
            checkpoint = "disabled-file-explicit-limitation-no-success"
            return
        }
        until { count(stats(), "programmatic-ignored", 1) >= 1 }
        checkpoint = "same-file-manual-continuation-within-bound"
        until(9) {
            onMain { run().phase == ExportRunPhase.AwaitDownload &&
                run().status.contains("file 1", true) && run().status.contains("Download", true) }
        }
        require(SystemClock.elapsedRealtime() - start < 12_000L)
        val beforeKey = onMain { requireNotNull(pending(web).collection).key }
        require(onMain { pending(web).collection?.page?.parts?.size == 7 && pending(web).collection?.completed?.isEmpty() == true })
        require(collections().isEmpty())
        require(count(stats(), "range") == 0)
        require(onMain { pending(web).selectedPart == 1 && pending(web).uncertainPart == 1 })
        if (action == "early-native") {
            checkpoint = "synthetic-precollection-native-boundary"
            onMain {
                val entry = pending(web)
                val selection = requireNotNull(entry.fileSelection)
                entry.observedFiles = selection.page
                entry.collection = null
                selection.collection = null
                require(MetaReadyPickup.queueVisibleDownload(web, entry.download,
                    ArchiveDownloadSignal("$origin/fixture-parts/part-1.zip", web.settings.userAgentString)))
                run().continueImport()
            }
            until(15) { count(stats(), "range-start", 1) > 0 }
            require(onMain {
                val entry = pending(web)
                require(entry.collection?.page?.parts?.size == 7 && entry.readingPart)
                !MetaReadyPickup.queueVisibleDownload(web, entry.download,
                    ArchiveDownloadSignal("$origin/fixture-parts/part-1.zip", web.settings.userAgentString))
            })
            until(20) { collections().singleOrNull()?.int("completed_parts") == 1 }
            val partial = collections().single()
            require(partial.int("part_count") == 7 && partial.long("imported_at") == 0L && partial.string("state") == "partial")
            require(count(stats(), "range", 1) == 1 && count(stats(), "range", 2) == 0 && count(stats(), "create") == 0)
            checkpoint = "precollection-partial-and-active-duplicate-rejected"
            return
        }
        checkpoint = "different-file-denied-before-handoff"
        tap(web, "#files li:nth-child(2) button")
        delay(500)
        require(count(stats(), "selection", 2) == 0 && count(stats(), "range", 2) == 0)
        require(collections().isEmpty())
        if (action == "timeout") {
            checkpoint = "timeout-keeps-exact-file-guidance"
            delay(21_000)
            require(onMain { run().phase == ExportRunPhase.AwaitDownload &&
                run().status.contains("file 1", true) && run().status.contains("Download", true) })
            require(collections().isEmpty())
            require(count(stats(), "range") == 0 && count(stats(), "create") == 0)
            checkpoint = "timeout-verified"
            return
        }
        checkpoint = "native-same-file-one-receipt"
        tap(web, "#files li:nth-child(1) button")
        if (action in setOf("native-close", "native-background")) {
            verifyDispatchedReadAfterLifecycle(beforeKey)
            return
        }
        until { collections().singleOrNull()?.int("completed_parts") == 1 }
        val partial = collections().single()
        require(partial.int("part_count") == 7 && partial.long("imported_at") == 0L && partial.string("state") == "partial")
        require(parts(partial).single { it.int("index") == 1 }.long("imported_at") > 0L)
        require(parts(partial).filter { it.int("index") != 1 }.all { it.long("imported_at") == 0L })
        require(count(stats(), "selection", 1) == 1)
        require(count(stats(), "range", 1) > 0 && count(stats(), "create") == 0)
        require(onMain { activity?.isFinishing == false })
        val beforeReads = count(stats(), "range", 1)
        checkpoint = "completed-file-retap-dedup"
        tap(web, "#files li:nth-child(1) button")
        delay(600)
        require(collections().single() == partial)
        require(count(stats(), "selection", 1) == 1 && count(stats(), "range", 1) == beforeReads)
        require(count(stats(), "create") == 0)
        if (action == "late-duplicate") {
            checkpoint = "synthetic-late-callback-no-extra-receipt"
            // Simulate a late duplicate signal at the production receiver boundary. This is not
            // claimed as a new native WebView callback or a human/provider gesture.
            require(onMain { pending(web).download.trySend(ArchiveDownloadSignal(
                "$origin/fixture-parts/part-1.zip", "MuxSyntheticLateCallback",
            )).isSuccess })
            until(8) { onMain { run().phase != ExportRunPhase.Saving } }
            val after = collections().single()
            require(after.int("completed_parts") == 1 && after.long("imported_at") == 0L)
            require(parts(after).single { it.int("index") == 1 }.long("imported_at") ==
                parts(partial).single { it.int("index") == 1 }.long("imported_at"))
            require(parts(after).filter { it.int("index") != 1 }.all { it.long("imported_at") == 0L })
            require(count(stats(), "create") == 0)
        }
        if (action == "late-duplicate") {
            checkpoint = "retired-signal-cannot-block-next-native-file"
            for (index in listOf(2, 3)) {
                tap(web, "#files li:nth-child($index) button")
                until(15) { collections().single().int("completed_parts") == index }
                until(5) { onMain { run().phase == ExportRunPhase.AwaitDownload } }
                require(count(stats(), "selection", index) == 1 && count(stats(), "range", index) == 1)
                require(count(stats(), "programmatic-ignored", index) == 0)
            }
            val resumed = collections().single()
            require(resumed.long("imported_at") == 0L && resumed.int("completed_parts") == 3)
            require(parts(resumed).single { it.int("index") == 1 }.long("imported_at") ==
                parts(partial).single { it.int("index") == 1 }.long("imported_at"))
            require(count(stats(), "range", 1) == beforeReads && count(stats(), "create") == 0)
        }
        checkpoint = "verified"
    }

    private suspend fun verifyDispatchedReadAfterLifecycle(key: String) {
        checkpoint = "native-range-dispatched-before-lifecycle"
        val process = android.os.Process.myPid()
        until(15) { count(stats(), "range-start", 1) > 0 }
        // The delayed native Range request has reached the server, but its response and
        // durable receipt must still be pending when the Activity is stopped/destroyed.
        require(count(stats(), "range", 1) == 0)
        require(databaseCollection(key).int("completed_parts") == 0)
        requireNoOtherFileNetwork(stats())
        if (action == "native-close") {
            checkpoint = "activity-destroyed-during-native-read"
            onMain { requireNotNull(activity).finish() }
            until(10) { destroyed.get() && onMain { activity?.isDestroyed == true } }
        } else {
            checkpoint = "activity-stopped-during-native-read"
            onMain { require(requireNotNull(activity).moveTaskToBack(true)) }
            until(10) { stopped.get() }
            require(onMain { activity?.isDestroyed == false })
        }
        require(databaseCollection(key).int("completed_parts") == 0)
        checkpoint = "actual-database-receipt-after-lifecycle"
        // Read the SQLite receipt directly. Do not restart Core or call any browser/UI
        // continuation after backgrounding/closing the Activity.
        until(75) { databaseCollection(key).int("completed_parts") == 1 }
        val partial = databaseCollection(key)
        require(partial.int("part_count") == 7 && partial.string("state") == "partial" && partial.long("imported_at") == 0L)
        val first = parts(partial).single { it.int("index") == 1 }
        require(first.string("state") == "imported" && first.long("imported_at") > 0L)
        require(first.string("content_digest").matches(Regex("[a-f0-9]{64}")))
        require(parts(partial).filter { it.int("index") != 1 }.all { it.long("imported_at") == 0L })
        require(android.os.Process.myPid() == process)
        val evidence = stats()
        require(count(evidence, "range", 1) > 0 && count(evidence, "selection", 1) == 1)
        requireNoOtherFileNetwork(evidence)
        delay(600)
        require(databaseCollection(key) == partial)
        requireNoOtherFileNetwork(stats())
        checkpoint = "native-dispatched-read-lifecycle-verified"
    }

    private fun requireNoOtherFileNetwork(evidence: JSONObject) {
        val rows = evidence.getJSONArray("requests")
        for (i in 0 until rows.length()) {
            val row = rows.getJSONObject(i)
            if (row.getString("kind") in setOf("selection", "range-start", "range", "zip") && row.getInt("part") > 1)
                require(row.getInt("count") == 0)
            require(row.getString("method") !in setOf("POST", "PUT", "PATCH", "DELETE"))
        }
        require(count(evidence, "create") == 0)
    }

    private suspend fun databaseCollection(key: String): JsonObject = withContext(Dispatchers.IO) {
        require(key.matches(Regex("[a-f0-9]{64}")))
        val file = targetContext.filesDir.resolve("most/most.db")
        SQLiteDatabase.openDatabase(file.path, null, SQLiteDatabase.OPEN_READONLY).use { database ->
            database.rawQuery("SELECT value FROM most_source_state WHERE account_id=? AND key=?",
                arrayOf("file-import/$owner", "file_import/provider_archive/$key")).use { row ->
                require(row.moveToFirst())
                kotlinx.serialization.json.Json.parseToJsonElement(row.getString(0)).jsonObject
            }
        }
    }

    private fun run(): AccountExportRun = AccountExportBrowserActivity::class.java.getDeclaredField("exportRun").run {
        isAccessible = true; get(activity) as AccountExportRun
    }
    @Suppress("UNCHECKED_CAST")
    private fun pending(web: WebView): MetaReadyPickup.Pending = MetaReadyPickup::class.java.getDeclaredField("bound").run {
        isAccessible = true
        (get(MetaReadyPickup) as Map<WebView, MetaReadyPickup.Pending>)[web] ?: error("missing synthetic binding")
    }
    private suspend fun collections(): List<JsonObject> =
        (AndroidCore.call("directory.archive_history", buildJsonObject { put("account_id", owner) }) as JsonArray)
            .map { it.jsonObject }.filter { it.int("part_count") > 0 }
    private fun parts(row: JsonObject) = (row["parts"] as JsonArray).map { it.jsonObject }
    private fun JsonObject.string(k: String) = this[k]?.jsonPrimitive?.content.orEmpty()
    private fun JsonObject.int(k: String) = string(k).toIntOrNull() ?: 0
    private fun JsonObject.long(k: String) = string(k).toLongOrNull() ?: 0L
    private suspend fun stats(): JSONObject = withContext(Dispatchers.IO) {
        // Admin counters use an explicit loopback socket, independently of the production
        // WebView resolver. Normal certificate-chain and HTTPS peer-name checks remain on.
        val plain = java.net.Socket()
        plain.connect(java.net.InetSocketAddress("127.0.0.1", 443), 5_000)
        val tls = (javax.net.ssl.SSLSocketFactory.getDefault() as javax.net.ssl.SSLSocketFactory)
            .createSocket(plain, "accountscenter.facebook.com", 443, true) as javax.net.ssl.SSLSocket
        tls.use { socket ->
            socket.soTimeout = 5_000
            val params = socket.sslParameters
            params.endpointIdentificationAlgorithm = "HTTPS"
            socket.sslParameters = params
            socket.startHandshake()
            socket.outputStream.write(("GET /fixture-stats HTTP/1.1\r\n" +
                "Host: accountscenter.facebook.com\r\n" +
                "X-Mux-Fixture-Operator: local-controlled-probe\r\nConnection: close\r\n\r\n").toByteArray())
            socket.outputStream.flush()
            val result = java.io.ByteArrayOutputStream()
            val buffer = ByteArray(4_096)
            while (true) {
                val n = socket.inputStream.read(buffer)
                if (n < 0) break
                require(result.size() + n <= 65_536)
                result.write(buffer, 0, n)
            }
            val response = result.toString("UTF-8")
            require(response.startsWith("HTTP/1.1 200 ") || response.startsWith("HTTP/1.0 200 "))
            require(response.contains("\r\n\r\n"))
            JSONObject(response.substringAfter("\r\n\r\n")).also {
                require(it.getString("fixture") == "synthetic-unified-export-v1" && it.getString("provider") == "Facebook")
            }
        }
    }
    private fun count(stats: JSONObject, kind: String, part: Int? = null): Int {
        val rows = stats.getJSONArray("requests")
        return (0 until rows.length()).sumOf { i -> rows.getJSONObject(i).let {
            if (it.getString("kind") == kind && (part == null || it.getInt("part") == part)) it.getInt("count") else 0
        } }
    }
    private suspend fun tap(web: WebView, selector: String) {
        require(selector in setOf("#download-archive", "#files li:nth-child(1) button", "#files li:nth-child(2) button", "#files li:nth-child(3) button"))
        val raw = evaluate(web, """(function(){if(window.__muxUnifiedFixture!=='synthetic-unified-export-v1')return null;
var e=document.querySelector(${JsonPrimitive(selector)});if(!e)return null;e.scrollIntoView({block:'center'});var r=e.getBoundingClientRect();
if(!r.width||!r.height)return null;return JSON.stringify([r.left+r.width/2,r.top+r.height/2]);})()""")
        val point = JSONArray(kotlinx.serialization.json.Json.parseToJsonElement(raw).jsonPrimitive.content)
        val xy = onMain {
            val screen = IntArray(2); web.getLocationOnScreen(screen)
            @Suppress("DEPRECATION") val scale = web.scale
            floatArrayOf(screen[0] + point.getDouble(0).toFloat() * scale, screen[1] + point.getDouble(1).toFloat() * scale)
        }
        val down = SystemClock.uptimeMillis()
        for (action in listOf(MotionEvent.ACTION_DOWN, MotionEvent.ACTION_UP)) {
            val e = MotionEvent.obtain(down, SystemClock.uptimeMillis(), action, xy[0], xy[1], 0);e.source=InputDevice.SOURCE_TOUCHSCREEN
            try { sendPointerSync(e) } finally { e.recycle() }
            if(action==MotionEvent.ACTION_DOWN)delay(80)
        }
        waitForIdleSync()
    }
    private suspend fun evaluate(web: WebView, script: String): String = withContext(Dispatchers.Main) {
        suspendCancellableCoroutine { c -> web.evaluateJavascript(script) { raw -> if(c.isActive)c.resume(raw.orEmpty()) } }
    }
    private suspend fun <T> onMain(block: () -> T): T = withContext(Dispatchers.Main) { block() }
    private suspend fun until(seconds: Long = 35, block: suspend () -> Boolean) {
        withTimeout(seconds * 1000) { while(!block())delay(150) }
    }
}
