package io.most.app

import android.Manifest
import android.content.ContentUris
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.database.ContentObserver
import android.database.Cursor
import android.os.Handler
import android.os.Looper
import android.provider.CalendarContract
import android.util.Log
import io.most.shared.CalendarAccess
import io.most.shared.CalendarHook
import io.most.shared.CalendarWorkingLocations
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.longOrNull
import kotlinx.serialization.json.put
import java.time.Instant
import java.time.ZoneId
import java.time.ZoneOffset
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

/**
 * The phone's own calendar (calendar-meetings.md "Phone calendar on Android"). It reads
 * CalendarContract only once READ_CALENDAR is granted, which most asks for only after the user taps
 * "Use phone calendar" (or the event picker already asked). Every sync sends every calendar and every
 * event instance from 30 days ago to 14 days ahead, so the core can match that window exactly; the
 * core shows each instance once it surfaces. After each sync it reads one older window for the graph
 * history pass.
 */
object PhoneCalendar {
    private const val TAG = "most"
    private const val PREFS = "most_phone_calendar"
    private const val SYNCED = "synced"
    private const val HASH = "hash"
    private const val DAY = 86_400_000L
    private const val PAST_DAYS = 30L
    private const val AHEAD_DAYS = 14L
    private const val PERIOD_MS = 30 * 60_000L
    private const val SETTLE_MS = 5_000L

    private val worker = Executors.newSingleThreadExecutor()
    private val main = Handler(Looper.getMainLooper())
    private var observer: ContentObserver? = null
    private val pending = Runnable {
        CalendarHook.changed.value++
        syncNow(force = false)
    }
    private val periodic = object : Runnable {
        override fun run() {
            syncNow(force = false)
            main.postDelayed(this, PERIOD_MS)
        }
    }
    // One sync at a time: a request while one is queued only runs it once more.
    private val queued = AtomicBoolean(false)
    private val forceNext = AtomicBoolean(false)
    private lateinit var app: Context

    fun granted(context: Context) =
        context.checkSelfPermission(Manifest.permission.READ_CALENDAR) == PackageManager.PERMISSION_GRANTED

    /**
     * The hub's pull-to-refresh (views.md "What refresh does"): asks each calendar account on the
     * phone to sync, then reads the provider again. The provider's change notice reads it once more
     * when the account sync brings news. Does nothing without access.
     */
    fun refresh() {
        if (!::app.isInitialized || !granted(app)) return
        worker.execute {
            runCatching {
                val accounts = HashSet<android.accounts.Account>()
                app.contentResolver.query(CalendarContract.Calendars.CONTENT_URI,
                    arrayOf(CalendarContract.Calendars.ACCOUNT_NAME, CalendarContract.Calendars.ACCOUNT_TYPE), null, null, null,
                )?.use { c ->
                    while (c.moveToNext()) {
                        val name = c.str(0)
                        val type = c.str(1)
                        if (name.isNotEmpty() && type.isNotEmpty() && type != CalendarContract.ACCOUNT_TYPE_LOCAL) {
                            accounts += android.accounts.Account(name, type)
                        }
                    }
                }
                val manual = android.os.Bundle().apply {
                    putBoolean(android.content.ContentResolver.SYNC_EXTRAS_MANUAL, true)
                    putBoolean(android.content.ContentResolver.SYNC_EXTRAS_EXPEDITED, true)
                }
                for (account in accounts) {
                    runCatching { android.content.ContentResolver.requestSync(account, CalendarContract.AUTHORITY, manual) }
                }
            }.onFailure { Log.w(TAG, "Phone calendar: could not request an account sync", it) }
        }
        syncNow(force = false)
    }

