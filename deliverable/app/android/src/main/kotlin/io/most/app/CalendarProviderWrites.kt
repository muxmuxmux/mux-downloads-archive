package io.most.app

import android.Manifest
import android.content.ContentResolver
import android.content.ContentProviderOperation
import android.content.ContentUris
import android.content.ContentValues
import android.content.Context
import android.content.OperationApplicationException
import android.content.pm.PackageManager
import android.net.Uri
import android.os.RemoteException
import android.provider.CalendarContract
import android.provider.CalendarContract.Attendees
import android.provider.CalendarContract.Calendars
import android.provider.CalendarContract.Events
import android.provider.CalendarContract.Instances
import android.provider.CalendarContract.Reminders
import io.most.shared.CalendarDraft
import io.most.shared.CalendarEditOption
import io.most.shared.CalendarEditScope
import io.most.shared.CalendarGuest
import io.most.shared.CalendarGuestAccess
import io.most.shared.CalendarOccurrence
import io.most.shared.CalendarSaveResult
import io.most.shared.CalendarSavedNoticeProof
import io.most.shared.CalendarWriteProblem
import io.most.shared.WorkspaceCalendar
import io.most.shared.calendarGuestEmail
import io.most.shared.calendarGuestDelta
import java.time.Instant
import java.time.ZoneId
import java.time.ZoneOffset
import java.security.MessageDigest

/** CalendarContract writes are explicit user actions against the phone's calendar provider. */
internal object CalendarProviderWrites {
    fun guestAccess(context: Context, calendar: WorkspaceCalendar): CalendarGuestAccess {
        val access = calendarAccess(context, calendar.id.toLong(), calendar.accountName, calendar.accountType)
        return CalendarGuestAccess(access?.guestType != null, access?.owner.orEmpty(),
            directNotices = access?.ownsCalendar == true && access.canonicalId == calendar.accountId,
            canInvite = access?.supportsGuestInvites == true)
    }

    fun save(context: Context, draft: CalendarDraft): CalendarSaveResult {
        if (context.checkSelfPermission(Manifest.permission.WRITE_CALENDAR) != PackageManager.PERMISSION_GRANTED) {
            throw CalendarWriteProblem("Allow calendar editing to save this event.")
        }
        val id = requireNotNull(draft.calendarId.toLongOrNull())
        return try {
            val access = calendarAccess(context, id, draft.accountName, draft.accountType)
                ?: throw CalendarWriteProblem("This calendar is no longer writable.")
            if (draft.requireInvitationSupport && !access.supportsGuestInvites) {
                throw CalendarWriteProblem("This calendar no longer supports guest invitations.")
            }
            if (draft.edit == null) create(context, id, access, draft)
            else {
                if (draft.notice != null) throw CalendarWriteProblem("Direct notices start from a new event.")
                CalendarSaveResult(edit(context, id, access, draft).toString())
            }
        } catch (e: OperationApplicationException) {
            throw CalendarWriteProblem("The calendar changed or rejected the save. Your edits are still here.")
        } catch (e: SecurityException) {
            throw CalendarWriteProblem("Calendar editing permission is no longer available.")
        } catch (e: RemoteException) {
            throw CalendarWriteProblem("The calendar did not confirm the save. Check the calendar before trying again.", outcomeUnknown = true)
        }
    }

