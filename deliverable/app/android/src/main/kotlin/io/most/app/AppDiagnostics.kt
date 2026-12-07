package io.most.app

import android.app.Activity
import android.app.ActivityManager
import android.app.ApplicationExitInfo
import android.content.Context
import android.os.Handler
import android.os.HandlerThread
import android.os.Process
import android.os.SystemClock
import android.util.Log
import android.view.FrameMetrics
import android.view.Window
import io.most.shared.Api
import io.most.shared.DiagnosticKind
import io.most.shared.DiagnosticsScreen
import io.most.shared.recordDiagnostic
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.put
import java.io.File

/**
 * Android's part of the health recorder (diagnostics.md): crashes, app exits, slow frames and the
 * startup phases, handed to the core's diagnostics.record. Nothing leaves the device.
 */
object AppDiagnostics {
    private const val TAG = "most"
    private const val PREFS = "diagnostics"
    private const val LAST_EXIT = "last_exit_ts"
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private lateinit var crashFile: File
    private lateinit var appContext: Context

    @Volatile private var coreOpenMs = -1L
    @Volatile private var coreReadyAtMs = -1L
    @Volatile private var hubRowsAtMs = -1L
    @Volatile private var hubFromSnapshot = false
    @Volatile private var startupSent = false
    @Volatile private var flushed = false

    /** Since the process started, in milliseconds. */
    fun sinceProcessStart(): Long = SystemClock.elapsedRealtime() - Process.getStartElapsedRealtime()

    /** Called first in Application.onCreate: keeps an uncaught exception for the next start. */
    fun install(context: Context) {
        appContext = context.applicationContext
        crashFile = appContext.filesDir.resolve("most/logs/pending-crash.json")
        val previous = Thread.getDefaultUncaughtExceptionHandler()
        Thread.setDefaultUncaughtExceptionHandler { thread, error ->
            try {
                crashFile.parentFile?.mkdirs()
                val (cls, frames) = crashSummary(error)
                crashFile.writeText(buildJsonObject {
                    put("ts", System.currentTimeMillis())
                    put("source", if (thread.name == "main") "main thread" else "background thread")
                    put("detail", "$cls at $frames")
                }.toString())
            } catch (_: Throwable) {
                // The crash itself must still reach Android.
            }
            previous?.uncaughtException(thread, error)
        }
    }

    /** The core opened in [openMs], [readyAtMs] after the process started. */
    fun coreStarted(openMs: Long, readyAtMs: Long) {
        coreOpenMs = openMs
        coreReadyAtMs = readyAtMs
        sendStartup()
        flushPending()
    }

    /** The hub first showed rows, [atMs] after the process started. */
    fun hubShown(atMs: Long, fromSnapshot: Boolean) {
        if (hubRowsAtMs >= 0) return
        hubRowsAtMs = atMs
        hubFromSnapshot = fromSnapshot
        sendStartup()
    }

    private fun sendStartup() {
        if (startupSent || coreReadyAtMs < 0 || hubRowsAtMs < 0) return
        startupSent = true
        val detail = startupDetail(coreOpenMs = coreOpenMs, coreStartAtMs = coreReadyAtMs - coreOpenMs, hubAtMs = hubRowsAtMs, fromSnapshot = hubFromSnapshot)
        val total = maxOf(coreReadyAtMs, hubRowsAtMs)
        record(DiagnosticKind.Startup, "android", detail, total, 0)
    }

    /** The crash kept from the last run and the exits Android reports since the last start. */
    private fun flushPending() {
        if (flushed) return
        flushed = true
        scope.launch {
            try {
                if (crashFile.exists()) {
                    val o = io.most.shared.MostJson.parseToJsonElement(crashFile.readText()).jsonObject
                    val ts = (o["ts"] as? JsonPrimitive)?.content?.toLongOrNull() ?: 0L
                    Api(AndroidCore).recordDiagnostic(DiagnosticKind.Crash, (o["source"] as? JsonPrimitive)?.content.orEmpty(),
                        (o["detail"] as? JsonPrimitive)?.content.orEmpty(), ts = ts)
                    crashFile.delete()
                }
            } catch (e: Exception) {
                Log.w(TAG, "Could not record the last crash: ${e.javaClass.simpleName}")
            }
            recordExits()
        }
    }

    private suspend fun recordExits() {
        val am = appContext.getSystemService(ActivityManager::class.java) ?: return
        val prefs = appContext.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        val now = System.currentTimeMillis()
        // The first time, the last week's exits only.
        val since = prefs.getLong(LAST_EXIT, now - 7 * 24 * 3_600_000L)
        val exits = try {
            am.getHistoricalProcessExitReasons(appContext.packageName, 0, 16)
        } catch (e: Exception) {
            Log.w(TAG, "Could not read app exits: ${e.javaClass.simpleName}")
            return
        }
        var newest = since
        for (exit in exits.sortedBy { it.timestamp }) {
            if (exit.timestamp <= since) continue
            newest = maxOf(newest, exit.timestamp)
            val label = exitReasonLabel(exit.reason) ?: continue
            try {
                Api(AndroidCore).recordDiagnostic(DiagnosticKind.Exit, label, exit.description.orEmpty(), ts = exit.timestamp)
            } catch (e: Exception) {
                Log.w(TAG, "Could not record an app exit: ${e.javaClass.simpleName}")
                return
            }
        }
        prefs.edit().putLong(LAST_EXIT, newest).apply()
    }

