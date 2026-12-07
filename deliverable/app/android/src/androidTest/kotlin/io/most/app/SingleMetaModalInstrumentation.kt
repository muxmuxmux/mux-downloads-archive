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
import android.webkit.WebView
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
 * Opt-in synthetic regression for a one-file Instagram dialog over a still-visible ready card.
 * Uses public Android APIs and reflection over fields already present in 908b0fce, so the same
 * test APK can establish a failing baseline and a corrected production-WebView result.
 * No provider credentials, test identity bypass, manual download signals or native imports are
 * injected. The only scripted fault is a finite four-second renderer delay in missing-reply.
 */
class SingleMetaModalInstrumentation : Instrumentation() {
    private lateinit var args: Bundle
    private var activity: Activity? = null
    private var checkpoint = "synthetic-safety"
    private var syntheticEvidenceVerified = false
    private val owner = "fixture-instagram"
    private val name = "Alice Instagram Fixture"
    private val host = "accountscenter.instagram.com"
    private val origin = "https://accountscenter.instagram.com"
    private val mode get() = args.getString("mode") ?: "ig-single-modal-overlay"
    private val action get() = args.getString("action") ?: "recover"
    private val modes = setOf("ig-single-modal-overlay", "ig-single-modal-delayed-root",
        "ig-single-modal-changed-account", "ig-single-modal-changed-archive", "ig-delivery-one",
        "ig-delivery-two", "ig-delivery-wrong-host", "ig-delivery-redirect",
        "ig-auto-two", "ig-auto-anchor", "ig-auto-blocked")
    private val delivery get() = mode.startsWith("ig-delivery-")
    private val partCount get() = if (mode == "ig-delivery-two") 2 else 1

    override fun onCreate(arguments: Bundle?) { args = arguments ?: Bundle(); start() }
    override fun onStart() {
        val report = Bundle()
        var result = Activity.RESULT_CANCELED
        try {
            runBlocking { withTimeout(150_000L) { verify() } }
            report.putString("result", "passed")
            report.putString("mode", mode)
            report.putString("action", action)
            report.putString("evidence", "synthetic one-file modal; native pointer and bounded Core receipt; not live-provider or human QA")
            result = Activity.RESULT_OK
        } catch (error: Throwable) {
            report.putString("result", "failed")
            report.putString("failure_class", error.javaClass.simpleName)
            report.putString("checkpoint", checkpoint)
            report.putString("failure_location", error.stackTrace.filter { it.className.startsWith("io.most.app.") }
                .take(4).joinToString(";") { "${it.className.substringAfterLast('.')}.${it.methodName}:${it.lineNumber}" })
            if (syntheticEvidenceVerified) runCatching { runBlocking { withTimeout(3_000L) {
                report.putString("phase", onMain { runCatching { phase() }.getOrNull() }.orEmpty())
                report.putBoolean("visible_Verifying", nativeText().contains("Verifying", true))
                report.putInt("public_pending_zero", pendingGhostCount(history()))
                val counters = stats()
                report.putInt("programmatic_ignored_1", count(counters, "programmatic-ignored", 1))
                report.putInt("selection_1", count(counters, "selection", 1))
                report.putInt("range_start_1", count(counters, "range-start", 1))
                report.putInt("range_1", count(counters, "range", 1))
            } } }.onFailure { report.putBoolean("failure_aggregate_unavailable", true) }
        } finally { runOnMainSync { activity?.takeUnless { it.isFinishing }?.finish() } }
        finish(result, report)
    }