    private fun create(context: Context, id: Long, access: CalendarWriteAccess, draft: CalendarDraft): CalendarSaveResult {
        require(draft.title.isNotBlank() && draft.end > draft.start)
        val cr = context.contentResolver
        val zone = ZoneId.of(draft.zone)
        checkAlertLimit(access, draft.alerts.size)
        if (draft.guests.isNotEmpty() && access.guestType == null) {
            throw CalendarWriteProblem("This calendar does not support adding guests.")
        }
        val organizer = access.owner
        val guests = calendarGuestDelta(emptyList(), draft.guests, setOf(organizer)).added
        val start = if (draft.allDay) allDayInUtc(draft.start, zone) else draft.start
        val end = if (draft.allDay) allDayInUtc(draft.end, zone) else draft.end
        val timeZone = if (draft.allDay) "UTC" else zone.id
        val marker = draft.notice?.let { notice ->
            if (!access.ownsCalendar || draft.calendarAccountId != "androidcalendar:${draft.accountType}/${draft.accountName}") {
                throw CalendarWriteProblem("Choose a calendar you own to review direct notices.")
            }
            if (notice.profileId.isBlank() || !noticeId.matches(notice.operationId)) {
                throw CalendarWriteProblem("The direct notice review could not be verified.")
            }
            "${notice.operationId}@most.local"
        }
        val event = ContentProviderOperation.newInsert(Events.CONTENT_URI)
            .withValue(Events.CALENDAR_ID, id)
            .withValue(Events.TITLE, draft.title.trim())
            .withValue(Events.DTSTART, start)
            .withValue(Events.DTEND, end)
            .withValue(Events.EVENT_TIMEZONE, timeZone)
            .withValue(Events.EVENT_END_TIMEZONE, timeZone)
            .withValue(Events.ALL_DAY, if (draft.allDay) 1 else 0)
            .withValue(Events.EVENT_LOCATION, draft.location.trim())
            .withValue(Events.DESCRIPTION, draft.description.trim())
            .withValue(Events.HAS_ATTENDEE_DATA, 1)
        if (organizer.isNotBlank()) event.withValue(Events.ORGANIZER, organizer)
        if (marker != null) event.withValue(Events.UID_2445, marker)
        val operations = arrayListOf<ContentProviderOperation>()
        if (marker != null) operations += noticeMarkerQuery(id, marker).assertCount(0)
        val inserted = EventTarget.Inserted(operations.size)
        operations += event.build()
        val guestType = access.guestType
        if (guestType != null) {
            operations += attendeeInsert(inserted, CalendarGuest(organizer), guestType, organizer = true)
            for (guest in guests) operations += attendeeInsert(inserted, guest, guestType)
        }
        for (minutes in draft.alerts) operations += reminderInsert(inserted, minutes)
        // Guard against the calendar being removed, reassigned, or losing access during the save.
        operations += calendarAssertion(id, access)
        val committed = cr.applyBatch(CalendarContract.AUTHORITY, operations).getOrNull(inserted.index)?.uri
        val eventId = committed?.takeIf { it.authority == CalendarContract.AUTHORITY }
            ?.lastPathSegment?.toLongOrNull()?.takeIf { it > 0 }
            ?: throw CalendarWriteProblem("The calendar did not confirm the save. Check the calendar before trying again.", outcomeUnknown = true)
        val proof = if (marker == null) null else {
            // The event is already committed here. A failed read leaves review unavailable.
            runCatching { noticeProof(context, id, eventId, draft, marker, start, end, timeZone) }.getOrNull()
        }
        return CalendarSaveResult(eventId.toString(), proof)
    }

    private fun noticeProof(
        context: Context, calendarId: Long, eventId: Long, draft: CalendarDraft,
        marker: String, start: Long, end: Long, timeZone: String,
    ): CalendarSavedNoticeProof? {
        val notice = draft.notice ?: return null
        val access = calendarAccess(context, calendarId, draft.accountName, draft.accountType) ?: return null
        if (!access.ownsCalendar) return null
        val displayZone = ZoneId.systemDefault()
        fun display(ms: Long): Long = if (draft.allDay) Instant.ofEpochMilli(ms).atZone(ZoneOffset.UTC)
            .toLocalDate().atStartOfDay(displayZone).toInstant().toEpochMilli() else ms
        val normalizedStart = display(start)
        val normalizedEnd = display(end)
        if (normalizedEnd <= normalizedStart) return null
        val proof = CalendarSavedNoticeProof(notice, draft.calendarAccountId, calendarId.toString(), eventId.toString(),
            marker, start, end, normalizedStart, normalizedEnd, draft.allDay, if (draft.allDay) displayZone.id else timeZone,
            draft.title.trim())
        val event = noticeRow(context.contentResolver, eventId) ?: return null
        if (!event.matchesNotice(proof) || event.text(Events.EVENT_LOCATION) != draft.location.trim() ||
            event.text(Events.DESCRIPTION) != draft.description.trim()) return null
        val expected = notice.attendeeEmails ?: return proof
        if (event[Events.HAS_ATTENDEE_DATA] != "1") return null
        val actual = noticeAttendees(context.contentResolver, eventId, access) ?: return null
        return proof.copy(verifiedAttendees = actual).takeIf { actual.toSet() == expected.map { it.lowercase() }.toSet() }
    }

