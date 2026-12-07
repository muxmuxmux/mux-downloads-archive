package io.most.app

import android.app.Activity
import android.app.Instrumentation
import android.content.Intent
import android.database.sqlite.SQLiteDatabase
import android.os.Build
import android.os.Bundle
import android.os.SystemClock
import android.provider.Settings
import android.view.InputDevice
import android.view.MotionEvent
import android.webkit.CookieManager
import android.webkit.WebView
import io.most.shared.AccountExportGuide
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
import kotlin.coroutines.resume

/**
 * Opt-in synthetic-only integration runner. It exercises the installed production Activity,
 * WebView observers, native download callbacks and Core receipts. Pointer events are injected
 * by instrumentation; this does not claim a human gesture or live-provider verification.
 *
 * Run each mode against a freshly restored fictional provider database and matching loopback
 * HTTPS fixture. The host must independently verify the rooted AVD's non-loopback egress deny.
 * This runner never changes TLS trust, proxy, device settings or provider authentication.
 */
class ProviderArchiveInstrumentation : Instrumentation() {
    private lateinit var arguments: Bundle
    private var activity: Activity? = null
    private val linkedIn get() = arguments.getString("fixture") == "synthetic-linkedin-fetch500"
    private val owner get() = if (linkedIn) "fixture-linkedin" else "fixture-messenger"
    private val name get() = if (linkedIn) "Alice LinkedIn Fixture" else "Alice Facebook Fixture"
    private val guide get() = if (linkedIn) AccountExportGuide.LinkedIn else AccountExportGuide.Facebook
    private val url get() = if (linkedIn) "https://www.linkedin.com/mypreferences/m/download-my-data/"
        else "https://accountscenter.facebook.com/info_and_permissions/"
    private val mode get() = arguments.getString("mode", if (linkedIn) "fetch500" else "normal")
    private val modes = setOf("normal", "no_ranges", "changed_account", "changed_archive", "empty_part", "unavailable")

    override fun onCreate(arguments: Bundle?) {
        this.arguments = arguments ?: Bundle()
        start()
    }

    override fun onStart() {
        val report = Bundle()
        var resultCode = Activity.RESULT_CANCELED
        try {
            runBlocking {
                withTimeout(150_000L) { verifyFixture() }
            }
            report.putString("result", "passed")
            report.putString("mode", mode)
            report.putString("evidence", "synthetic production-WebView instrumentation; not live provider or human QA")
            resultCode = Activity.RESULT_OK
        } catch (error: Throwable) {
            // Assertion labels contain only fixed aggregate diagnostics, never account/page data.
            report.putString("result", "failed")
            report.putString("failure_class", error.javaClass.simpleName)
            report.putString("checkpoint", checkpoint)
            report.putString("failure_location", error.stackTrace.filter { it.className.startsWith("io.most.app.") }
                .take(5).joinToString(";") { "${it.className.substringAfterLast('.')}.${it.methodName}:${it.lineNumber}" })

        } finally {
            runOnMainSync { activity?.takeUnless { it.isFinishing }?.finish() }
        }
        finish(resultCode, report)
    }