    private suspend fun verify() {
        require(args.getString("fixture") == "synthetic-single-meta-modal")
        require(args.getString("egress") == "verified-denied")
        require(mode in modes && action in setOf("recover", "missing-reply", "changed-account", "changed-archive", "wrong-host", "redirect", "automatic"))
        require((action == "automatic") == mode.startsWith("ig-auto-"))
        require(Build.HARDWARE in setOf("ranchu", "goldfish") || Build.FINGERPRINT.contains("emulator"))
        require(property("ro.kernel.qemu") == "1" && property("ro.boot.qemu.avd_name") == "MuxProviderGesture684")
        require(java.io.File("/system/etc/hosts").readText().contains(host))
        val allowed = setOf("fixture-messenger", "fixture-instagram", "fixture-linkedin", "messenger:75310001",
            "instagram:96320002", "linkedin:fixture-member", "tracking:device", "androidcontacts:device")
        val database = targetContext.filesDir.resolve("most/most.db")
        SQLiteDatabase.openDatabase(database.path, null, SQLiteDatabase.OPEN_READONLY).use { db ->
            db.rawQuery("SELECT id FROM most_account", null).use { rows -> while (rows.moveToNext()) require(rows.getString(0) in allowed) }
            db.rawQuery("SELECT metadata FROM user_login WHERE bridge_id='instagram' AND id='96320002'", null).use { rows ->
                require(rows.moveToFirst() && JSONObject(rows.getString(0)).getString("igid") == "75310002")
            }
        }
        val initial = stats()
        require(initial.getString("mode") == mode && mutationAttempts(initial) == 0)
        syntheticEvidenceVerified = true
        if (action in setOf("recover", "missing-reply")) require(initial.getInt("range_delay_ms") in 1_500..2_500)
        val service = uiAutomation.serviceInfo
        service.flags = service.flags or AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS
        uiAutomation.serviceInfo = service
        onMain { AndroidCore.ensureStarted(targetContext) }
        require(history().none { it.long("imported_at") > 0L })
        onMain { WebView(targetContext).apply { clearCache(true); destroy() } }
        activity = startActivitySync(Intent().setClassName(targetContext, "io.most.app.AccountExportBrowserActivity")
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK).putExtra("guide", "Instagram")
            .putExtra("account_id", owner).putExtra("account_name", name).putExtra("mode", "Check"))
        val web = onMain { field(requireNotNull(activity), "web") as WebView }
        checkpoint = "verified-root-ready-before-modal"
        until { evaluate(web, "window.__muxUnifiedFixture==='synthetic-unified-export-v1'&&typeof showSingleFiles==='function'&&(typeof window.__muxArchiveGestureToken==='string'||typeof window.__muxExportListGestureToken==='string')") == "true" }
        if (evaluate(web, "typeof window.__muxExportListGestureToken==='string'") == "true") until {
            onMain { verifiedAccount() } && nodes().any(::enabledIngest)
        }
        if (action == "automatic") {
            verifyAutomatic(web)
            return
        }
        tap(web, "#download-archive")
        checkpoint = "single-modal-native-file-selection"
        until(12) { count(stats(), "programmatic-ignored", 1) >= 1 }
        until { evaluate(web, "document.documentElement.dataset.fixtureRootReturned==='true'&&getComputedStyle(document.getElementById('single-files')).display!=='none'&&getComputedStyle(document.getElementById('ready')).display!=='none'") == "true" }
        checkpoint = "exact-one-file-recovery"
        until(8) { onMain { phase() == "AwaitDownload" } && exactFileGuidance() }
        val original = onMain { binding(web) }
        val originalHistory = history()
        requireNoPendingGhosts(originalHistory)
        require(count(stats(), "selection", 0) == 1 && count(stats(), "selection", 1) == 0)
        require(count(stats(), "range-start", 1) == 0 && mutationAttempts(stats()) == 0)

        if (action in setOf("changed-account", "changed-archive")) {
            checkpoint = "changed-modal-identity-is-rejected"
            val hook = if (action == "changed-account") "fixtureChangeAccount" else "fixtureChangeArchive"
            require(evaluate(web, "$hook(),true") == "true")
            val marker = if (action == "changed-account") "fixtureAccountChanged" else "fixtureArchiveChanged"
            until { evaluate(web, "document.documentElement.dataset.$marker==='true'") == "true" }
            tap(web, "#single-file-download")
            delay(700)
            require(count(stats(), "selection", 1) == 0 && count(stats(), "zip", 1) == 0 && count(stats(), "range-start", 1) == 0)
            require(history().none { it.long("imported_at") > 0L })
            requireNoPendingGhosts(history())
            require(mutationAttempts(stats()) == 0)
            checkpoint = "changed-modal-rejected-without-callback"
            return
        }

        if (action == "missing-reply") {
            checkpoint = "finite-renderer-late-reply-recovery"
            // Delay this fixture renderer only; do not crash it, change TLS, alter account
            // verification, or manufacture a WebView callback. A reply after the production
            // two-second deadline must not leave five-minute Verifying guidance.
            onMain { web.evaluateJavascript("""(function(){if(window.__muxUnifiedFixture!=='synthetic-unified-export-v1')return;
var deadline=Date.now()+4000;while(Date.now()<deadline){};return true;})()""", null) }
            onMain { continueImport() }
            until(4) { exactFileGuidance() && onMain { phase() != "Saving" } }
            assertSameBinding(web, original)
            requireNoPendingGhosts(history())
            until(8) { evaluate(web, "window.__muxUnifiedFixture==='synthetic-unified-export-v1'") == "true" }
        } else {
            checkpoint = "same-bound-modal-retry"
            onMain { continueImport() }
            until(5) { exactFileGuidance() }
        }
        // Repeated Continue on the already-bound pickup must not create a new anonymous
        // collection, reselect the root archive, or issue another programmatic file attempt.
        repeat(2) { onMain { continueImport() }; delay(250); assertSameBinding(web, original) }
        require(history() == originalHistory)
        requireNoPendingGhosts(history())
        require(count(stats(), "selection", 0) == 1 && count(stats(), "programmatic-ignored", 1) == 1)
        require(exactFileGuidance())