    fun verifyNoticeProof(context: Context, proof: CalendarSavedNoticeProof): Boolean {
        val calendarId = proof.calendarId.toLongOrNull() ?: return false
        val eventId = proof.eventId.toLongOrNull() ?: return false
        if (!noticeId.matches(proof.request.operationId) || proof.uid != "${proof.request.operationId}@most.local") return false
        return try {
            val access = calendarAccess(context, calendarId) ?: return false
            access.ownsCalendar && access.canonicalId == proof.calendarAccountId &&
                noticeRow(context.contentResolver, eventId)?.matchesNotice(proof) == true &&
                (proof.verifiedAttendees == null || noticeAttendees(context.contentResolver, eventId, access) == proof.verifiedAttendees)
        } catch (_: Exception) {
            false
        }
    }

    private fun noticeRow(cr: ContentResolver, eventId: Long): ProviderRow? =
        readRows(cr, ProviderQuery(ContentUris.withAppendedId(Events.CONTENT_URI, eventId)), eventColumns).singleOrNull()

    private fun noticeAttendees(cr: ContentResolver, eventId: Long, access: CalendarWriteAccess): List<String>? {
        val guestRows = readRows(cr, childQuery(Attendees.CONTENT_URI, Attendees.EVENT_ID, eventId), attendeeColumns)
            .filterNot { it[Attendees.ATTENDEE_RELATIONSHIP]?.toIntOrNull() == Attendees.RELATIONSHIP_ORGANIZER }
        val addresses = guestRows.map {
            calendarGuestEmail(it.text(Attendees.ATTENDEE_EMAIL))?.lowercase() ?: return null
        }.filterNot { it.equals(access.owner, ignoreCase = true) }
        return addresses.distinct().sorted()
    }

    private fun ProviderRow.matchesNotice(proof: CalendarSavedNoticeProof): Boolean {
        val timeZone = if (proof.allDay) "UTC" else proof.tz
        val expected = mapOf(Events._ID to proof.eventId, Events.CALENDAR_ID to proof.calendarId, Events.UID_2445 to proof.uid,
            Events.DTSTART to proof.providerStart.toString(), Events.DTEND to proof.providerEnd.toString(),
            Events.ALL_DAY to if (proof.allDay) "1" else "0", Events.EVENT_TIMEZONE to timeZone,
            Events.EVENT_END_TIMEZONE to timeZone, Events.TITLE to proof.title, Events.IS_ORGANIZER to "1")
        return expected.all { (key, value) -> get(key) == value } && get(Events.DELETED) != "1" &&
            get(Events.LAST_SYNCED) != "1" && get(Events.STATUS)?.toIntOrNull() != Events.STATUS_CANCELED &&
            get(Events.RRULE).isNullOrBlank() && get(Events.RDATE).isNullOrBlank() &&
            get(Events.ORIGINAL_ID).isNullOrBlank() && get(Events.ORIGINAL_INSTANCE_TIME) == null &&
            get(Events.ORIGINAL_SYNC_ID).isNullOrBlank()
    }

    private fun noticeMarkerQuery(calendarId: Long, marker: String) = ProviderQuery(Events.CONTENT_URI,
        "${Events.CALENDAR_ID}=? AND ${Events.UID_2445}=? AND ${Events.DELETED}=0 AND ${Events.LAST_SYNCED}=0",
        listOf(calendarId.toString(), marker),
    )

    private val noticeId = Regex("[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}")

    fun editOptions(
        context: Context, source: CalendarOccurrence, calendar: WorkspaceCalendar, displayZone: String,
    ): List<CalendarEditOption> {
        if (!calendar.shown || !calendar.writable || calendar.id != source.calendarId || source.cancelled) return emptyList()
        val id = calendar.id.toLongOrNull() ?: return emptyList()
        val access = calendarAccess(context, id, calendar.accountName, calendar.accountType) ?: return emptyList()
        val state = editState(context.contentResolver, source, id, access) ?: return emptyList()
        return state.scopes.map { scope ->
            val startZone = if (source.allDay) "UTC" else validZone(state.event[Events.EVENT_TIMEZONE], displayZone)
            val endZone = if (source.allDay) "UTC" else validZone(state.event[Events.EVENT_END_TIMEZONE], startZone)
            CalendarEditOption(
                source, scope, state.revision, calendar, source.providerStart, source.providerEnd, source.allDay,
                startZone, endZone, state.event.text(Events.TITLE), state.event.text(Events.EVENT_LOCATION),
                state.event.text(Events.DESCRIPTION), state.guests, CalendarGuestAccess(
                    state.canChangeGuests, state.organizer, canInvite = state.canChangeGuests && access.supportsGuestInvites,
                ),
                state.hasGuests, state.alerts,
            )
        }
    }