    /** Publishes the access state, and syncs or reports access off. Called at start and after the permission result. */
    fun start(context: Context) {
        app = context.applicationContext
        CalendarHook.resync = { syncNow(force = true) }
        CalendarHook.openEvent = { id, begin, end -> openEvent(Intent.ACTION_VIEW, id, begin, end) }
        CalendarHook.editEvent = { id, begin, end -> openEvent(Intent.ACTION_EDIT, id, begin, end) }
        val on = granted(app)
        CalendarHook.access.value = if (on) CalendarAccess.On else CalendarAccess.NotGranted
        if (on) {
            if (observer == null) {
                observer = object : ContentObserver(main) {
                    override fun onChange(selfChange: Boolean) = schedule()
                }.also { app.contentResolver.registerContentObserver(CalendarContract.CONTENT_URI, true, it) }
                main.postDelayed(periodic, PERIOD_MS)
            }
            syncNow(force = false)
        } else {
            observer?.let { app.contentResolver.unregisterContentObserver(it) }
            observer = null
            main.removeCallbacks(periodic)
            main.removeCallbacks(pending)
            worker.execute {
                val prefs = app.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
                try {
                    // Access was revoked: the calendar accounts say so (calendar-meetings.md "Access").
                    if (prefs.getBoolean(SYNCED, false)) reportState("off", "")
                } catch (e: Exception) {
                    Log.w(TAG, "Phone calendar: could not report access off", e)
                }
            }
        }
    }

    /** Calendar changes come in bursts while accounts sync; read once they settle. */
    private fun schedule() {
        main.removeCallbacks(pending)
        main.postDelayed(pending, SETTLE_MS)
    }

    private fun syncNow(force: Boolean) {
        if (force) forceNext.set(true)
        if (!queued.compareAndSet(false, true)) return
        worker.execute {
            queued.set(false)
            val forced = forceNext.getAndSet(false)
            try {
                if (!granted(app)) return@execute
                val now = System.currentTimeMillis()
                val data = read(now - PAST_DAYS * DAY, now + AHEAD_DAYS * DAY)
                // A read identical to the last one is not sent again.
                val hash = data.toString().hashCode().toString()
                val prefs = app.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
                if (forced || hash != prefs.getString(HASH, null)) {
                    send(now, data, hash)
                }
            } catch (e: Exception) {
                Log.w(TAG, "Phone calendar sync failed", e)
                runCatching { reportState("error", "Sync failed: " + (e.message ?: e.javaClass.simpleName)) }
                return@execute
            }
            historyPage()
        }
    }

    /** Sends one read of the sync window to the core. */
    private fun send(now: Long, data: Map<String, JsonElement>, hash: String) {
        val params = JsonObject(data + mapOf(
            "network" to JsonPrimitive("androidcalendar"),
            "window_start" to JsonPrimitive(now - PAST_DAYS * DAY),
            "window_end" to JsonPrimitive(now + AHEAD_DAYS * DAY),
            // The midnight a daily meeting surfaces at is the phone's (calendar-meetings.md "Surfacing").
            "zone" to JsonPrimitive(ZoneId.systemDefault().id),
        ))
        AndroidCore.callBlocking("calendar.device_sync", params)
        app.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putString(HASH, hash).putBoolean(SYNCED, true).apply()
        Log.i(TAG, "Synced the phone calendar")
    }

    /**
     * One page of the graph history pass (directory.md "History pass"): the core names the next
     * older window, or none while the pass is off, paused, waiting for the device or done; the
     * instances in it go back to the core, which keeps only who attended together.
     */
    private fun historyPage() {
        try {
            val next = AndroidCore.callBlocking("calendar.history_next", buildJsonObject { put("network", "androidcalendar") }) as? JsonObject
                ?: return
            val start = (next["window_start"] as? JsonPrimitive)?.longOrNull ?: return
            val end = (next["window_end"] as? JsonPrimitive)?.longOrNull ?: return
            if (end <= start) return
            val params = JsonObject(read(start, end) + mapOf(
                "network" to JsonPrimitive("androidcalendar"),
                "window_start" to JsonPrimitive(start),
                "window_end" to JsonPrimitive(end),
            ))
            AndroidCore.callBlocking("calendar.device_history", params)
        } catch (e: Exception) {
            Log.w(TAG, "Phone calendar history page failed", e)
        }
    }

