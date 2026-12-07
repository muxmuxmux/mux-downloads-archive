package io.most.shared

import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.put
import kotlin.coroutines.resume

@Serializable
data class WorkspaceCalendar(
    val id: String,
    val accountId: String = "",
    val accountName: String = "",
    val name: String = "",
    val color: Long = 0,
    val shown: Boolean = false,
    val writable: Boolean = false,
    val accountType: String = "",
    val source: String = "",
    val origin: String = "",
    val status: String = "",
    val refreshedAt: Long = 0L,
    val accountLabel: String = "",
) {
    val subscription get() = source == "subscription"
    val label get() = name.ifBlank {
        if (subscription) calendarFeedHost(origin).ifBlank { "Calendar subscription" } else accountName
    }
}

@Serializable
data class CalendarWorkspace(
    val calendars: List<WorkspaceCalendar> = emptyList(),
    val defaultId: String = "",
) {
    val shown get() = calendars.filter { it.shown }
    val writable get() = shown.filter { it.writable && !it.subscription }
}

internal data class CalendarAccountGroup(val label: String, val calendars: List<WorkspaceCalendar>)

internal fun calendarAccountGroups(calendars: List<WorkspaceCalendar>): List<CalendarAccountGroup> =
    calendars.groupBy { calendar -> calendar.accountId to calendar.accountName.takeIf { calendar.accountId.isBlank() } }
        .values.map { account ->
            val label = account.firstNotNullOfOrNull { it.accountLabel.ifBlank { it.accountName }.takeIf(String::isNotBlank) }
            CalendarAccountGroup(label ?: "Phone calendar", account)
        }

suspend fun Api.calendarWorkspace(profileId: String?): CalendarWorkspace =
    client.request("calendar.workspace", buildJsonObject { profileId?.let { put("profile_id", it) } })

suspend fun Api.setCalendarWorkspaceCalendar(profileId: String?, id: String, shown: Boolean?): CalendarWorkspace =
    client.request(
        if (shown == null) "calendar.workspace_default" else "calendar.workspace_visibility",
        buildJsonObject {
            profileId?.let { put("profile_id", it) }
            put("id", id)
            shown?.let { put("on", it) }
        },
    )

@Serializable
data class CalendarOccurrence(
    val eventId: String,
    val calendarId: String,
    val start: Long,
    val end: Long,
    val allDay: Boolean = false,
    val title: String = "",
    val location: String = "",
    val description: String = "",
    val organizer: String = "",
    val zone: String = "",
    val cancelled: Boolean = false,
    val uid: String = "",
    val originalStart: Long = 0,
    val providerStart: Long = start,
    val providerEnd: Long = end,
    val recurring: Boolean = false,
    val recurrenceRule: String = "",
    val deliveryId: Long = 0,
) {
    val isDelivery get() = deliveryId > 0
    val key get() = "$calendarId/$eventId/$start"
    val label get() = title.ifBlank { "Untitled event" }
    val effectiveEnd get() = maxOf(end, start + 1)
}

data class CalendarOccurrenceDetails(
    val attendees: List<EventPerson> = emptyList(),
    val reminders: List<Int> = emptyList(),
    val organizer: EventPerson? = null,
    val selfStatus: String? = null,
)

@Serializable
data class CalendarGuest(val email: String, val name: String = "")

data class CalendarGuestAccess(
    val allowed: Boolean, val owner: String = "", val directNotices: Boolean = false, val canInvite: Boolean = false,
)

@Serializable
enum class CalendarEditScope(val label: String) {
    Single("This event"),
    Exception("This event"),
    Occurrence("This event"),
    Series("Entire series"),
}

data class CalendarEditOption(
    val source: CalendarOccurrence,
    val scope: CalendarEditScope,
    val revision: String,
    val calendar: WorkspaceCalendar,
    val start: Long,
    val end: Long,
    val allDay: Boolean,
    val startZone: String,
    val endZone: String,
    val title: String,
    val location: String,
    val description: String,
    val guests: List<CalendarGuest>,
    val guestAccess: CalendarGuestAccess,
    val mayNotifyGuests: Boolean,
    val alerts: List<Int>,
)

data class CalendarEditRequest(
    val option: CalendarEditOption,
    val startChanged: Boolean,
    val endChanged: Boolean,
)

class CalendarWriteProblem(message: String, val outcomeUnknown: Boolean = false) : IllegalStateException(message)

data class CalendarNoticeSaveRequest(
    val profileId: String, val operationId: String, val attendeeEmails: List<String>? = null,
)