    private fun edit(context: Context, id: Long, access: CalendarWriteAccess, draft: CalendarDraft): Long {
        val edit = requireNotNull(draft.edit)
        val original = edit.option
        val source = original.source
        val cr = context.contentResolver
        val eventId = source.eventId.toLong()
        fun stale(): Nothing = throw CalendarWriteProblem("This event changed. Open it again for the latest version. Your draft is still here.")
        val state = editState(cr, source, id, access) ?: stale()
        if (state.revision != original.revision || original.scope !in state.scopes) stale()
        val occurrence = original.scope == CalendarEditScope.Occurrence
        val allDayChanged = original.allDay != draft.allDay
        if (allDayChanged && !(edit.startChanged && edit.endChanged)) stale()
        val timeChange = edit.startChanged || edit.endChanged
        if (timeChange && original.scope == CalendarEditScope.Series) {
            throw CalendarWriteProblem("Use the phone calendar to change the recurring schedule.")
        }
        if (timeChange && draft.end <= draft.start) throw CalendarWriteProblem("The event must end after it starts.")
        val differences = ContentValues()
        fun textChange(column: String, value: String) {
            if (value != state.event.text(column)) differences.put(column, value.trim())
        }
        textChange(Events.TITLE, draft.title)
        textChange(Events.EVENT_LOCATION, draft.location)
        textChange(Events.DESCRIPTION, draft.description)
        if (allDayChanged) differences.put(Events.ALL_DAY, if (draft.allDay) 1 else 0)
        if (edit.startChanged) {
            differences.put(Events.DTSTART, draft.start)
            if (allDayChanged) differences.put(Events.EVENT_TIMEZONE, draft.zone)
        }
        if (edit.endChanged && allDayChanged) differences.put(Events.EVENT_END_TIMEZONE, draft.endZone)

        val guestChanges = calendarGuestDelta(state.guests, draft.guests, setOf(access.owner, state.organizer))
        if (guestChanges.changed && !state.canChangeGuests) throw CalendarWriteProblem("This event does not allow guest changes.")
        val alertIds = state.reminders.filter { it.alertMinutes()?.let { minutes -> minutes !in draft.alerts } == true }
        val newAlerts = draft.alerts.filterNot { it in state.alerts }
        if (newAlerts.isNotEmpty()) checkAlertLimit(access, state.reminders.size - alertIds.size + newAlerts.size)
        val alertChange = alertIds.isNotEmpty() || newAlerts.isNotEmpty()
        if (!timeChange && differences.size() == 0 && !guestChanges.changed && !alertChange) return eventId

        val ops = arrayListOf(calendarAssertion(id, access), state.event.assertAt(Events.CONTENT_URI))
        ops += occurrenceQuery(source).assertCount(1)
        ops += assertRows(Attendees.CONTENT_URI, Attendees.EVENT_ID, eventId, state.attendees)
        ops += assertRows(Reminders.CONTENT_URI, Reminders.EVENT_ID, eventId, state.reminders)
        val target = if (occurrence) {
            ops += otherExceptions(source, state.event).assertCount(0)
            val index = ops.size
            val exception = ContentProviderOperation.newInsert(ContentUris.withAppendedId(Events.CONTENT_EXCEPTION_URI, eventId))
                .withValues(differences)
                .withValue(Events.ORIGINAL_INSTANCE_TIME, source.providerStart)
            if (timeChange) {
                val length = draft.end - draft.start
                val duration = if (draft.allDay) "P${length / 86_400_000}D" else "P${maxOf(1, length / 1000)}S"
                exception.withValue(Events.DURATION, duration)
            }
            ops += exception.build()
            EventTarget.Inserted(index)
        } else EventTarget.Existing(eventId)

        // The exception endpoint derives an end from DURATION. Keep the exact end if a draft
        // changed it, including when the other boundary retained provider seconds or milliseconds.
        if (edit.endChanged || (occurrence && timeChange)) differences.put(Events.DTEND, draft.end)
        if (alertChange) differences.put(Events.HAS_ALARM,
            if (state.reminders.size - alertIds.size + newAlerts.size > 0) 1 else 0)
        if (!occurrence || timeChange || alertChange) {
            if (differences.size() == 0) differences.put(Events.HAS_ATTENDEE_DATA, state.event[Events.HAS_ATTENDEE_DATA])
            ops += updateEvent(target, differences)
        }
        for (row in state.guestRows.filter { it.guestKey() in guestChanges.removed }) {
            ops += row.deleteFrom(Attendees.CONTENT_URI, Attendees.EVENT_ID, target)
        }
        val type = access.guestType
        if (type != null) for (guest in guestChanges.added) ops += attendeeInsert(target, guest, type)
        for (row in alertIds) ops += row.deleteFrom(Reminders.CONTENT_URI, Reminders.EVENT_ID, target)
        for (minutes in newAlerts) ops += reminderInsert(target, minutes)
        val results = cr.applyBatch(CalendarContract.AUTHORITY, ops)
        return when (target) {
            is EventTarget.Existing -> target.id
            is EventTarget.Inserted -> results.getOrNull(target.index)?.uri?.takeIf { it.authority == CalendarContract.AUTHORITY }
                ?.lastPathSegment?.toLongOrNull()?.takeIf { it > 0 }
                ?: throw CalendarWriteProblem("The calendar did not confirm the save. Check the calendar before trying again.", outcomeUnknown = true)
        }
    }

