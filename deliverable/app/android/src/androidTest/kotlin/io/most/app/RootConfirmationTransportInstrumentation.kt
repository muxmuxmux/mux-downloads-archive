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

/** Opt-in synthetic root/visible-confirmation rejected-navigation regression.
 * Observes actual native WebView diagnostics and preserves account/origin guards.
 * No password input is inspected or filled; no native callback/import is injected.
 */
class RootConfirmationTransportInstrumentation : Instrumentation() {
    private lateinit var args: Bundle
    private var activity: Activity? = null
    private var checkpoint = "synthetic-safety"
    private var syntheticEvidenceVerified = false
    private val owner = "fixture-instagram"
    private val name = "Alice Instagram Fixture"
    private val host = "accountscenter.instagram.com"
    private val origin = "https://accountscenter.instagram.com"
    private val mode get() = args.getString("mode") ?: "root-rejected"
    private val evidence = Bundle()
    override fun onCreate(arguments: Bundle?) { args=arguments?:Bundle();start() }
    override fun onStart() {
        var result=Activity.RESULT_CANCELED
        try {
            runBlocking { withTimeout(210_000L) { verify() } }
            evidence.putString("result","passed");result=Activity.RESULT_OK
        } catch(error:Throwable) {
            evidence.putString("result","failed")
            evidence.putString("failure_class",error.javaClass.simpleName)
            evidence.putString("checkpoint",checkpoint)
            evidence.putString("failure_location",error.stackTrace.filter {it.className.startsWith("io.most.app.")}.take(3).joinToString(";"){"${it.methodName}:${it.lineNumber}"})
        } finally {runOnMainSync {activity?.takeUnless{it.isFinishing}?.finish()}}
        evidence.putString("mode",mode);finish(result,evidence)
    }
    private suspend fun verify() {
        require(args.getString("fixture")=="synthetic-root-confirmation")
        require(args.getString("egress")=="verified-denied")
        require(mode in setOf("root-rejected","confirmation-rejected"))
        require(property("ro.kernel.qemu")=="1"&&property("ro.boot.qemu.avd_name")=="MuxProviderGesture684")
        val database=targetContext.filesDir.resolve("most/most.db")
        SQLiteDatabase.openDatabase(database.path,null,SQLiteDatabase.OPEN_READONLY).use {db ->
            db.rawQuery("SELECT id FROM most_account",null).use {rows ->while(rows.moveToNext())require(rows.getString(0) in setOf("fixture-messenger","fixture-instagram","fixture-linkedin","messenger:75310001","instagram:96320002","linkedin:fixture-member","tracking:device","androidcontacts:device"))}
            db.rawQuery("SELECT metadata FROM user_login WHERE bridge_id='instagram' AND id='96320002'",null).use {rows ->require(rows.moveToFirst()&&JSONObject(rows.getString(0)).getString("igid")=="75310002")}
        }
        require(stats().getString("mode")==mode)
        syntheticEvidenceVerified=true
        onMain {AndroidCore.ensureStarted(targetContext)}
        val originalHistory=history()
        require(originalHistory.none{it.long("imported_at")>0||it.int("part_count")>0})
        onMain {WebView(targetContext).apply{clearCache(true);destroy()}}
        activity=startActivitySync(Intent().setClassName(targetContext,"io.most.app.AccountExportBrowserActivity").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK).putExtra("guide","Instagram").putExtra("account_id",owner).putExtra("account_name",name).putExtra("mode","Check"))
        val web=onMain{field(requireNotNull(activity),"web") as WebView}
        checkpoint="verified-root"
        until {evaluate(web,"window.__muxHandoffContrast==='synthetic-root-confirmation-v1'&&typeof window.__muxExportListGestureToken==='string'")=="true"&&onMain{verifiedAccount()}&&nodes().any(::enabledIngest)}
        val fingerprint=onMain{providerBrowserSessionFingerprint(io.most.shared.AccountExportGuide.Instagram)}
        require(fingerprint!=null)
        val scope=if(mode=="root-rejected")"Root" else "Confirmation"
        val priorDiagnostics=diagnosticCount(scope)
        tap(web,"#download-archive")
        if(mode=="confirmation-rejected") {
            checkpoint="visible-synthetic-password-bound-confirmation"
            until(15){onMain{MetaReadyPickup.confirmationKind(web)=="password"}&&evaluate(web,"document.querySelector('#fixture-password').style.display==='block'")=="true"}
            val expected=onMain{binding(web)}
            require(count(stats(),"confirmation",0)==0)
            // No password is read or entered: this fictional provider's trusted Continue only
            // exercises navigation after its visible challenge. It is not a reauth proof.
            tap(web,"#fixture-continue")
            checkpoint="confirmation-rejected-diagnostic"
            until(8){diagnosticCount(scope)>priorDiagnostics}
            assertSameBinding(web,expected)
            require(onMain{MetaReadyPickup.confirmationKind(web)=="password"})
        } else {
            checkpoint="root-rejected-diagnostic"
            until(8){diagnosticCount(scope)>priorDiagnostics}
        }
        delay(1_200)
        checkpoint="rejected-origin-account-and-zero-transfer"
        onMain {
            val location=android.net.Uri.parse(web.url.orEmpty())
            require(location.scheme=="https"&&location.host==host)
            require(field(requireNotNull(activity),"web")===web)
            require(verifiedAccount()&&providerBrowserSessionFingerprint(io.most.shared.AccountExportGuide.Instagram)==fingerprint)
            require(MetaReadyPickup.fileSelection(web)==null)
        }
        val final=stats()
        require(count(final,"root",0)==1)
        require(count(final,"confirmation",0)==if(mode=="confirmation-rejected")1 else 0)
        val metadata=final.getJSONArray("metadata")
        fun trustedHandler(kind: String) = (0 until metadata.length()).any { index ->
            metadata.getJSONObject(index).let { it.optString("kind")==kind&&it.optBoolean("trusted") }
        }
        require(trustedHandler("root"))
        if(mode=="confirmation-rejected") require(trustedHandler("confirmation"))
        require(count(final,"attachment",0)==0&&count(final,"range",0)==0&&mutationAttempts(final)==0)
        require(history().none{it.long("imported_at")>0||it.int("part_count")>0})
        evidence.putString("diagnostic_scope",scope)
        evidence.putString("diagnostic_class","AboutBlank")
        evidence.putBoolean("same_origin_account_preserved",true)
        evidence.putBoolean("zero_native_archive_reads_receipts_requests",true)
        evidence.putString("evidence","synthetic native root/confirmation navigation rejection; no credentials entered; no live transport claim")
        checkpoint="verified"
    }

    private suspend fun diagnosticCount(scope: String): Int = withContext(Dispatchers.IO) {
        require(syntheticEvidenceVerified&&scope in setOf("Root","Confirmation"))
        // Read the log buffer without clearing it. Only exact fixed-enum lines are counted;
        // arbitrary log text, URL components and provider context never enter test output.
        val pattern=Regex("instagram browser destination rejected scope="+scope+" class=AboutBlank gesture=(true|false) redirect=(true|false)")
        uiAutomation.executeShellCommand("logcat -d -v raw -s MuxProviderExport:I").use { descriptor ->
            android.os.ParcelFileDescriptor.AutoCloseInputStream(descriptor).bufferedReader().use { input ->
                var bytes=0
                var matches=0
                while(true) { val line=input.readLine()?:break;bytes+=line.length;require(bytes<=1_048_576);val match=pattern.matchEntire(line)
                    if(match!=null) {
                        matches++
                        evidence.putBoolean("diagnostic_has_gesture",match.groupValues[1].toBooleanStrict())
                        evidence.putBoolean("diagnostic_is_redirect",match.groupValues[2].toBooleanStrict())
                    } }
                matches
            }
        }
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
        it.contains("file 1", true) && it.contains("of 1", true) && !it.contains("Verifying", true)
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
                    require(it.getString("fixture")=="synthetic-root-confirmation-v1")
                }
            }
        }
    }
    private fun count(stats:JSONObject,kind:String,part:Int):Int=stats.getJSONArray("counts").let{rows ->(0 until rows.length()).sumOf{i ->rows.getJSONObject(i).let{if(it.getString("kind")==kind)it.getInt("count")else 0}}}
    private fun mutationAttempts(stats:JSONObject):Int=stats.getJSONArray("counts").let{rows ->(0 until rows.length()).sumOf{i ->rows.getJSONObject(i).let{if(it.getString("method") in setOf("POST","PUT","PATCH","DELETE"))it.getInt("count")else 0}}}
    private fun nodes(): List<AccessibilityNodeInfo> {
        uiAutomation.clearCache()
        val result=mutableListOf<AccessibilityNodeInfo>()
        fun visit(node: AccessibilityNodeInfo) { result+=node;repeat(node.childCount){node.getChild(it)?.let(::visit)} }
        uiAutomation.rootInActiveWindow?.let(::visit);return result
    }
    private fun enabledIngest(node: AccessibilityNodeInfo): Boolean {
        val bounds=Rect();node.getBoundsInScreen(bounds)
        return node.isEnabled&&node.isVisibleToUser&&!bounds.isEmpty&&(node.text?.toString()=="Ingest"||node.contentDescription?.toString()=="Ingest"||node.viewIdResourceName?.contains("provider-export-ingest-")==true)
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
    private data class TapGeometry(val visibleBounds: Rect, val screenX: Int, val screenY: Int,
        val scale: Float, val domRect: List<Double>, val x: Float, val y: Float,
        val domHit: Boolean, val domViewport: Boolean, val nativeViewport: Boolean)

    private suspend fun tapGeometry(web: WebView, selector: String): TapGeometry {
        val raw = evaluate(web,"""(function(){if(window.__muxUnifiedFixture!=='synthetic-unified-export-v1')return null;var e=document.querySelector(${JsonPrimitive(selector)});if(!e)return null;var r=e.getBoundingClientRect(),x=r.left+r.width/2,y=r.top+r.height/2,h=document.elementFromPoint(x,y);return JSON.stringify({rect:[r.left,r.top,r.width,r.height],hit:h===e||!!(h&&e.contains(h)),viewport:r.width>0&&r.height>0&&x>=0&&y>=0&&x<window.innerWidth&&y<window.innerHeight});})()""")
        val dom = JSONObject(kotlinx.serialization.json.Json.parseToJsonElement(raw).jsonPrimitive.content)
        val rect = dom.getJSONArray("rect").let { values -> (0..3).map(values::getDouble) }
        return onMain {
            val location=IntArray(2);web.getLocationOnScreen(location)
            @Suppress("DEPRECATION") val scale=web.scale
            val visible=Rect();val shown=web.getGlobalVisibleRect(visible)
            val x=location[0]+(rect[0]+rect[2]/2).toFloat()*scale
            val y=location[1]+(rect[1]+rect[3]/2).toFloat()*scale
            TapGeometry(visible,location[0],location[1],scale,rect,x,y,dom.getBoolean("hit"),
                dom.getBoolean("viewport"),shown&&scale>0&&visible.contains(x.toInt(),y.toInt()))
        }
    }

    private suspend fun tap(web: WebView, selector: String) {
        require(syntheticEvidenceVerified && selector in setOf("#download-archive","#fixture-continue"))
        val previousCheckpoint=checkpoint
        checkpoint="native-pointer-stable-target-geometry"
        require(evaluate(web,"""(function(){if(window.__muxUnifiedFixture!=='synthetic-unified-export-v1')return false;var e=document.querySelector(${JsonPrimitive(selector)});if(!e)return false;e.scrollIntoView({block:'center',behavior:'instant'});return true;})()""")=="true")
        var previous: TapGeometry?=null
        var stable=0
        until(8) {
            val current=tapGeometry(web,selector)
            evidence.putBoolean("geometry_dom_target_hit",current.domHit)
            evidence.putBoolean("geometry_dom_center_in_viewport",current.domViewport)
            evidence.putBoolean("geometry_native_center_visible",current.nativeViewport)
            stable=if(current.domHit&&current.domViewport&&current.nativeViewport&&current==previous)stable+1 else 0
            previous=current
            evidence.putBoolean("geometry_stable_three_samples",stable>=3)
            stable>=3
        }
        val final=tapGeometry(web,selector)
        require(final==previous&&final.domHit&&final.domViewport&&final.nativeViewport)
        val xy=floatArrayOf(final.x,final.y)
        checkpoint=previousCheckpoint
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
