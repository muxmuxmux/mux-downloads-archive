package io.most.app

import android.content.ContentUris
import android.content.Context
import android.database.Cursor
import android.provider.CalendarContract.Attendees
import android.provider.CalendarContract.Events
import android.provider.CalendarContract.Instances
import android.provider.CalendarContract.Reminders
import io.most.shared.CalendarHook
import io.most.shared.CalendarOccurrence
import io.most.shared.CalendarOccurrenceDetails
import io.most.shared.CalendarWorkingLocations
import io.most.shared.EventPerson
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import java.time.Instant
import java.time.ZoneId
import java.time.ZoneOffset

/** Date-range access for Calendar, independent of the conversation sync window. */
object CalendarWorkspaceAndroid {
    fun connect(context: Context) {
        val app = context.applicationContext
        CalendarHook.workspaceAvailable = true
        CalendarHook.occurrences = { calendars, from, to, zone ->
            withContext(Dispatchers.IO) { occurrences(app, calendars, from, to, ZoneId.of(zone)) }
        }
        CalendarHook.details = { id -> withContext(Dispatchers.IO) { details(app, id) } }
        CalendarHook.guestAccess = { calendar ->
            withContext(Dispatchers.IO) { CalendarProviderWrites.guestAccess(app, calendar) }
        }
        CalendarHook.editOptions = { event, calendar, zone ->
            withContext(Dispatchers.IO) { CalendarProviderWrites.editOptions(app, event, calendar, zone) }
        }
        CalendarHook.verifyNoticeProof = { proof ->
            withContext(Dispatchers.IO) { CalendarProviderWrites.verifyNoticeProof(app, proof) }
        }
        CalendarHook.write = { draft ->
            val saved = withContext(Dispatchers.IO) {
                val result = CalendarProviderWrites.save(app, draft)
                val proof = result.noticeProof
                if (proof == null) result else {
                    val accepted = try {
                        val response = AndroidCore.callBlocking("calendar.direct_notice_record_save", proof.recordParams())
                        ((response as? JsonObject)?.get("recorded") as? JsonPrimitive)?.booleanOrNull == true
                    } catch (e: CancellationException) {
                        throw e
                    } catch (_: Exception) {
                        false
                    }
                    if (accepted) result else result.copy(noticeProof = null)
                }
            }
            CalendarHook.changed.value++
            CalendarHook.resync?.invoke()
            saved
        }
    }

    private fun occurrences(
        context: Context, calendars: Set<String>, from: Long, to: Long, zone: ZoneId,
    ): List<CalendarOccurrence> {
        if (calendars.isEmpty()) return emptyList()
        require(calendars.all { it.toLongOrNull() != null })
        // The provider stores all-day bounds at UTC midnight. Read either edge before converting
        // those dates to the display zone. Timed events already carry absolute start and end.
        val day = 86_400_000L
        val uri = Instances.CONTENT_URI.buildUpon().also {
            ContentUris.appendId(it, from - day)
            ContentUris.appendId(it, to + day)
        }.build()
        val projection = arrayOf(
            Instances.EVENT_ID, Instances.CALENDAR_ID, Instances.BEGIN, Instances.END, Instances.ALL_DAY,
            Instances.TITLE, Instances.EVENT_LOCATION, Instances.DESCRIPTION, Instances.ORGANIZER,
            Instances.EVENT_TIMEZONE, Instances.STATUS, Instances.UID_2445, Instances.ORIGINAL_INSTANCE_TIME,
            Instances.ORIGINAL_ID, Instances.RRULE, Instances.RDATE,
        )
        val resolver = context.contentResolver
        val workingLocations = CalendarWorkingLocations.read(resolver)
        val results = mutableListOf<CalendarOccurrence>()
        for (chunk in calendars.chunked(200)) {
            val selection = "${Instances.CALENDAR_ID} IN (${chunk.joinToString(",") { "?" }})"
            resolver.query(uri, projection, selection, chunk.toTypedArray(), "${Instances.BEGIN} ASC")
                ?.use { cursor ->
                    while (cursor.moveToNext()) {
                        val eventId = cursor.getLong(0)
                        val originalId = if (cursor.isNull(13)) null else cursor.getLong(13)
                        if (workingLocations.excludes(eventId, originalId)) continue
                        val allDay = cursor.getInt(4) != 0
                        val start = cursor.getLong(2).let { if (allDay) allDayInZone(it, zone) else it }
                        val end = cursor.getLong(3).let { if (allDay) allDayInZone(it, zone) else it }
                        if (start >= to || maxOf(end, start + 1) <= from) continue
                        results += CalendarOccurrence(
                            eventId.toString(), cursor.getLong(1).toString(), start, end, allDay,
                            cursor.text(5), cursor.text(6), cursor.text(7), cursor.text(8), cursor.text(9),
                            cursor.getInt(10) == Events.STATUS_CANCELED, uid = cursor.text(11),
                            originalStart = if (cursor.isNull(12)) 0 else cursor.getLong(12).let { if (allDay) allDayInZone(it, zone) else it },
                            providerStart = cursor.getLong(2), providerEnd = cursor.getLong(3),
                            recurring = originalId != null || !cursor.isNull(12) ||
                                cursor.text(14).isNotBlank() || cursor.text(15).isNotBlank(),
                            recurrenceRule = cursor.text(14),
                        )
                    }
                } ?: error("Calendar could not be read")
        }
        return results.distinctBy { it.key }.sortedBy { it.start }
    }