    private fun updateEvent(target: EventTarget, values: ContentValues): ContentProviderOperation {
        val operation = ContentProviderOperation.newUpdate(Events.CONTENT_URI).withValues(values)
        target.select(operation, Events._ID, emptyList())
        return operation.withExpectedCount(1).build()
    }

    private fun editState(cr: ContentResolver, source: CalendarOccurrence, id: Long, access: CalendarWriteAccess): EditState? {
        val eventId = source.eventId.toLongOrNull() ?: return null
        val event = readRows(cr, ProviderQuery(ContentUris.withAppendedId(Events.CONTENT_URI, eventId)), eventColumns)
            .singleOrNull() ?: return null
        if (event[Events.CALENDAR_ID]?.toLongOrNull() != id || source.calendarId != id.toString() ||
            (source.uid.isNotBlank() && event.text(Events.UID_2445) != source.uid) ||
            event[Events.DELETED] == "1" || event[Events.LAST_SYNCED] == "1" ||
            event[Events.STATUS]?.toIntOrNull() == Events.STATUS_CANCELED ||
            (event[Events.ALL_DAY] == "1") != source.allDay ||
            (event[Events.IS_ORGANIZER] != "1" && event[Events.GUESTS_CAN_MODIFY] != "1") ||
            readRows(cr, occurrenceQuery(source), arrayOf(Instances.EVENT_ID)).size != 1) return null

        val exception = event[Events.ORIGINAL_INSTANCE_TIME] != null || !event[Events.ORIGINAL_ID].isNullOrBlank() ||
            !event[Events.ORIGINAL_SYNC_ID].isNullOrBlank()
        val recurring = !event[Events.RRULE].isNullOrBlank() || !event[Events.RDATE].isNullOrBlank()
        if (recurring && exception) return null
        val scopes = when {
            exception -> listOf(CalendarEditScope.Exception)
            !recurring -> listOf(CalendarEditScope.Single)
            else -> buildList {
                if (!event[Events.RRULE].isNullOrBlank() && !event[Events.DURATION].isNullOrBlank() &&
                    readRows(cr, otherExceptions(source, event), arrayOf(Events._ID)).isEmpty()) {
                    add(CalendarEditScope.Occurrence)
                }
                add(CalendarEditScope.Series)
            }
        }
        val attendees = readRows(cr, childQuery(Attendees.CONTENT_URI, Attendees.EVENT_ID, eventId), attendeeColumns)
        val reminders = readRows(cr, childQuery(Reminders.CONTENT_URI, Reminders.EVENT_ID, eventId), reminderColumns)
        return EditState(event, attendees, reminders, access, scopes)
    }

