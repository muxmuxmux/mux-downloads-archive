package io.most.app

import android.content.Context
import android.os.Build
import android.util.Log
import io.most.app.steam.AndroidSteam
import io.most.shared.CoreClient
import io.most.shared.CoreError
import io.most.shared.MostJson
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.BufferOverflow
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.put

/** The process-wide Go core. The foreground service keeps the process (and so the core) alive. */
object AndroidCore : CoreClient {
    private const val TAG = "most"
    private val lock = Any()

    @Volatile
    private var started = false
    /** Completes when the core has opened; the app's calls wait for it rather than fail. */
    private val opened = kotlinx.coroutines.CompletableDeferred<Unit>()
    /** An open is under way on some thread. */
    @Volatile
    private var opening = false
    private var steam: AndroidSteam? = null

    private val _events = MutableSharedFlow<JsonObject>(extraBufferCapacity = 512, onBufferOverflow = BufferOverflow.DROP_OLDEST)
    override val events: SharedFlow<JsonObject> = _events

    fun hasStore(context: Context): Boolean = context.filesDir.resolve("most").exists()

    /** Starts the core once per process. Safe to call from any component. */
    fun ensureStarted(context: Context) = ensureStarted(context, allowFresh = false)

    fun ensureStarted(context: Context, allowFresh: Boolean) {
        if (started) return
        opening = true
        try {
            synchronized(lock) {
                if (started) return
                check(allowFresh || hasStore(context)) { "Complete setup before opening the store" }
                MostNative.eventSink = { bytes ->
                    try {
                        _events.tryEmit(MostJson.parseToJsonElement(bytes.decodeToString()).jsonObject)
                    } catch (e: Exception) {
                        Log.w(TAG, "Bad event from core", e)
                    }
                }
                val app = context.applicationContext
                val secretsKey = SecretKey.dataKeyBase64(app.filesDir.resolve("most"))
                val steamRuntime = secretsKey?.let { AndroidSteam(app) }
                val config = buildJsonObject {
                    put("data_dir", app.filesDir.resolve("most").absolutePath)
                    put("cache_dir", app.cacheDir.resolve("most").absolutePath)
                    put("log_level", "info")
                    put("manage_closed_logs", true)
                    put("device_name", "mux (" + (Build.MODEL ?: "Android") + ")")
                    // Phone numbers without a country code are read in the device's region (people.md).
                    java.util.Locale.getDefault().country.takeIf { it.length == 2 }?.let { put("default_region", it) }
                    // The secret store's data key, unwrapped with the Keystore key; in memory only.
                    secretsKey?.let { put("secrets_key", it) }
                    put("steam_android", steamRuntime != null)
                }
                val openStarted = android.os.SystemClock.elapsedRealtime()
                val res = MostJson.parseToJsonElement(MostNative.nativeInit(config.toString().encodeToByteArray()).decodeToString()).jsonObject
                if (res["ok"] != JsonPrimitive(true)) {
                    Log.e(TAG, "Core failed to start: $res")
                    throw IllegalStateException("mux core failed to start: " + (res["error"] ?: "unknown error"))
                }
                steam = steamRuntime
                started = true
                opened.complete(Unit)
                io.most.shared.startStorageCache(app)
                steamRuntime?.start()
                val ms = android.os.SystemClock.elapsedRealtime() - android.os.Process.getStartElapsedRealtime()
                Log.i(TAG, "Core started: ${res["result"]}, ${ms} ms after process start")
                AppDiagnostics.coreStarted(android.os.SystemClock.elapsedRealtime() - openStarted, ms)
            }
        } catch (e: Throwable) {
            opening = false
            throw e
        }
    }

    /**
     * Off the main thread, waits for an open already under way (the activity opens the core in the
     * background while its screens and workers start); otherwise the core is not running.
     */
    private fun awaitOpen() {
        val main = android.os.Looper.myLooper() == android.os.Looper.getMainLooper()
        if (!main && opening) {
            kotlinx.coroutines.runBlocking { kotlinx.coroutines.withTimeoutOrNull(OPEN_WAIT_MS) { opened.await() } }
        }
        if (!started) throw CoreError("core is not running")
    }

    private const val OPEN_WAIT_MS = 60_000L

    override suspend fun call(method: String, params: JsonObject): JsonElement = withContext(Dispatchers.IO) {
        // The activity opens the core off the main thread and paints before it is open.
        if (!started) kotlinx.coroutines.withTimeoutOrNull(OPEN_WAIT_MS) { opened.await() }
        steam?.intercept(method, params) ?: callBlocking(method, params)
    }

    fun callBlocking(method: String, params: JsonObject): JsonElement {
        if (!started) awaitOpen()
        val req = buildJsonObject { put("method", method); put("params", params) }
        val raw = MostNative.nativeCall(req.toString().encodeToByteArray()).decodeToString()
        val res = MostJson.parseToJsonElement(raw).jsonObject
        if (res["ok"] != JsonPrimitive(true)) {
            throw CoreError(
                (res["error"] as? JsonPrimitive)?.content ?: "unknown error",
                (res["error_code"] as? JsonPrimitive)?.content,
            )
        }
        return res["result"] ?: JsonNull
    }
}