    private fun record(kind: String, source: String, detail: String, durationMs: Long, count: Int) {
        scope.launch {
            try {
                Api(AndroidCore).recordDiagnostic(kind, source, detail, durationMs, count)
            } catch (e: Exception) {
                Log.w(TAG, "Could not record diagnostics: ${e.javaClass.simpleName}")
            }
        }
    }

    // ---- Slow frames ----

    private var frameThread: HandlerThread? = null
    private var listener: Window.OnFrameMetricsAvailableListener? = null
    private val frames = FrameStats()

    /** Watches the activity's frames while it is visible. */
    fun watchFrames(activity: Activity) {
        if (listener != null) return
        val thread = frameThread ?: HandlerThread("mux-frames").also { it.start(); frameThread = it }
        val l = Window.OnFrameMetricsAvailableListener { _, metrics, _ ->
            val ns = metrics.getMetric(FrameMetrics.TOTAL_DURATION)
            frames.add(ns / 1_000_000, DiagnosticsScreen.current)?.let { report(it) }
        }
        listener = l
        activity.window.addOnFrameMetricsAvailableListener(l, Handler(thread.looper))
    }

    /** Stops watching and reports what was slow so far. */
    fun stopFrames(activity: Activity) {
        val l = listener ?: return
        listener = null
        try { activity.window.removeOnFrameMetricsAvailableListener(l) } catch (_: Exception) {}
        frames.flush()?.let { report(it) }
    }

    private fun report(r: FrameStats.Report) =
        record(DiagnosticKind.Frames, r.screen.ifBlank { "app" }, "${r.total} frames, ${r.frozen} frozen, worst ${r.worstMs} ms", r.worstMs, r.slow)
}

/** The class and the top frames of [error], without its message, which may hold user data. */
internal fun crashSummary(error: Throwable, frames: Int = 6): Pair<String, String> {
    val root = generateSequence(error) { it.cause }.take(5).last()
    val stack = root.stackTrace.take(frames).joinToString(" < ") { "${it.className.substringAfterLast('.')}.${it.methodName}" }
    val cls = if (root === error) error.javaClass.name else "${error.javaClass.name} caused by ${root.javaClass.name}"
    return cls to stack
}

/** The exits worth recording, by Android's reason; null for a normal or user-requested exit. */
internal fun exitReasonLabel(reason: Int): String? = when (reason) {
    ApplicationExitInfo.REASON_ANR -> "ANR"
    ApplicationExitInfo.REASON_CRASH_NATIVE -> "native crash"
    ApplicationExitInfo.REASON_LOW_MEMORY -> "low memory"
    ApplicationExitInfo.REASON_EXCESSIVE_RESOURCE_USAGE -> "excessive resource use"
    ApplicationExitInfo.REASON_INITIALIZATION_FAILURE -> "initialization failure"
    else -> null
}

internal fun startupDetail(coreOpenMs: Long, coreStartAtMs: Long, hubAtMs: Long, fromSnapshot: Boolean): String =
    "process to core open ${coreStartAtMs} ms, core open ${coreOpenMs} ms, first hub rows at ${hubAtMs} ms " +
        if (fromSnapshot) "(snapshot)" else "(core)"

/**
 * Slow frames, gathered per minute: a frame over 50 ms is slow and one of 700 ms or more is frozen
 * (diagnostics.md "Slow frames"). A minute with no slow frame reports nothing.
 */
internal class FrameStats(private val clock: () -> Long = { SystemClock.elapsedRealtime() }) {
    data class Report(val screen: String, val total: Int, val slow: Int, val frozen: Int, val worstMs: Long)

    private var start = -1L
    private var total = 0
    private var slow = 0
    private var frozen = 0
    private var worst = 0L
    private var worstScreen = ""

    @Synchronized
    fun add(ms: Long, screen: String): Report? {
        val now = clock()
        if (start < 0) start = now
        total++
        if (ms > SLOW_MS) slow++
        if (ms >= FROZEN_MS) frozen++
        if (ms > worst) { worst = ms; worstScreen = screen }
        return if (now - start >= WINDOW_MS) take() else null
    }

    @Synchronized
    fun flush(): Report? = take()

    private fun take(): Report? {
        val r = if (slow > 0) Report(worstScreen, total, slow, frozen, worst) else null
        start = -1; total = 0; slow = 0; frozen = 0; worst = 0; worstScreen = ""
        return r
    }

    companion object {
        const val SLOW_MS = 50L
        const val FROZEN_MS = 700L
        const val WINDOW_MS = 60_000L
    }
}
