package io.most.app

import android.Manifest
import android.content.ComponentName
import android.content.Context
import android.content.pm.PackageManager
import android.database.ContentObserver
import android.os.Handler
import android.os.Looper
import android.provider.CallLog
import android.telecom.PhoneAccountHandle
import android.telecom.TelecomManager
import android.telephony.TelephonyManager
import android.util.Log
import io.most.shared.CallHistoryAccess
import io.most.shared.CallHistoryHook
import io.most.shared.declaresPermission
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.longOrNull
import kotlinx.serialization.json.put
import java.util.Locale
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

/**
 * The phone's call history (phone.md). It reads CallLog.Calls only once READ_CALL_LOG is granted,
 * which most asks for only after the user taps "Use phone call history". It sends the rows newer
 * than the core's high-water mark, and once a week all of them, so deleted calls go too. Nothing is
 * sent anywhere but the core on this phone.
 */
object CallHistory {
    private const val TAG = "most"
    const val PERIOD_MS = 6 * 60 * 60_000L

    private val worker = Executors.newSingleThreadExecutor()
    private val main = Handler(Looper.getMainLooper())
    private var observer: ContentObserver? = null
    private val pending = Runnable { syncNow() }
    private val queued = AtomicBoolean(false)
    private lateinit var app: Context

    fun available(context: Context) = context.declaresPermission(Manifest.permission.READ_CALL_LOG)

    fun granted(context: Context) =
        context.checkSelfPermission(Manifest.permission.READ_CALL_LOG) == PackageManager.PERMISSION_GRANTED

    /** Publishes the access state and syncs when granted. Called at start and after the permission result. */
    fun start(context: Context, blocked: Boolean = false) {
        app = context.applicationContext
        val on = granted(app)
        val wasBlocked = CallHistoryHook.access.value == CallHistoryAccess.Restricted
        CallHistoryHook.access.value = when {
            on -> CallHistoryAccess.On
            // The restricted-settings steps stay until access is granted (back from Settings, say).
            blocked || wasBlocked -> CallHistoryAccess.Restricted
            else -> CallHistoryAccess.NotGranted
        }
        if (on) {
            if (observer == null) {
                observer = object : ContentObserver(main) {
                    override fun onChange(selfChange: Boolean) = schedule()
                }.also { app.contentResolver.registerContentObserver(CallLog.Calls.CONTENT_URI, true, it) }
            }
            syncNow()
        } else if (blocked) {
            worker.execute { runCatching { reportState("restricted") } }
        } else if (wasEverOn()) {
            worker.execute { runCatching { reportState("off") } }
        }
    }

    /** The hub's pull-to-refresh (views.md "What refresh does"): reads the call log again now. */
    fun refresh() {
        if (!::app.isInitialized || !granted(app)) return
        schedule(delayMs = 0)
    }

    /** The periodic sync of the service; does nothing without access. */
    fun periodic(context: Context) {
        if (!available(context)) return
        if (!::app.isInitialized) app = context.applicationContext
        if (granted(app)) syncNow()
        else if (wasEverOn()) worker.execute { runCatching { reportState("off") } }
    }

    /** Call-log changes come in bursts (a call ends, the dialer updates its row); sync once they settle. */
    private fun schedule(delayMs: Long = 3000) {
        main.removeCallbacks(pending)
        main.postDelayed(pending, delayMs)
    }

    private fun wasEverOn() = app.getSharedPreferences("most", Context.MODE_PRIVATE).getBoolean("calllog_on", false)

