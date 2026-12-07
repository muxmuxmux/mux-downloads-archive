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

/** Opt-in fictional handoff contrasts against an unchanged installed production APK.
 * Records only transient activation flags, transport classes and durable receipt aggregates.
 * Native pointer events exercise the existing prompt gate; no callback or import is injected.
 */
class WebViewHandoffContrastInstrumentation : Instrumentation() {
    private lateinit var args: Bundle
    private var activity: Activity? = null
    private var checkpoint = "synthetic-safety"
    private var syntheticEvidenceVerified = false
    private val owner = "fixture-instagram"
    private val name = "Alice Instagram Fixture"
    private val host = "accountscenter.instagram.com"
    private val origin = "https://accountscenter.instagram.com"
    private val mode get() = args.getString("mode") ?: "direct"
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
        require(args.getString("fixture")=="synthetic-handoff-contrast")
        require(args.getString("egress")=="verified-denied")
        require(mode in setOf("direct","window-open","anchor-blank","about-blank","rejected-recover"))
        require(property("ro.kernel.qemu")=="1"&&property("ro.boot.qemu.avd_name")=="MuxProviderGesture684")
        val database=targetContext.filesDir.resolve("most/most.db")
        SQLiteDatabase.openDatabase(database.path,null,SQLiteDatabase.OPEN_READONLY).use {db ->
            db.rawQuery("SELECT id FROM most_account",null).use {rows ->while(rows.moveToNext())require(rows.getString(0) in setOf("fixture-messenger","fixture-instagram","fixture-linkedin","messenger:75310001","instagram:96320002","linkedin:fixture-member","tracking:device","androidcontacts:device"))}
            db.rawQuery("SELECT metadata FROM user_login WHERE bridge_id='instagram' AND id='96320002'",null).use {rows ->require(rows.moveToFirst()&&JSONObject(rows.getString(0)).getString("igid")=="75310002")}
        }
        require(stats().getString("mode")==mode)
        onMain {AndroidCore.ensureStarted(targetContext)}
        require(history().none {it.long("imported_at")>0})
        onMain {WebView(targetContext).apply{clearCache(true);destroy()}}
        activity=startActivitySync(Intent().setClassName(targetContext,"io.most.app.AccountExportBrowserActivity").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK).putExtra("guide","Instagram").putExtra("account_id",owner).putExtra("account_name",name).putExtra("mode","Check"))
        val web=onMain{field(requireNotNull(activity),"web") as WebView}
        checkpoint="verified-root"
        until {evaluate(web,"window.__muxHandoffContrast==='synthetic-handoff-contrast-v1'&&typeof window.__muxExportListGestureToken==='string'")=="true"&&onMain{verifiedAccount()}&&nodes().any(::enabledIngest)}
        evidence.putBoolean("multiple_windows",onMain{web.settings.supportMultipleWindows()})
        evidence.putBoolean("automatic_windows",onMain{web.settings.javaScriptCanOpenWindowsAutomatically})
        tap(web,"#download-archive")
        checkpoint="bound-file-recovery"
        until(15){count(stats(),"ignored",0)>=1&&onMain{phase()=="AwaitDownload"}}
        val before=stats().getJSONArray("metadata").length()
        val oldSelection=onMain{MetaReadyPickup.fileSelection(web)}
        require(oldSelection!=null)
        val action=args.getString("action").orEmpty()
        if(action in setOf("queued-rejection","queued-probe-timeout","http-rejection","queued-changed-archive","queued-challenge")) {
            checkpoint="synthetic-callback-ordering"
            if(action=="queued-changed-archive") require(evaluate(web,"document.querySelector('#single-file-download').previousElementSibling.textContent='3 MB',true")=="true")
            if(action=="queued-challenge") require(evaluate(web,"(function(){var e=document.createElement('div');e.style='position:fixed;top:40px;left:10px;z-index:20;background:white';e.innerHTML='<h2>Security check required</h2><p>Password</p><input type=password style=width:100px;height:24px>';document.body.appendChild(e);return true})()")=="true")
            if(action=="queued-probe-timeout") {
                onMain {web.evaluateJavascript("(function(){var until=Date.now()+4000;while(Date.now()<until){};return true})()",null);continueImport()}
                delay(300)
            }
            onMain {
                val entry=oldSelection!!.entry
                require(MetaReadyPickup.rejectFileDestination(web,oldSelection))
                if(action=="http-rejection") require(MetaReadyPickup.httpPartFailure(web,"$origin/fixture-parts/part-1.zip",500)!=null)
                else {
                    require(MetaReadyPickup.httpPartFailure(web,"$origin/fixture-parts/part-1.zip",500)!=null)
                    require(MetaReadyPickup.queueVisibleDownload(web,entry.download,
                        ArchiveDownloadSignal("$origin/fixture-parts/part-1.zip",web.settings.userAgentString)))
                }
                if(action!="queued-probe-timeout")continueImport()
            }
            if(action=="queued-changed-archive") {
                until(5){onMain{phase()!="Saving"&&MetaReadyPickup.isInvalidated(web)}}
                require(count(stats(),"range",0)==0&&history().none{it.long("imported_at")>0})
            } else if(action=="queued-challenge") {
                until(5){nativeText().contains("password",true)}
                delay(2_500)
                require(count(stats(),"range",0)==0&&history().none{it.long("imported_at")>0})
            } else if(action=="http-rejection") {
                until(5){onMain{phase()=="ImportReady"}&&nativeText().contains("destination couldn’t be verified")}
                require(count(stats(),"range",0)==0&&history().none{it.long("imported_at")>0})
            } else {
                until(30){history().count{it.long("imported_at")>0&&it.int("completed_parts")==1}==1}
                require(count(stats(),"range",0)==1)
            }
            require(count(stats(),"handler",0)==0&&mutationAttempts(stats())==0)
            evidence.putString("ordering_action",action)
            evidence.putString("evidence","synthetic callback-boundary injection; actual bounded native reads; not a DownloadListener or native file tap")
            evidence.putBoolean("ordering_verified",true)
            checkpoint="verified"
            return
        }
        val fileTapStarted=SystemClock.elapsedRealtime()
        tap(web,"#single-file-download")
        require(onMain{!MetaReadyPickup.rejectFileDestination(web,oldSelection!!)})
        evidence.putBoolean("stale_selection_rejected",true)
        checkpoint="trusted-handler"
        until(8){count(stats(),"handler",0)>=1}
        val meta=stats().getJSONArray("metadata")
        val added=(before until meta.length()).map{meta.getJSONObject(it)}
        evidence.putString("file_metadata",JSONArray(added).toString())
        require(added.any {it.optString("kind")=="handler"&&it.optBoolean("trusted")})
        checkpoint="handoff-outcome"
        if(mode !in setOf("about-blank","rejected-recover")) {
            val stop=SystemClock.elapsedRealtime()+25_000
            var completed=false
            while(SystemClock.elapsedRealtime()<stop&&!completed){completed=history().count{it.long("imported_at")>0&&it.int("completed_parts")==1}==1;if(!completed)delay(150)}
            if(mode=="direct")require(completed&&count(stats(),"range",0)>0)
            if(!completed)require(history().none{it.long("imported_at")>0})
            evidence.putBoolean("bounded_complete",completed)
            evidence.putString("phase_at_bound",onMain{phase()})
        } else {
            until(5){onMain{phase()=="ImportReady"}&&nativeText().contains("destination couldn’t be verified")}
            evidence.putLong("destination_failure_ms",SystemClock.elapsedRealtime()-fileTapStarted)
            evidence.putString("terminal_phase",onMain{phase()})
            evidence.putBoolean("typed_destination_failure",true)
            require(count(stats(),"attachment",0)==0&&count(stats(),"range",0)==0)
            require(history().none{it.long("imported_at")>0})
            evidence.putBoolean("bounded_complete",false)
            if(mode=="rejected-recover") {
                checkpoint="same-file-native-retry-after-rejection"
                val original=onMain{binding(web)}
                require(onMain{MetaReadyPickup.fileSelection(web)==null})
                tap(web,"#single-file-download")
                until(30){history().count{it.long("imported_at")>0&&it.int("completed_parts")==1}==1}
                require(count(stats(),"handler",0)==2&&count(stats(),"range",0)==1)
                require(count(stats(),"root",0)==1)
                val completed=history().single{it.long("imported_at")>0}
                require(completed.int("completed_parts")==1)
                require(completed.string("key")==original.collection || completed.string("archive_key")==original.collection)
                evidence.putBoolean("same_file_recovery_complete",true)
            }
        }
        val last=stats()
        evidence.putString("coarse_counts",last.getJSONArray("counts").toString())
        require(mutationAttempts(last)==0)
        requireNoPendingGhosts(history())
        checkpoint="verified"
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
                    require(it.getString("fixture")=="synthetic-handoff-contrast-v1")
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
    private suspend fun tap(web: WebView, selector: String) {
        require(selector in setOf("#download-archive","#single-file-download"))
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