    private data class EditState(
        val event: ProviderRow, val attendees: List<ProviderRow>, val reminders: List<ProviderRow>,
        val access: CalendarWriteAccess, val scopes: List<CalendarEditScope>,
    ) {
        val organizer get() = event.text(Events.ORGANIZER).ifBlank { access.owner }
        val canChangeGuests get() =
            event[Events.IS_ORGANIZER] == "1" && event[Events.HAS_ATTENDEE_DATA] == "1" && access.guestType != null
        val guestRows get() = attendees.filter {
            it.text(Attendees.ATTENDEE_RELATIONSHIP).toIntOrNull() != Attendees.RELATIONSHIP_ORGANIZER &&
                it.guestKey() !in setOf(access.owner.lowercase(), organizer.lowercase())
        }
        val guests get() = guestRows.mapNotNull { row ->
            calendarGuestEmail(row.text(Attendees.ATTENDEE_EMAIL))?.let { CalendarGuest(it, row.text(Attendees.ATTENDEE_NAME)) }
        }.distinctBy { it.email.lowercase() }
        val hasGuests get() = guestRows.isNotEmpty() || event[Events.HAS_ATTENDEE_DATA] != "1"
        val alerts get() = reminders.mapNotNull { it.alertMinutes() }.distinct().sortedDescending()
        val revision get() = revisionFor(listOf(event) + attendees + reminders, access, attendees.size, reminders.size)
    }

    private fun validZone(raw: String?, fallback: String): String =
        raw?.let { runCatching { ZoneId.of(it).id }.getOrNull() } ?: fallback

    private fun occurrenceQuery(source: CalendarOccurrence): ProviderQuery {
        val uri = Instances.CONTENT_URI.buildUpon().also {
            ContentUris.appendId(it, source.providerStart)
            ContentUris.appendId(it, maxOf(source.providerStart + 1, source.providerEnd))
        }.build()
        return ProviderQuery(uri,
            "${Instances.EVENT_ID}=? AND ${Instances.CALENDAR_ID}=? AND ${Instances.BEGIN}=? AND ${Instances.END}=?",
            listOf(source.eventId, source.calendarId, source.providerStart.toString(), source.providerEnd.toString()))
    }

    private fun otherExceptions(source: CalendarOccurrence, event: ProviderRow): ProviderQuery {
        val keys = mutableListOf(source.calendarId, source.providerStart.toString(), source.eventId)
        val syncId = event[Events._SYNC_ID]?.takeIf { it.isNotBlank() }
        if (syncId != null) keys += syncId
        val original = if (syncId == null) "${Events.ORIGINAL_ID}=?" else "(${Events.ORIGINAL_ID}=? OR ${Events.ORIGINAL_SYNC_ID}=?)"
        return ProviderQuery(Events.CONTENT_URI,
            "${Events.CALENDAR_ID}=? AND ${Events.ORIGINAL_INSTANCE_TIME}=? AND $original AND ${Events.DELETED}=0 AND ${Events.LAST_SYNCED}=0",
            keys)
    }

    private data class ProviderQuery(val uri: Uri, val selection: String? = null, val arguments: List<String> = emptyList()) {
        fun assertCount(count: Int): ContentProviderOperation = ContentProviderOperation.newAssertQuery(uri)
            .withSelection(selection, arguments.toTypedArray()).withExpectedCount(count).build()
    }

    private fun readRows(cr: ContentResolver, query: ProviderQuery, columns: Array<String>): List<ProviderRow> =
        cr.query(query.uri, columns, query.selection, query.arguments.toTypedArray(), null)?.use { cursor ->
            buildList {
                while (cursor.moveToNext()) add(ProviderRow(columns.indices.associate { columns[it] to cursor.getString(it) }))
            }.sortedBy { it[Events._ID]?.toLongOrNull() }
        } ?: throw CalendarWriteProblem("The calendar provider could not load this event.")

    private fun childQuery(uri: Uri, parent: String, eventId: Long): ProviderQuery =
        ProviderQuery(uri, "$parent=?", listOf(eventId.toString()))

    private fun assertRows(uri: Uri, parent: String, eventId: Long, rows: List<ProviderRow>): List<ContentProviderOperation> =
        listOf(childQuery(uri, parent, eventId).assertCount(rows.size)) + rows.map { it.assertAt(uri) }

    private data class ProviderRow(val values: Map<String, String?>) {
        operator fun get(column: String): String? = values[column]
        fun text(column: String): String = get(column).orEmpty()
        fun guestKey(): String = text(Attendees.ATTENDEE_EMAIL).trim().lowercase()
        fun alertMinutes(): Int? = get(Reminders.MINUTES)?.toIntOrNull()?.takeIf {
            it >= 0 && get(Reminders.METHOD)?.toIntOrNull() in setOf(Reminders.METHOD_ALERT, Reminders.METHOD_DEFAULT)
        }
        fun assertAt(uri: Uri): ContentProviderOperation =
            ContentProviderOperation.newAssertQuery(uri).withSelection("${Events._ID}=?", arrayOf(text(Events._ID)))
                .apply { for ((column, value) in values) withValue(column, value) }
                .withExpectedCount(1).build()