data class CalendarSavedNoticeProof(
    val request: CalendarNoticeSaveRequest,
    val calendarAccountId: String,
    val calendarId: String,
    val eventId: String,
    val uid: String,
    val providerStart: Long,
    val providerEnd: Long,
    val start: Long,
    val end: Long,
    val allDay: Boolean,
    val tz: String,
    val title: String,
    val verifiedAttendees: List<String>? = null,
) {
    fun recordParams() = buildJsonObject {
        put("profile_id", request.profileId)
        put("calendar_account_id", calendarAccountId)
        put("calendar_id", calendarId)
        put("event_id", eventId)
        if (uid.isNotBlank()) put("uid", uid)
        put("occurrence_start", start)
        put("title", title)
        put("start", start)
        put("end", end)
        put("all_day", allDay)
        put("tz", tz)
        verifiedAttendees?.let {
            put("snapshot_id", request.operationId)
            put("attendee_emails", JsonArray(it.map(::JsonPrimitive)))
        }
    }
}

data class CalendarSaveResult(val eventId: String, val noticeProof: CalendarSavedNoticeProof? = null)

data class CalendarDraft(
    val calendarId: String,
    val title: String,
    val start: Long,
    val end: Long,
    val zone: String,
    val endZone: String,
    val allDay: Boolean,
    val location: String,
    val description: String,
    val alerts: List<Int>,
    val accountName: String,
    val accountType: String,
    val guests: List<CalendarGuest>,
    val edit: CalendarEditRequest? = null,
    val calendarAccountId: String = "",
    val notice: CalendarNoticeSaveRequest? = null,
    val requireInvitationSupport: Boolean = false,
)

suspend fun CalendarHook.allowWriting(): Boolean =
    suspendCancellableCoroutine { result ->
        val ask = requestWrite
        if (ask == null) result.resume(false)
        else ask { if (result.isActive) result.resume(it) }
    }

enum class CalendarView(val label: String, internal val settingKey: String) {
    Schedule("Schedule", "schedule"),
    Day("Day", "day"),
    ThreeDays("3 days", "three_days"),
    Week("Week", "week"),
    Month("Month", "month");

    companion object {
        internal fun fromSetting(key: String?): CalendarView =
            entries.firstOrNull { it.settingKey == key } ?: Schedule
    }
}

internal const val CalendarDayMs = 86_400_000L
internal val CalendarWeekdays = listOf("Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday")
internal val CalendarMonths = listOf("January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December")

internal fun calendarDateParts(day: Long) = zoneParts(day * CalendarDayMs, "UTC")
internal fun calendarDay(at: Long, zone: String) = zoneParts(at, zone).epochDay
internal fun calendarWeekStart(day: Long): Long = day - calendarDateParts(day).weekday + 1
internal fun calendarMonthStart(day: Long): Long = day - calendarDateParts(day).day + 1

internal fun calendarShiftMonth(day: Long, direction: Int): Long =
    if (direction < 0) calendarMonthStart(calendarMonthStart(day) - 1)
    else calendarMonthStart(calendarMonthStart(day) + 32)

internal fun calendarMonthInYear(displayedMonth: Long, year: Int): Long {
    val month = calendarDateParts(displayedMonth).month
    fun daysBeforeYear(year: Int): Long {
        val previous = year - 1L
        return 365 * previous + previous / 4 - previous / 100 + previous / 400
    }
    var first = daysBeforeYear(year) - daysBeforeYear(1970)
    repeat(month - 1) { first = calendarShiftMonth(first, 1) }
    return first
}

internal fun calendarNavigationDay(view: CalendarView, day: Long, direction: Int): Long = when (view) {
    CalendarView.Schedule -> day + 28 * direction
    CalendarView.Day -> day + direction
    CalendarView.ThreeDays -> day + 3 * direction
    CalendarView.Week -> day + 7 * direction
    CalendarView.Month -> calendarShiftMonth(day, direction)
}

internal fun calendarViewDates(view: CalendarView, day: Long): LongRange = when (view) {
    CalendarView.Schedule -> day until day + 28
    CalendarView.Day -> day..day
    CalendarView.ThreeDays -> day until day + 3
    CalendarView.Week -> calendarWeekStart(day).let { it until it + 7 }
    CalendarView.Month -> calendarWeekStart(calendarMonthStart(day)).let { it until it + 42 }
}

internal fun calendarMonthHeading(day: Long): String =
    calendarDateParts(day).let { "${CalendarMonths[it.month - 1]} ${it.year}" }

internal fun calendarDayHeading(day: Long): String =
    calendarDateParts(day).let { "${CalendarWeekdays[it.weekday - 1]}, ${CalendarMonths[it.month - 1]} ${it.day}" }