        if (action == "wrong-host" || action == "redirect") {
            checkpoint = "denied-delivery-handoff"
            tap(web, "#single-file-download")
            until(8) { count(stats(), "selection", 1) == 1 }
            if (action == "redirect") until(8) { count(stats(), "delivery-redirect", 1) == 1 }
            delay(700)
            val rejected = stats()
            require(count(rejected, "range-start", 1) == 0 && count(rejected, "zip", 1) == 0)
            require(count(rejected, "redirect-followed", 1) == 0 && count(rejected, "unexpected-delivery", 1) == 0)
            require(history().none { it.long("imported_at") > 0L })
            require(mutationAttempts(rejected) == 0)
            return
        }

        checkpoint = "native-single-file-callback-and-progress"
        tap(web, "#single-file-download")
        until(15) { count(stats(), "range-start", 1) > 0 }
        until(3) {
            val visible = nativeText()
            (visible.contains("Reading file 1", true) || visible.contains("0 of 1 archive files", true)) &&
                !visible.contains("Verifying", true)
        }
        if (partCount == 2) {
            checkpoint = "next-exact-delivery-part"
            until(35) { history().any { it.int("completed_parts") == 1 && it.int("part_count") == 2 } &&
                onMain { phase() == "AwaitDownload" } }
            val before = stats()
            tap(web, "#single-file-download")
            delay(500)
            require(count(stats(), "range-start", 1) == count(before, "range-start", 1))
            tap(web, "#second-file-download")
            until(15) { count(stats(), "range-start", 2) > 0 }
        }
        checkpoint = "single-durable-bounded-receipt"
        until(60) { history().count { it.int("completed_parts") == partCount && it.int("part_count") == partCount } == 1 }
        val complete = history().single { it.int("completed_parts") == partCount && it.int("part_count") == partCount }
        require(complete.string("state") == "complete")
        val parts = complete["parts"] as JsonArray
        require(parts.size == partCount && parts.all { it.jsonObject.long("imported_at") > 0L &&
            it.jsonObject.string("content_digest").matches(Regex("[a-f0-9]{64}")) })
        val final = stats()
        require(count(final, "selection", 0) == 1 && count(final, "selection", 1) == 1)
        if (delivery) {
            for (index in 1..partCount) {
                require(count(final, "range", index) > 0 && count(final, "zip", index) == 0)
                require(count(final, "unexpected-delivery", index) == 0)
            }
        } else require(count(final, "zip", 1) == 1)
        require(mutationAttempts(final) == 0)
        requireNoPendingGhosts(history())
        require(onMain { activity?.isFinishing == false && field(requireNotNull(activity), "web") === web })
        checkpoint = "verified"
    }

    private data class Binding(val entry: Any, val operation: String, val collection: String?)
    private fun binding(web: WebView): Binding {
        val type = Class.forName("io.most.app.MetaReadyPickup")
        val instance = type.getDeclaredField("INSTANCE").get(null)
        val values = type.getDeclaredField("bound").apply { isAccessible = true }.get(instance) as Map<*, *>
        val entry = values[web] ?: error("missing fixture pickup")
        val evidence = requireNotNull(field(entry, "evidence"))
        val collection = field(entry, "collection")
        return Binding(entry, field(evidence, "operationKey") as String, collection?.let { field(it, "key") as String })
    }
    private suspend fun assertSameBinding(web: WebView, expected: Binding) {
        val actual = onMain { binding(web) }
        require(actual.entry === expected.entry && actual.operation == expected.operation && actual.collection == expected.collection)
    }
    private fun field(value: Any, name: String): Any? = value.javaClass.getDeclaredField(name).apply { isAccessible = true }.get(value)
    private fun verifiedAccount(): Boolean =
        (field(requireNotNull(activity), "accountVerified\$delegate") as? androidx.compose.runtime.State<*>)?.value == true
    private fun runObject(): Any = requireNotNull(field(requireNotNull(activity), "exportRun"))
    private fun phase(): String = runObject().javaClass.getMethod("getPhase").invoke(runObject()).toString()
    private fun continueImport() { runObject().javaClass.getMethod("continueImport").invoke(runObject()) }
    private fun exactFileGuidance(): Boolean = nativeText().let {
        it.contains("file 1", true) && it.contains("of $partCount", true) && !it.contains("Verifying", true)
    }
    private fun pendingGhostCount(rows: List<JsonObject>): Int = rows.count { row ->
        row.int("part_count") > 0 && row.int("completed_parts") == 0 && row.long("imported_at") == 0L &&
            (row["parts"] as? JsonArray).orEmpty().all {
                it.jsonObject.string("state") == "pending" && it.jsonObject.long("imported_at") == 0L
            }
    }
    private fun requireNoPendingGhosts(rows: List<JsonObject>) { require(pendingGhostCount(rows) == 0) }

    private suspend fun history(): List<JsonObject> =
        (AndroidCore.call("directory.archive_history", buildJsonObject { put("account_id", owner) }) as JsonArray).map { it.jsonObject }
    private fun JsonObject.string(key: String) = this[key]?.jsonPrimitive?.content.orEmpty()
    private fun JsonObject.int(key: String) = string(key).toIntOrNull() ?: 0
    private fun JsonObject.long(key: String) = string(key).toLongOrNull() ?: 0L
    private fun property(key: String) = Runtime.getRuntime().exec(arrayOf("getprop", key)).inputStream.bufferedReader().use { it.readText().trim() }
    private suspend fun stats(): JSONObject = withContext(Dispatchers.IO) {
        Socket().use { plain ->
            plain.connect(InetSocketAddress("127.0.0.1", 443), 5_000)
            ((SSLSocketFactory.getDefault() as SSLSocketFactory).createSocket(plain, host, 443, true) as SSLSocket).use { tls ->
                tls.soTimeout = 5_000
                val parameters = tls.sslParameters; parameters.endpointIdentificationAlgorithm = "HTTPS"; tls.sslParameters = parameters
                tls.startHandshake()
                tls.outputStream.write(("GET /fixture-stats HTTP/1.1\r\nHost: $host\r\nX-Mux-Fixture-Operator: local-controlled-probe\r\nConnection: close\r\n\r\n").toByteArray(Charsets.US_ASCII));tls.outputStream.flush()
                val output = java.io.ByteArrayOutputStream(); val buffer = ByteArray(4096)
                while(true) { val n=tls.inputStream.read(buffer);if(n<0)break;require(output.size()+n<=65536);output.write(buffer,0,n) }
                val response=output.toString("UTF-8");require(response.startsWith("HTTP/1.1 200 ")||response.startsWith("HTTP/1.0 200 "))
                require(response.contains("\r\n\r\n"));JSONObject(response.substringAfter("\r\n\r\n")).also {
                    require(it.getString("fixture")=="synthetic-unified-export-v1"&&it.getString("provider")=="Instagram")
                }
            }
        }
    }
    private fun count(stats: JSONObject, kind: String, part: Int): Int = stats.getJSONArray("requests").let { rows ->
        (0 until rows.length()).sumOf { i -> rows.getJSONObject(i).let { if(it.getString("kind")==kind&&it.getInt("part")==part)it.getInt("count")else 0 } }
    }
    private fun mutationAttempts(stats: JSONObject): Int = stats.getJSONArray("requests").let { rows ->
        (0 until rows.length()).sumOf { i -> rows.getJSONObject(i).let { if(it.getString("method") in setOf("POST","PUT","PATCH","DELETE"))it.getInt("count")else 0 } }
    }
    private fun nodes(): List<AccessibilityNodeInfo> {
        uiAutomation.clearCache()
        val result=mutableListOf<AccessibilityNodeInfo>()
        fun visit(node: AccessibilityNodeInfo) { result+=node;repeat(node.childCount){node.getChild(it)?.let(::visit)} }
        uiAutomation.rootInActiveWindow?.let(::visit);return result
    }
    private suspend fun verifyAutomatic(web: WebView) {
        checkpoint = "mux-import-action"
        val start = boundsHeight("provider-export-pane")
        val importAction = nodes().single { node -> enabledIngest(node) &&
            node.actionList.any { it.id == AccessibilityNodeInfo.ACTION_CLICK } }
        require(importAction.performAction(AccessibilityNodeInfo.ACTION_CLICK))
        val minimum = (64 * targetContext.resources.displayMetrics.density).toInt() - 1
        require(start >= minimum)
        if (mode == "ig-auto-blocked") {
            checkpoint = "one-app-attempt-no-provider-tap"
            until(15) { onMain { phase() == "AwaitDownload" } && nativeText().contains("hasn’t delivered file 1") }
            require(boundsHeight("provider-export-pane") >= minimum)
            require(nativeText().contains("Back to exports") && !nativeText().contains("Tap Download"))
            val final = stats()
            require(count(final, "programmatic-ignored", 1) == 1 && count(final, "range-start", 1) == 0 && mutationAttempts(final) == 0)
            require(history().none { it.long("imported_at") > 0L })
            return
        }
        val expected = if (mode == "ig-auto-two") 2 else 1
        checkpoint = "automatic-active-pane"
        until(25) { nativeText().contains("Reading file 1") }
        require(boundsHeight("provider-export-pane") >= minimum)
        checkpoint = "automatic-durable-receipt"
        lateinit var receipt: JsonObject
        until(45) {
            val row = history().singleOrNull { it.int("completed_parts") == expected && it.int("part_count") == expected && it.long("imported_at") > 0L }
            if (row != null) receipt = row
            row != null
        }
        require((receipt["parts"] as JsonArray).size == expected)
        require(onMain { field(requireNotNull(activity), "web") === web })
        val final = stats()
        for (part in 1..expected) {
            require(count(final, "range-start", part) == 1 && count(final, "full-stream", part) == 1)
            require(count(final, "unexpected-delivery", part) == 0 && count(final, "programmatic-ignored", part) == 0)
            require(count(final, "selection", part) == if (mode == "ig-auto-anchor") 0 else 1)
        }
        require(count(final, "selection", 0) == 1 && mutationAttempts(final) == 0)
        requireNoPendingGhosts(history())
    }

    private fun boundsHeight(tag: String): Int {
        val pane = nodes().singleOrNull { it.viewIdResourceName == tag && it.isVisibleToUser } ?: return -1
        return Rect().also(pane::getBoundsInScreen).height()
    }

    private fun enabledIngest(node: AccessibilityNodeInfo): Boolean {
        val bounds=Rect();node.getBoundsInScreen(bounds)
        return node.isEnabled&&node.isVisibleToUser&&!bounds.isEmpty&&(node.text?.toString() in setOf("Ingest", "Import")||node.contentDescription?.toString()=="Ingest"||node.viewIdResourceName?.contains("provider-export-ingest-")==true)
    }
    private fun nativeText(): String {
        uiAutomation.clearCache()
        val result=mutableListOf<String>()
        fun visit(node: AccessibilityNodeInfo) {
            if(node.className?.toString()=="android.webkit.WebView")return
            if(node.isVisibleToUser){node.text?.toString()?.let(result::add);node.contentDescription?.toString()?.let(result::add)}
            repeat(node.childCount){node.getChild(it)?.let(::visit)}
        }
        uiAutomation.rootInActiveWindow?.let(::visit);return result.joinToString("\n")
    }
    private suspend fun tap(web: WebView, selector: String) {
        require(selector in setOf("#download-archive","#single-file-download", "#second-file-download"))
        val point=JSONArray(kotlinx.serialization.json.Json.parseToJsonElement(evaluate(web,"""(function(){if(window.__muxUnifiedFixture!=='synthetic-unified-export-v1')return null;var e=document.querySelector(${JsonPrimitive(selector)});if(!e)return null;e.scrollIntoView({block:'center'});var r=e.getBoundingClientRect();if(!r.width||!r.height)return null;return JSON.stringify([r.left+r.width/2,r.top+r.height/2]);})()""")).jsonPrimitive.content)
        val xy=onMain { val screen=IntArray(2);web.getLocationOnScreen(screen);@Suppress("DEPRECATION") val scale=web.scale;floatArrayOf(screen[0]+point.getDouble(0).toFloat()*scale,screen[1]+point.getDouble(1).toFloat()*scale) }
        val down=SystemClock.uptimeMillis()
        for(action in listOf(MotionEvent.ACTION_DOWN,MotionEvent.ACTION_UP)){
            val event=MotionEvent.obtain(down,SystemClock.uptimeMillis(),action,xy[0],xy[1],0);event.source=InputDevice.SOURCE_TOUCHSCREEN
            try{sendPointerSync(event)}finally{event.recycle()};if(action==MotionEvent.ACTION_DOWN)delay(80)
        };waitForIdleSync()
    }
    private suspend fun evaluate(web: WebView, script: String): String = withTimeout(8_000) { withContext(Dispatchers.Main) {
        suspendCancellableCoroutine { result -> web.evaluateJavascript(script){raw->if(result.isActive)result.resume(raw.orEmpty())} }
    } }
    private suspend fun <T> onMain(block: () -> T): T = withContext(Dispatchers.Main) { block() }
    private suspend fun until(seconds: Long=35, condition: suspend () -> Boolean) { withTimeout(seconds*1000){while(!condition())delay(150)} }
}