        fun deleteFrom(uri: Uri, parent: String, target: EventTarget): ContentProviderOperation {
            val operation = ContentProviderOperation.newDelete(uri)
            val filters = if (target is EventTarget.Existing) listOf(Events._ID to get(Events._ID))
                else values.filterKeys { it != Events._ID && it != parent }.toList()
            target.select(operation, parent, filters)
            return operation.withExpectedCount(1).build()
        }
    }

    private fun revisionFor(rows: List<ProviderRow>, access: CalendarWriteAccess, guests: Int, alerts: Int): String {
        val digest = MessageDigest.getInstance("SHA-256")
        fun add(value: String?) {
            digest.update((value?.length?.toString() ?: "-").encodeToByteArray())
            digest.update(':'.code.toByte())
            if (value != null) digest.update(value.encodeToByteArray())
        }
        add(access.toString())
        add(guests.toString())
        add(alerts.toString())
        for (row in rows) for (value in row.values.values) add(value)
        return digest.digest().joinToString("") { "%02x".format(it) }
    }

    private val eventColumns = arrayOf(
        Events._ID, Events.CALENDAR_ID, Events.TITLE, Events.EVENT_LOCATION, Events.DESCRIPTION, Events.ALL_DAY,
        Events.DTSTART, Events.DTEND, Events.EVENT_TIMEZONE, Events.EVENT_END_TIMEZONE, Events.DURATION,
        Events.RRULE, Events.RDATE, Events.EXRULE, Events.EXDATE, Events.ORGANIZER, Events.IS_ORGANIZER,
        Events.GUESTS_CAN_MODIFY, Events.HAS_ATTENDEE_DATA, Events.ORIGINAL_ID, Events.ORIGINAL_INSTANCE_TIME,
        Events.ORIGINAL_SYNC_ID, Events.STATUS, Events.UID_2445, Events._SYNC_ID, Events.DELETED, Events.LAST_SYNCED,
    )

    private val attendeeColumns = arrayOf(
        Attendees._ID, Attendees.EVENT_ID, Attendees.ATTENDEE_EMAIL, Attendees.ATTENDEE_NAME,
        Attendees.ATTENDEE_RELATIONSHIP, Attendees.ATTENDEE_TYPE, Attendees.ATTENDEE_STATUS,
    )

    private val reminderColumns = arrayOf(Reminders._ID, Reminders.EVENT_ID, Reminders.MINUTES, Reminders.METHOD)

    private data class CalendarWriteAccess(
        val accountName: String?,
        val accountType: String?,
        val accessLevel: Int,
        val maxReminders: Int?,
        val ownerColumn: String?,
        val attendeeTypes: String?,
        val syncEvents: Int?,
    ) {
        val owner: String get() = calendarGuestEmail(ownerColumn.orEmpty()).orEmpty()
        val canonicalId: String get() = "androidcalendar:${accountType.orEmpty()}/${accountName.orEmpty()}"
        val ownsCalendar: Boolean get() = accessLevel >= Calendars.CAL_ACCESS_OWNER &&
            !accountName.isNullOrBlank() && accountName.equals(ownerColumn, ignoreCase = true)
        val supportsGuestInvites: Boolean get() = ownsCalendar && guestType != null && syncEvents == 1 &&
            !accountType.isNullOrBlank() && !accountType.equals(CalendarContract.ACCOUNT_TYPE_LOCAL, ignoreCase = true)
        val guestType: Int? get() {
            if (owner.isEmpty()) return null
            val allowed = attendeeTypes?.split(',')?.mapNotNull { it.trim().toIntOrNull() }
                ?: listOf(Attendees.TYPE_REQUIRED)
            return listOf(Attendees.TYPE_REQUIRED, Attendees.TYPE_OPTIONAL).firstOrNull { it in allowed }
        }
    }

    private fun calendarAccess(context: Context, id: Long, accountName: String, accountType: String): CalendarWriteAccess? =
        calendarAccess(context, id)?.takeIf { it.accountName.orEmpty() == accountName && it.accountType.orEmpty() == accountType }