internal fun calendarTimeLabel(at: Long, zone: String): String =
    zoneParts(at, zone).let { "${it.hour}:${it.minute.toString().padStart(2, '0')}" }

internal const val CalendarGridMinScale = .65f
internal const val CalendarGridMaxScale = 2.5f

internal fun calendarGridScale(current: Float, factor: Float): Float =
    (current * factor).coerceIn(CalendarGridMinScale, CalendarGridMaxScale)

internal fun calendarGridAnchor(
    oldScale: Float, newScale: Float, scroll: Float, oldCentroid: Float, newCentroid: Float,
): Float = (scroll + oldCentroid) * (newScale / oldScale) - newCentroid

internal fun calendarOnDay(event: CalendarOccurrence, day: Long, zone: String): Boolean =
    event.start < zoneMillis(day + 1, 0, 0, zone) && event.effectiveEnd > zoneMillis(day, 0, 0, zone)

internal fun calendarSpansDays(event: CalendarOccurrence, zone: String): Boolean =
    calendarDay(event.start, zone) != calendarDay(event.effectiveEnd - 1, zone)

internal fun calendarTimedDayPart(event: CalendarOccurrence, day: Long, zone: String): CalendarOccurrence? {
    if (!event.isDelivery) return event.takeIf { calendarDay(it.start, zone) == day }
    val from = zoneMillis(day, 0, 0, zone)
    val to = zoneMillis(day + 1, 0, 0, zone)
    val start = maxOf(from, event.start)
    val end = minOf(to, event.end)
    return if (end > start) event.copy(start = start, end = end) else null
}

internal fun calendarMatch(event: CalendarOccurrence, query: String): Boolean =
    query.split(Whitespace).filter(String::isNotBlank).all { word ->
        listOf(event.title, event.location, event.description).any { it.contains(word, ignoreCase = true) }
    }

private val Whitespace = Regex("\\s+")

internal data class CalendarBar(val event: CalendarOccurrence, val first: Int, val length: Int, val lane: Int)

internal fun calendarBars(events: List<CalendarOccurrence>, days: LongRange, zone: String): List<CalendarBar> {
    val result = mutableListOf<CalendarBar>()
    val laneEnds = mutableListOf<Int>()
    val firstDay = days.first
    val lastDay = days.last
    for (event in events.sortedWith(compareBy({ it.start }, { -it.effectiveEnd }, { it.eventId }))) {
        val start = maxOf(calendarDay(event.start, zone), firstDay)
        val end = minOf(calendarDay(event.effectiveEnd - 1, zone), lastDay)
        if (start > end) continue
        val first = (start - firstDay).toInt()
        val after = (end - firstDay).toInt() + 1
        val lane = laneEnds.indexOfFirst { it <= first }.let { if (it == -1) laneEnds.size else it }
        if (lane == laneEnds.size) laneEnds += after else laneEnds[lane] = after
        result += CalendarBar(event, first, after - first, lane)
    }
    return result
}

internal data class TimedCalendarBlock(
    val event: CalendarOccurrence,
    val start: Int,
    val end: Int,
    val displayEnd: Int,
    val column: Int,
    val columns: Int,
)

internal fun calendarTimed(
    events: List<CalendarOccurrence>, zone: String, minimumDisplayMinutes: Int,
): List<TimedCalendarBlock> {
    val result = mutableListOf<TimedCalendarBlock>()
    val group = mutableListOf<TimedCalendarBlock>()
    val endOfColumns = mutableListOf<Int>()
    var groupEnd = 0
    fun finishGroup() {
        result += group.map { it.copy(columns = endOfColumns.size) }
        group.clear()
        endOfColumns.clear()
    }
    for (event in events.sortedWith(compareBy({ it.start }, { it.effectiveEnd }))) {
        val beginParts = zoneParts(event.start, zone)
        val endParts = zoneParts(event.effectiveEnd, zone)
        val begin = beginParts.hour * 60 + beginParts.minute
        val endMinute = if (endParts.epochDay != beginParts.epochDay) 1440
            else endParts.hour * 60 + endParts.minute + if (endParts.second == 0) 0 else 1
        val end = maxOf(begin + 1, endMinute)
        val displayEnd = maxOf(end, begin + minimumDisplayMinutes)
        if (begin >= groupEnd) finishGroup()
        val column = endOfColumns.indexOfFirst { it <= begin }.let { if (it == -1) endOfColumns.size else it }
        if (column == endOfColumns.size) endOfColumns += displayEnd else endOfColumns[column] = displayEnd
        group += TimedCalendarBlock(event, begin, end, displayEnd, column, 1)
        groupEnd = maxOf(groupEnd, displayEnd)
    }
    finishGroup()
    return result
}