    private fun syncNow() {
        if (!queued.compareAndSet(false, true)) return
        worker.execute {
            queued.set(false)
            try {
                if (!granted(app)) return@execute
                app.getSharedPreferences("most", Context.MODE_PRIVATE).edit().putBoolean("calllog_on", true).apply()
                AndroidCore.ensureStarted(app)
                val state = AndroidCore.callBlocking("calllog.state", JsonObject(emptyMap())) as? JsonObject
                val lastId = (state?.get("last_id") as? JsonPrimitive)?.longOrNull ?: 0
                val full = (state?.get("full_due") as? JsonPrimitive)?.booleanOrNull == true ||
                    (state?.get("evidence_full_due") as? JsonPrimitive)?.booleanOrNull == true
                val previous = (state?.get("evidence_through") as? JsonPrimitive)?.longOrNull ?: 0
                val startedAt = System.currentTimeMillis()
                val rows = read(if (full) 0 else lastId, if (full) 0 else previous)
                AndroidCore.callBlocking("calllog.sync", buildJsonObject {
                    put("region", region())
                    put("full", full)
                    put("evidence_through", startedAt)
                    put("calls", JsonArray(rows))
                })
            } catch (e: Exception) {
                Log.w(TAG, "Call history sync failed", e)
                runCatching { reportState("error", "Sync failed: " + (e.message ?: e.javaClass.simpleName)) }
            }
        }
    }

    private fun read(afterId: Long, changedSince: Long): List<JsonObject> {
        val cols = arrayOf(
            CallLog.Calls._ID, CallLog.Calls.NUMBER, CallLog.Calls.TYPE, CallLog.Calls.DATE, CallLog.Calls.DURATION,
            CallLog.Calls.CACHED_NAME, CallLog.Calls.PHONE_ACCOUNT_ID, CallLog.Calls.PHONE_ACCOUNT_COMPONENT_NAME,
            CallLog.Calls.FEATURES, CallLog.Calls.COUNTRY_ISO, CallLog.Calls.NUMBER_PRESENTATION,
        )
        val out = ArrayList<JsonObject>()
        val labels = HashMap<String, String>()
        val selection = if (changedSince > 0) "${CallLog.Calls._ID} > ? OR ${CallLog.Calls.LAST_MODIFIED} >= ?"
            else "${CallLog.Calls._ID} > ?"
        val args = if (changedSince > 0) arrayOf(afterId.toString(), changedSince.toString()) else arrayOf(afterId.toString())
        val cursor = app.contentResolver.query(CallLog.Calls.CONTENT_URI, cols, selection, args, "${CallLog.Calls._ID} ASC")
            ?: error("Call history provider returned no cursor")
        cursor.use { cur ->
            while (cur.moveToNext()) {
                val accountId = cur.getString(6).orEmpty()
                val component = cur.getString(7).orEmpty()
                val sim = if (accountId.isEmpty()) "" else labels.getOrPut("$component/$accountId") { simLabel(component, accountId) }
                out += buildJsonObject {
                    put("id", cur.getLong(0))
                    put("number", cur.getString(1).orEmpty())
                    put("type", cur.getInt(2))
                    put("date", cur.getLong(3))
                    put("duration", cur.getLong(4))
                    put("name", cur.getString(5).orEmpty())
                    put("sim", sim)
                    val features = cur.getInt(8)
                    put("features", features)
                    put("video", features and CallLog.Calls.FEATURES_VIDEO != 0)
                    put("region", cur.getString(9).orEmpty().uppercase(Locale.ROOT))
                    put("presentation", cur.getInt(10))
                }
            }
        }
        return out
    }

    /** The SIM's label ("SIM 1", the carrier's name) where Android lets the app read it, else "". */
    private fun simLabel(component: String, accountId: String): String = runCatching {
        val name = ComponentName.unflattenFromString(component) ?: return ""
        val tm = app.getSystemService(TelecomManager::class.java)
        tm.getPhoneAccount(PhoneAccountHandle(name, accountId))?.label?.toString().orEmpty()
    }.getOrDefault("")

    private fun region(): String {
        val tm = app.getSystemService(Context.TELEPHONY_SERVICE) as? TelephonyManager
        val sim = tm?.simCountryIso?.takeIf { it.length == 2 } ?: tm?.networkCountryIso?.takeIf { it.length == 2 }
        return (sim ?: Locale.getDefault().country).uppercase(Locale.ROOT)
    }

    private fun reportState(state: String, message: String = "") {
        AndroidCore.ensureStarted(app)
        AndroidCore.callBlocking("calllog.set_state", buildJsonObject { put("state", state); put("message", message) })
    }
}