    private var checkpoint = "safety"
    private suspend fun verifyFixture() {
        require(arguments.getString("fixture") in setOf("synthetic-meta-multipart", "synthetic-linkedin-fetch500"))
        require(if (linkedIn) mode == "fetch500" else mode in modes)
        require(Build.HARDWARE in setOf("ranchu", "goldfish") || Build.FINGERPRINT.contains("emulator"))
        val emulator = Runtime.getRuntime().exec(arrayOf("getprop", "ro.kernel.qemu"))
            .inputStream.bufferedReader().use { it.readText().trim() }
        require(emulator == "1")
        require(Settings.Global.getInt(targetContext.contentResolver, Settings.Global.AIRPLANE_MODE_ON, 0) == 1)
        require(Settings.Global.getInt(targetContext.contentResolver, "wifi_on", 0) == 0)
        val db = targetContext.filesDir.resolve("most/most.db")
        require(db.isFile)
        SQLiteDatabase.openDatabase(db.path, null, SQLiteDatabase.OPEN_READONLY).use { database ->
            database.rawQuery("SELECT id,network FROM most_account", null).use { rows ->
                var found = false
                while (rows.moveToNext()) {
                    val id = rows.getString(0)
                    val network = rows.getString(1)
                    require(id in setOf("fixture-messenger", "fixture-linkedin", "fixture-instagram", "tracking:device", "androidcontacts:device"))
                    if (id == owner && network == guide.network) found = true
                }
                require(found)
            }
        }
        onMain { AndroidCore.ensureStarted(targetContext) }
        require(archiveHistory().none { it.long("imported_at") > 0L })
        require(collections().isEmpty())
        // Fixture modes reuse URLs; cached errors from another mode are unrelated evidence.
        onMain { WebView(targetContext).apply { clearCache(true); destroy() } }
        checkpoint = "provider-ready"
        val intent = Intent(targetContext, AccountExportBrowserActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            .putExtra("guide", guide.name)
            .putExtra("account_id", owner)
            .putExtra("account_name", name)
            .putExtra("mode", "Check")
        activity = startActivitySync(intent)
        val web = onMain {
            AccountExportBrowserActivity::class.java.getDeclaredField("web").run {
                isAccessible = true
                get(activity) as WebView
            }
        }
        if (linkedIn) {
            verifyLinkedInFailure(web)
            return
        }
        until {
            evaluate(web, """!!(document.getElementById('ready')&&typeof showFiles==='function'&&typeof confirmFixture==='function'&&typeof window.__muxArchiveGestureToken==='string')""") == "true"
        }
        require(onMain { web.url == url || web.url == url.removeSuffix("/") })
        require(evaluate(web, "mode===${JsonPrimitive(mode)}") == "true")
        val cookie = onMain { CookieManager.getInstance().getCookie(url).orEmpty() }
        require(cookie.split(';').map(String::trim).containsAll(listOf("c_user=75310001", "xs=mux-fixture-auth")))
        checkpoint = "root-trusted-pointer"
        tapFixture(web, "#ready button")
        if (mode == "no_ranges") {
            until { collections().singleOrNull()?.let { row ->
                row.int("completed_parts") == 0 && parts(row).any { it.string("state") == "ranges" }
            } == true }
            require(status().string("export_state") != "complete")
            checkpoint = "ranges-limitation-without-success"
            return
        }
        checkpoint = "partial-before-confirmation"
        until {
            val rows = collections()
            rows.size == 1 && rows[0].int("completed_parts") == 1 &&
                rows[0].string("state") == "partial" && status().string("export_issue") == "reauth_required"
        }
        val original = collections().single()
        require(original.long("imported_at") == 0L)
        require(parts(original).count { it.string("state") == "imported" } == 1)
        val collectionKey = original.string("key")
        val manifest = original.string("manifest_digest")
        require(onMain { MetaReadyPickup.hasBoundCollection(web) })
        checkpoint = "synthetic-confirmation"
        // Synthetic fixture hook; no password field is read, filled or submitted.
        require(evaluate(web, """typeof confirmFixture==='function'&&(confirmFixture(),true)""") == "true")
        if (mode == "changed_account" || mode == "changed_archive") {
            until {
                val row = collections().singleOrNull()
                val state = status()
                row?.int("completed_parts") == 1 && state.string("export_state") != "complete" &&
                    (state.string("export_issue") in setOf("sign_in", "page", "account") ||
                        state.string("export_detail") in setOf("page", "account"))
            }
            require(collections().single().long("imported_at") == 0L)
            checkpoint = "changed-identity-no-success"
            return
        }
        until {
            evaluate(web, """getComputedStyle(document.getElementById('files')).display!=='none'""") == "true" &&
                status().string("export_issue").isEmpty()
        }
        require(collections().single().string("key") == collectionKey)
        val files = decodeMetaArchiveParts(evaluate(web, MetaArchiveParts.snapshotScript(exportPolicy(guide), name)), guide, name)
        require(files != null && files.parts.size == if (mode == "empty_part") 3 else 2)
        require(metaArchiveManifest(files, currentProfile(web)) == manifest)
        checkpoint = "part-two-trusted-pointer"
        tapFixture(web, "#files li:nth-child(2) button")
        if (mode == "unavailable") {
            until { parts(collections().single()).any { it.string("state") == "unavailable" } }
            require(collections().single().int("completed_parts") == 1)
            require(status().string("export_state") != "complete")
            checkpoint = "unavailable-part-preserves-partial"
            return
        }
        if (mode == "empty_part") {
            until { collections().single().int("completed_parts") == 2 }
            require(collections().single().string("state") == "partial")
            checkpoint = "empty-part-trusted-pointer"
            tapFixture(web, "#files li:nth-child(3) button")
        }
        checkpoint = "complete-collection"
        val expectedCount = if (mode == "empty_part") 3 else 2
        until {
            val row = collections().singleOrNull()
            row?.int("completed_parts") == expectedCount && row.string("state") == "complete" &&
                row.long("imported_at") > 0L && status().string("export_state") == "complete"
        }
        val complete = collections().single()
        require(parts(complete).size == expectedCount)
        require(parts(complete).all { it.long("imported_at") > 0L && it.string("content_digest").matches(Regex("[a-f0-9]{64}")) })
        if (mode == "empty_part") require(parts(complete).single { it.int("index") == 3 }.string("state") == "checked")
        require(status().int("people") == 2)
        checkpoint = "same-part-core-dedup"
        // The Activity may close on completion. Replaying the exact Core import tests durable
        // part dedup without pretending that another human/browser gesture occurred.
        val duplicate = AndroidCore.call("directory.import_ready_archive", buildJsonObject {
            put("account_id", owner)
            put("collection_key", collectionKey)
            put("archive_key", collectionKey)
            put("manifest_digest", manifest)
            put("part_index", 1)
            put("part_count", expectedCount)
            put("url", "https://accountscenter.facebook.com/fixture-parts/part-1.zip")
            put("cookie", "c_user=75310001; xs=mux-fixture-auth")
            put("user_agent", "MuxSyntheticInstrumentation")
            put("incremental", true)
            put("keep_waiting", true)
        }).jsonObject
        require(duplicate.string("status") == "imported")
        require(collections().single() == complete)
        require(status().int("people") == 2)
        checkpoint = "verified"
    }

    private suspend fun verifyLinkedInFailure(web: WebView) {
        checkpoint = "linkedin-ready"
        until {
            evaluate(web, """!!(document.querySelector('h1')?.innerText==='Download my data'&&document.querySelectorAll('button').length===1&&document.querySelector('button')?.innerText==='Download archive'&&typeof window.__muxArchiveGestureToken==='string')""") == "true"
        }
        require(onMain { exportPolicy(guide).acceptsSetup(web.url.orEmpty()) })
        val cookie = onMain { CookieManager.getInstance().getCookie(url).orEmpty() }
        require(cookie.split(';').map(String::trim).containsAll(listOf("li_at=mux-fixture-linkedin", "JSESSIONID=ajax:mui-test")))
        checkpoint = "linkedin-trusted-pointer"
        val started = SystemClock.elapsedRealtime()
        tapFixture(web, "button")
        checkpoint = "linkedin-native-fetch500"
        until(18) {
            evaluate(web, "document.documentElement.dataset.fixtureFailed==='http500'") == "true" &&
                status().let { it.string("export_detail") == "provider_error" || it.string("export_issue") == "provider_error" }
        }
        require(SystemClock.elapsedRealtime() - started < 20_000L)
        require(status().string("export_state") != "complete")
        require(archiveHistory().none { it.long("imported_at") > 0L })
        checkpoint = "linkedin-provider-error-without-receipt"
    }

    private suspend fun currentProfile(web: WebView): String = onMain {
        require(web.url?.startsWith(url.removeSuffix("/")) == true)
        currentMetaSession(guide)?.profile ?: error("synthetic-profile")
    }

    private suspend fun archiveHistory(): List<JsonObject> =
        (AndroidCore.call("directory.archive_history", buildJsonObject { put("account_id", owner) }) as JsonArray)
            .map { it.jsonObject }

    private suspend fun collections(): List<JsonObject> = archiveHistory().filter { it.int("part_count") > 0 }

    private suspend fun status(): JsonObject =
        AndroidCore.call("directory.import_status", buildJsonObject { put("account_id", owner) }).jsonObject

    private fun parts(row: JsonObject): List<JsonObject> =
        (row["parts"] as? JsonArray).orEmpty().map { it.jsonObject }

    private fun JsonObject.string(key: String): String = this[key]?.jsonPrimitive?.content.orEmpty()
    private fun JsonObject.int(key: String): Int = string(key).toIntOrNull() ?: 0
    private fun JsonObject.long(key: String): Long = string(key).toLongOrNull() ?: 0L

    private suspend fun until(seconds: Long = 35, condition: suspend () -> Boolean) {
        withTimeout(seconds * 1000) {
            while (!condition()) delay(150)
        }
    }

    private suspend fun evaluate(web: WebView, script: String): String = withContext(Dispatchers.Main) {
        suspendCancellableCoroutine { continuation ->
            web.evaluateJavascript(script) { raw -> if (continuation.isActive) continuation.resume(raw.orEmpty()) }
        }
    }

    private suspend fun <T> onMain(block: () -> T): T = withContext(Dispatchers.Main) { block() }

    private suspend fun tapFixture(web: WebView, selector: String) {
        require(if (linkedIn) selector == "button" else selector in setOf("#ready button", "#files li:nth-child(2) button", "#files li:nth-child(3) button"))
        val guard = if (linkedIn)
            "location.hostname!=='www.linkedin.com'||document.querySelectorAll('button').length!==1||document.querySelector('button')?.innerText!=='Download archive'"
        else "typeof showFiles!=='function'||typeof confirmFixture!=='function'"
        var encoded: String? = null
        until {
            val raw = evaluate(web, """(function(){
 if($guard)return null;
 var e=document.querySelector(${JsonPrimitive(selector)});if(!e)return null;
 e.scrollIntoView({block:'center'});var r=e.getBoundingClientRect();
 if(r.width<=0||r.height<=0)return null;
 return JSON.stringify([r.left+r.width/2,r.top+r.height/2]);
})()""")
            encoded = runCatching { (kotlinx.serialization.json.Json.parseToJsonElement(raw) as JsonPrimitive).content }
                .getOrNull()?.takeIf { it.startsWith("[") }
            encoded != null
        }
        val point = JSONArray(encoded!!)
        val coordinates = onMain {
            @Suppress("DEPRECATION")
            val scale = web.scale
            floatArrayOf(point.getDouble(0).toFloat() * scale, point.getDouble(1).toFloat() * scale)
        }
        val start = SystemClock.uptimeMillis()
        for (action in listOf(MotionEvent.ACTION_DOWN, MotionEvent.ACTION_UP)) {
            onMain {
                val event = MotionEvent.obtain(start, SystemClock.uptimeMillis(), action, coordinates[0], coordinates[1], 0)
                event.source = InputDevice.SOURCE_TOUCHSCREEN
                try { web.dispatchTouchEvent(event) } finally { event.recycle() }
            }
            if (action == MotionEvent.ACTION_DOWN) delay(80)
        }
        waitForIdleSync()
    }
}