    private fun details(context: Context, eventId: String): CalendarOccurrenceDetails {
        require(eventId.toLongOrNull() != null)
        val resolver = context.contentResolver
        val selfStatus = resolver.query(
            ContentUris.withAppendedId(Events.CONTENT_URI, eventId.toLong()),
            arrayOf(Events.IS_ORGANIZER, Events.SELF_ATTENDEE_STATUS), null, null, null,
        )?.use { if (it.moveToFirst() && it.getInt(0) == 0) response(it.getInt(1)) else null }
        val people = mutableListOf<EventPerson>()
        resolver.query(
            Attendees.CONTENT_URI,
            arrayOf(Attendees.ATTENDEE_NAME, Attendees.ATTENDEE_EMAIL, Attendees.ATTENDEE_STATUS,
                Attendees.ATTENDEE_RELATIONSHIP, Attendees.ATTENDEE_TYPE),
            "${Attendees.EVENT_ID} = ?", arrayOf(eventId), null,
        )?.use {
            while (it.moveToNext()) {
                val status = response(it.getInt(2))
                val role = if (it.getInt(3) == Attendees.RELATIONSHIP_ORGANIZER) "organizer" else when (it.getInt(4)) {
                    Attendees.TYPE_REQUIRED -> "required"
                    Attendees.TYPE_OPTIONAL -> "optional"
                    Attendees.TYPE_RESOURCE -> "resource"
                    else -> ""
                }
                people += EventPerson(it.text(0), it.text(1), status, role)
            }
        }
        val reminders = mutableSetOf<Int>()
        resolver.query(
            Reminders.CONTENT_URI, arrayOf(Reminders.MINUTES, Reminders.METHOD),
            "${Reminders.EVENT_ID} = ?", arrayOf(eventId), null,
        )?.use {
            while (it.moveToNext()) {
                val method = it.getInt(1)
                if (method == Reminders.METHOD_ALERT || method == Reminders.METHOD_DEFAULT) {
                    it.getInt(0).takeIf { minutes -> minutes >= 0 }?.let { minutes -> reminders += minutes }
                }
            }
        }
        return CalendarOccurrenceDetails(people, reminders.sortedDescending(), selfStatus = selfStatus)
    }

    private fun response(status: Int): String = when (status) {
        Attendees.ATTENDEE_STATUS_ACCEPTED -> "accepted"
        Attendees.ATTENDEE_STATUS_DECLINED -> "declined"
        Attendees.ATTENDEE_STATUS_TENTATIVE -> "tentative"
        Attendees.ATTENDEE_STATUS_INVITED -> "invited"
        else -> ""
    }

    private fun Cursor.text(i: Int) = getString(i).orEmpty()

    private fun allDayInZone(ms: Long, zone: ZoneId): Long =
        Instant.ofEpochMilli(ms).atZone(ZoneOffset.UTC).toLocalDate().atStartOfDay(zone).toInstant().toEpochMilli()

}