    private fun calendarAccess(context: Context, id: Long): CalendarWriteAccess? =
        context.contentResolver.query(
            ContentUris.withAppendedId(Calendars.CONTENT_URI, id),
            arrayOf(Calendars.ACCOUNT_NAME, Calendars.ACCOUNT_TYPE, Calendars.CALENDAR_ACCESS_LEVEL,
                Calendars.MAX_REMINDERS, Calendars.OWNER_ACCOUNT, Calendars.ALLOWED_ATTENDEE_TYPES, Calendars.SYNC_EVENTS),
            null, null, null,
        )?.use {
            if (!it.moveToFirst() || it.getInt(2) < Calendars.CAL_ACCESS_CONTRIBUTOR) null
            else CalendarWriteAccess(
                it.getString(0), it.getString(1), it.getInt(2), if (it.isNull(3)) null else it.getInt(3),
                it.getString(4), it.getString(5), if (it.isNull(6)) null else it.getInt(6),
            )
        }

    private fun calendarAssertion(id: Long, access: CalendarWriteAccess) =
        ContentProviderOperation.newAssertQuery(ContentUris.withAppendedId(Calendars.CONTENT_URI, id))
            .withValue(Calendars.ACCOUNT_NAME, access.accountName)
            .withValue(Calendars.ACCOUNT_TYPE, access.accountType)
            .withValue(Calendars.CALENDAR_ACCESS_LEVEL, access.accessLevel)
            .withValue(Calendars.MAX_REMINDERS, access.maxReminders)
            .withValue(Calendars.OWNER_ACCOUNT, access.ownerColumn)
            .withValue(Calendars.ALLOWED_ATTENDEE_TYPES, access.attendeeTypes)
            .withValue(Calendars.SYNC_EVENTS, access.syncEvents)
            .withExpectedCount(1)
            .build()

    private fun attendeeInsert(target: EventTarget, guest: CalendarGuest, type: Int, organizer: Boolean = false): ContentProviderOperation {
        val attendee = ContentProviderOperation.newInsert(Attendees.CONTENT_URI)
            .withValue(Attendees.ATTENDEE_EMAIL, guest.email)
            .withValue(Attendees.ATTENDEE_NAME, guest.name)
            .withValue(Attendees.ATTENDEE_TYPE, type)
            .withValue(Attendees.ATTENDEE_RELATIONSHIP, if (organizer) Attendees.RELATIONSHIP_ORGANIZER else Attendees.RELATIONSHIP_ATTENDEE)
            .withValue(Attendees.ATTENDEE_STATUS, if (organizer) Attendees.ATTENDEE_STATUS_ACCEPTED else Attendees.ATTENDEE_STATUS_NONE)
        target.link(attendee, Attendees.EVENT_ID)
        return attendee.build()
    }

    private fun reminderInsert(target: EventTarget, minutes: Int): ContentProviderOperation {
        val reminder = ContentProviderOperation.newInsert(Reminders.CONTENT_URI)
            .withValue(Reminders.MINUTES, minutes)
            .withValue(Reminders.METHOD, Reminders.METHOD_ALERT)
        target.link(reminder, Reminders.EVENT_ID)
        return reminder.build()
    }

    private fun checkAlertLimit(access: CalendarWriteAccess, count: Int) {
        if (access.maxReminders != null && access.maxReminders >= 0 && count > access.maxReminders) {
            throw CalendarWriteProblem("This calendar allows at most ${access.maxReminders} alerts.")
        }
    }

    private sealed interface EventTarget {
        data class Existing(val id: Long) : EventTarget
        data class Inserted(val index: Int) : EventTarget

        fun link(operation: ContentProviderOperation.Builder, column: String) {
            when (this) {
                is Existing -> operation.withValue(column, id)
                is Inserted -> operation.withValueBackReference(column, index)
            }
        }

        fun select(operation: ContentProviderOperation.Builder, column: String, filters: List<Pair<String, String?>>) {
            val args = mutableListOf(if (this is Existing) id.toString() else "0")
            val selection = buildString {
                append("$column=?")
                for ((key, value) in filters) {
                    if (value == null) append(" AND $key IS NULL")
                    else {
                        append(" AND $key=?")
                        args += value
                    }
                }
            }
            operation.withSelection(selection, args.toTypedArray())
            if (this is Inserted) operation.withSelectionBackReference(0, index)
        }
    }

    private fun android.database.Cursor.text(i: Int) = getString(i).orEmpty()

    private fun allDayInUtc(ms: Long, zone: ZoneId): Long =
        Instant.ofEpochMilli(ms).atZone(zone).toLocalDate().atStartOfDay(ZoneOffset.UTC).toInstant().toEpochMilli()
}
