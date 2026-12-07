package io.most.app

import android.app.AlarmManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.os.Build
import android.util.Log
import io.most.shared.AlarmKind
import io.most.shared.alarmKind
import io.most.shared.exactAlarmsLost
import io.most.shared.long
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonObject

/**
 * Wakes the core when its next on-device schedule is due (apps.md "Reminders and alarms"). The core
 * pushes "timers.next"; the alarm starts the service, which asks the core to fire what is due.
 */
object Alarms {
    private const val TAG = "most"
    private const val ACTION_TICK = "io.most.app.TIMERS_TICK"

    private fun pending(context: Context): PendingIntent =
        PendingIntent.getBroadcast(context, 0, Intent(context, AlarmReceiver::class.java).setAction(ACTION_TICK),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)

    /**
     * Sets (or with 0, cancels) the one alarm for the core's next due time. A wake-up the core marks
     * not [exact] (a stretched connection check, battery.md "Alarms on Android") is inexact, so
     * Android may batch it with other apps' wake-ups.
     */
    fun schedule(context: Context, dueTs: Long, exact: Boolean = true) {
        // The core announces its next wake-up after every change, and several changes come at once
        // around a start: re-setting the same alarm is skipped, so the phone holds one alarm.
        synchronized(this) {
            if (armed == dueTs to exact) return
            armed = dueTs to exact
        }
        val am = context.getSystemService(AlarmManager::class.java) ?: return
        val pi = pending(context)
        val exactAllowed = exactAllowed(context)
        if (exactAlarmsLost(exact, exactAllowed)) {
            // Settings → Notifications shows the Exact alarms warning (apps.md).
            Log.w(TAG, "Exact alarms are not allowed; setting an inexact alarm")
        }
        try {
            when (alarmKind(dueTs, exact, exactAllowed)) {
                AlarmKind.Cancel -> am.cancel(pi)
                AlarmKind.Exact -> am.setExactAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, dueTs, pi)
                AlarmKind.Inexact -> am.setAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, dueTs, pi)
            }
        } catch (e: SecurityException) {
            am.setAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, dueTs, pi)
        }
    }

    /** Whether Android lets most set exact alarms (always before Android 12). */
    fun exactAllowed(context: Context): Boolean =
        Build.VERSION.SDK_INT < 31 || context.getSystemService(AlarmManager::class.java)?.canScheduleExactAlarms() != false

    /**
     * The clock was set, the time zone changed or exact alarms became allowed: fire what is now due
     * and set the alarm again, even for the same time.
     */
    suspend fun rearm(context: Context) {
        try {
            tick(context)
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (e: Exception) {
            Log.w(TAG, "Could not re-arm timer", e)
            withContext(Dispatchers.Main) { TimerTickJob.enqueue(context) }
        }
    }

    /** The alarm last set, as (due time, exact); null after it fired or before the first one. */
    private var armed: Pair<Long, Boolean>? = null

    fun onNextEvent(context: Context, evt: JsonObject) = schedule(context, evt.long("due_ts") ?: 0, evt.exact())

    private fun JsonObject.exact() = (this["exact"] as? kotlinx.serialization.json.JsonPrimitive)?.content != "false"

    private val tickLock = Mutex()

    /** Asks the core to fire what is due and re-arms for the next time. */
    internal suspend fun tick(context: Context) = tickLock.withLock {
        if (!AndroidCore.hasStore(context)) return@withLock
        // The alarm fired: whatever comes next must be set again, even at the same time.
        synchronized(this) { armed = null }
        AndroidCore.ensureStarted(context)
        val res = AndroidCore.callBlocking("timers.tick", JsonObject(emptyMap())) as? JsonObject
        schedule(context, res?.long("due_ts") ?: 0, res?.exact() ?: true)
    }

    internal fun retryHandoff(context: Context) {
        val now = System.currentTimeMillis()
        val retryAt = now + 60_000
        synchronized(this) {
            val due = armed?.first ?: 0
            if (due > now && due <= retryAt) return
            schedule(context, retryAt, exact = false)
        }
    }

    /** At service start: arm for whatever the core already has scheduled. */
    fun refresh(context: Context) {
        try {
            val res = AndroidCore.callBlocking("timers.next", JsonObject(emptyMap())) as? JsonObject
            schedule(context, res?.long("due_ts") ?: 0, res?.exact() ?: true)
        } catch (e: Exception) {
            Log.w(TAG, "Could not read the next timer", e)
        }
    }

    fun isTick(intent: Intent?) = intent?.action == ACTION_TICK
}

/** The alarm: keeps the service running and fires what is due. */
class AlarmReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (!Alarms.isTick(intent)) return
        try {
            MostService.start(context)
        } catch (e: Exception) {
            Log.w("most", "Could not start the service from the alarm", e)
        }
        TimerTickJob.enqueue(context)
    }
}