    private fun reportState(state: String, message: String) {
        AndroidCore.callBlocking("calendar.device_state", buildJsonObject {
            put("network", "androidcalendar"); put("state", state); put("message", message)
        })
    }

    private fun Cursor.str(i: Int): String = if (isNull(i)) "" else getString(i).orEmpty()

    /** An all-day event's UTC midnight as the same date's local midnight. */
    private fun localMidnight(utcMs: Long): Long =
        Instant.ofEpochMilli(utcMs).atZone(ZoneOffset.UTC).toLocalDate().atStartOfDay(ZoneId.systemDefault()).toInstant().toEpochMilli()

    /** Reads the calendars, the instances in [start, end), and their attendees and reminders. */
    private fun read(start: Long, end: Long): Map<String, JsonElement> {
        val cr = app.contentResolver
        val calendars = ArrayList<JsonObject>()
        cr.query(CalendarContract.Calendars.CONTENT_URI, arrayOf(
            CalendarContract.Calendars._ID, CalendarContract.Calendars.ACCOUNT_NAME, CalendarContract.Calendars.ACCOUNT_TYPE,
            CalendarContract.Calendars.CALENDAR_DISPLAY_NAME, CalendarContract.Calendars.CALENDAR_COLOR,
            CalendarContract.Calendars.OWNER_ACCOUNT, CalendarContract.Calendars.CALENDAR_ACCESS_LEVEL,
            CalendarContract.Calendars.VISIBLE,
        ), null, null, CalendarContract.Calendars._ID)?.use { c ->
            while (c.moveToNext()) {
                calendars += buildJsonObject {
                    put("id", c.getLong(0).toString())
                    put("account_name", c.str(1)); put("account_type", c.str(2)); put("name", c.str(3))
                    put("color", c.getInt(4).toLong() and 0xFFFFFFFFL); put("owner", c.str(5))
                    put("access", c.getInt(6)); put("visible", c.getInt(7) != 0)
                }
            }
        }

        val instances = ArrayList<JsonObject>()
        val workingLocations = CalendarWorkingLocations.read(cr)
        val eventIds = LinkedHashSet<Long>()
        val uri = CalendarContract.Instances.CONTENT_URI.buildUpon().also {
            ContentUris.appendId(it, start); ContentUris.appendId(it, end)
        }.build()
        cr.query(uri, arrayOf(
            CalendarContract.Instances.EVENT_ID, CalendarContract.Instances.BEGIN, CalendarContract.Instances.END,
            CalendarContract.Instances.ALL_DAY, CalendarContract.Instances.TITLE, CalendarContract.Instances.EVENT_LOCATION,
            CalendarContract.Instances.DESCRIPTION, CalendarContract.Instances.CALENDAR_ID, CalendarContract.Instances.ORGANIZER,
            CalendarContract.Instances.STATUS, CalendarContract.Instances.SELF_ATTENDEE_STATUS, CalendarContract.Instances.ORIGINAL_ID,
            CalendarContract.Instances.RRULE, CalendarContract.Instances.UID_2445, CalendarContract.Instances.EVENT_TIMEZONE,
            CalendarContract.Instances.DTSTART, CalendarContract.Instances.RDATE,
        ), null, null, "${CalendarContract.Instances.BEGIN} ASC")?.use { c ->
            while (c.moveToNext()) {
                val eventId = c.getLong(0)
                val originalId = if (c.isNull(11)) null else c.getLong(11)
                if (workingLocations.excludes(eventId, originalId)) continue
                val allDay = c.getInt(3) != 0
                var begin = c.getLong(1)
                var finish = c.getLong(2)
                if (allDay) { begin = localMidnight(begin); finish = localMidnight(finish) }
                val rrule = c.str(12)
                val original = originalId?.toString().orEmpty()
                val recurring = rrule.isNotEmpty() || c.str(16).isNotEmpty() || original.isNotEmpty()
                eventIds += eventId
                instances += buildJsonObject {
                    put("event_id", eventId.toString())
                    if (original.isNotEmpty()) put("series_id", original)
                    put("calendar_id", c.getLong(7).toString())
                    put("begin", begin); put("end", finish); put("all_day", allDay)
                    put("title", c.str(4)); put("location", c.str(5)); put("description", c.str(6))
                    put("organizer", c.str(8)); put("status", if (c.isNull(9)) 1 else c.getInt(9))
                    put("self_status", c.getInt(10)); put("recurring", recurring)
                    put("first_of_series", rrule.isNotEmpty() && c.getLong(1) == c.getLong(15))
                    put("daily", rrule.split(';').any { it.trim().equals("FREQ=DAILY", ignoreCase = true) })
                    put("uid", c.str(13)); put("tz", c.str(14))
                }
            }
        }

        val attendees = HashMap<Long, ArrayList<JsonObject>>()
        val reminders = HashMap<Long, ArrayList<Int>>()
        for (chunk in eventIds.chunked(200)) {
            val inList = chunk.joinToString(",")
            cr.query(CalendarContract.Attendees.CONTENT_URI, arrayOf(
                CalendarContract.Attendees.EVENT_ID, CalendarContract.Attendees.ATTENDEE_NAME, CalendarContract.Attendees.ATTENDEE_EMAIL,
                CalendarContract.Attendees.ATTENDEE_RELATIONSHIP, CalendarContract.Attendees.ATTENDEE_STATUS,
                CalendarContract.Attendees.ATTENDEE_TYPE,
            ), "${CalendarContract.Attendees.EVENT_ID} IN ($inList)", null, null)?.use { c ->
                while (c.moveToNext()) {
                    attendees.getOrPut(c.getLong(0)) { ArrayList() } += buildJsonObject {
                        put("name", c.str(1)); put("email", c.str(2)); put("status", c.getInt(4))
                        put("organizer", c.getInt(3) == CalendarContract.Attendees.RELATIONSHIP_ORGANIZER)
                        if (c.getInt(5) == CalendarContract.Attendees.TYPE_RESOURCE) put("resource", true)
                    }
                }
            }
            cr.query(CalendarContract.Reminders.CONTENT_URI, arrayOf(
                CalendarContract.Reminders.EVENT_ID, CalendarContract.Reminders.MINUTES, CalendarContract.Reminders.METHOD,
            ), "${CalendarContract.Reminders.EVENT_ID} IN ($inList)", null, null)?.use { c ->
                while (c.moveToNext()) {
                    val method = c.getInt(2)
                    val minutes = c.getInt(1)
                    if ((method == CalendarContract.Reminders.METHOD_ALERT || method == CalendarContract.Reminders.METHOD_DEFAULT) && minutes >= 0) {
                        reminders.getOrPut(c.getLong(0)) { ArrayList() } += minutes
                    }
                }
            }
        }
        return mapOf(
            "calendars" to JsonArray(calendars),
            "instances" to JsonArray(instances),
            "attendees" to JsonObject(attendees.entries.associate { (id, list) -> id.toString() to JsonArray(list) }),
            "reminders" to JsonObject(reminders.entries.associate { (id, list) -> id.toString() to JsonArray(list.distinct().map { JsonPrimitive(it) }) }),
        )
    }

    /** Opens one instance in the phone's calendar app. */
    private fun openEvent(action: String, id: String, begin: Long, end: Long) {
        val eventId = id.toLongOrNull() ?: return
        try {
            app.startActivity(Intent(action, ContentUris.withAppendedId(CalendarContract.Events.CONTENT_URI, eventId))
                .putExtra(CalendarContract.EXTRA_EVENT_BEGIN_TIME, begin)
                .putExtra(CalendarContract.EXTRA_EVENT_END_TIME, end)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        } catch (e: Exception) {
            Log.w(TAG, "No calendar app opens events", e)
        }
    }
}
