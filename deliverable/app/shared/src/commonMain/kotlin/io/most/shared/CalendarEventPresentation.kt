package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AssistChip
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp

internal enum class EventOccasion(val artwork: String) {
    Birthday("birthday"), Anniversary("anniversary"), Travel("travel"),
}

private val personOccasion = Regex(
    """^[\p{L}\p{M} .’'-]{1,90}\s+(birthday|anniversary)(?:\s*\(\d{4}\))?$""",
    RegexOption.IGNORE_CASE,
)
private val leadingOccasion = Regex("""^(birthday|anniversary)(?:\s*[:–—-]\s*\S.*)?$""", RegexOption.IGNORE_CASE)
private val travelOccasion = Regex("""^(?:flight|train|trip)\s+(?:to|from)\s+\S.+$""", RegexOption.IGNORE_CASE)
private val planningPrefix = Regex("""^(?:plan|organize|organise|prepare|review|book|buy|discuss|cancel)\b""", RegexOption.IGNORE_CASE)

internal fun calendarOccasion(title: String): EventOccasion? {
    val text = title.trim()
    if (planningPrefix.containsMatchIn(text)) return null
    val marker = leadingOccasion.matchEntire(text) ?: personOccasion.matchEntire(text)
    return when (marker?.groupValues?.get(1)?.lowercase()) {
        "birthday" -> EventOccasion.Birthday
        "anniversary" -> EventOccasion.Anniversary
        else -> EventOccasion.Travel.takeIf { travelOccasion.matches(text) }
    }
}

internal expect fun calendarArtwork(occasion: EventOccasion): ImageBitmap?

internal fun calendarInboxTimeLabel(event: EventPreview, zone: String, now: Long): String {
    val day = calendarDay(event.start, zone)
    val time = if (event.allDay) "All day" else calendarTimeLabel(event.start, zone)
    return if (day == calendarDay(now, zone)) time else "${calendarDayHeading(day)} · $time"
}

internal fun calendarOccurrenceLabels(
    event: CalendarOccurrence, zone: String, now: Long, compact: Boolean = false,
): Pair<String, String> {
    val first = calendarDay(event.start, zone)
    val last = calendarDay(event.effectiveEnd - 1, zone)
    val today = calendarDay(now, zone)
    val date = calendarDayHeading(first) + if (last == first) "" else " – ${calendarDayHeading(last)}"
    val whenLabel = when {
        first != last -> date
        first == today -> if (compact) "Today" else "Today · $date"
        first == today + 1 -> if (compact) "Tomorrow" else "Tomorrow · $date"
        else -> date
    }
    val time = when {
        event.allDay -> "All day"
        event.end <= event.start -> calendarTimeLabel(event.start, zone)
        else -> "${calendarTimeLabel(event.start, zone)}–${calendarTimeLabel(event.end, zone)}"
    }
    return whenLabel to time
}

internal fun calendarRecurrenceLabel(event: CalendarOccurrence): String? {
    val fields = event.recurrenceRule.removePrefix("RRULE:").split(';').mapNotNull {
        val split = it.split('=', limit = 2)
        if (split.size == 2) split[0].uppercase() to split[1].uppercase() else null
    }.toMap()
    val frequency = fields["FREQ"]
    if (!event.recurring && frequency == null) return null
    if (fields["INTERVAL"]?.toIntOrNull()?.let { it != 1 } == true) return "Repeats"
    return when (frequency) {
        "DAILY" -> "Repeats daily"
        "WEEKLY" -> "Repeats weekly"
        "MONTHLY" -> "Repeats monthly"
        "YEARLY" -> "Repeats yearly"
        else -> "Repeats"
    }
}

internal fun calendarEventReminderLabel(minutes: Int, allDay: Boolean): String {
    if (minutes == 0) return "At start"
    if (minutes < 0) return "Calendar alert"
    if (allDay && minutes % 1440 != 0) {
        val days = minutes / 1440 + 1
        val clock = 1440 - minutes % 1440
        val time = "${clock / 60}:${(clock % 60).toString().padStart(2, '0')}"
        return "$days ${if (days == 1) "day" else "days"} before at $time"
    }
    fun unit(value: Int, singular: String) = "$value $singular${if (value == 1) "" else "s"}"
    val parts = listOf(minutes / 1440 to "day", minutes % 1440 / 60 to "hour", minutes % 60 to "minute")
    return parts.filter { it.first > 0 }.joinToString(" ") { unit(it.first, it.second) } + " before"
}

@Composable
private fun CalendarEventArtwork(occasion: EventOccasion, modifier: Modifier) {
    val artwork = remember(occasion) { calendarArtwork(occasion) } ?: return
    Image(artwork, contentDescription = null, modifier = modifier, contentScale = ContentScale.Crop)
}

@Composable
internal fun CalendarEventHeading(
    event: CalendarOccurrence, zone: String, calendarName: String, accent: Color, compact: Boolean,
) {
    val (date, time) = calendarOccurrenceLabels(event, zone, MinuteClock.now, compact)
    Column(verticalArrangement = Arrangement.spacedBy(if (compact) 3.dp else 7.dp)) {
        Text(event.label, style = if (compact) MaterialTheme.typography.titleMedium else MaterialTheme.typography.headlineMedium,
            fontWeight = FontWeight.SemiBold, maxLines = if (compact) 2 else Int.MAX_VALUE, overflow = TextOverflow.Ellipsis,
            textDecoration = if (event.cancelled) TextDecoration.LineThrough else TextDecoration.None)
        val tone = MaterialTheme.colorScheme.onSurfaceVariant
        if (compact) {
            Text("$date · $time", style = MaterialTheme.typography.bodySmall, color = tone)
        } else {
            Text(date, style = MaterialTheme.typography.titleMedium)
            Text(time, style = MaterialTheme.typography.bodyLarge, color = tone)
        }
        if (event.cancelled) Text("Cancelled", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.error)
        if (compact && calendarName.isNotBlank()) CalendarEventCalendarLabel(calendarName, accent)
    }
}

@Composable
private fun CalendarEventCalendarLabel(name: String, accent: Color) {
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
        Box(Modifier.size(8.dp).background(accent, CircleShape))
        Text(name, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

@Composable
internal fun CalendarCompactEvent(
    event: CalendarOccurrence, zone: String, calendarName: String, accent: Color,
    onOpen: (() -> Unit)?, meetingAction: (() -> Unit)?, meetingLabel: String,
) {
    val shape = RoundedCornerShape(18.dp)
    Surface(
        modifier = Modifier.widthIn(max = 360.dp).fillMaxWidth(),
        shape = shape, color = MaterialTheme.colorScheme.surfaceContainerHigh,
    ) {
        Column(Modifier.padding(12.dp)) {
            val openCard = if (onOpen == null) Modifier
                else Modifier.clip(RoundedCornerShape(12.dp)).clickable(onClickLabel = "Open event details", onClick = onOpen)
            Row(openCard.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                val occasion = remember(event.title) { calendarOccasion(event.title) }
                if (occasion != null) CalendarEventArtwork(occasion, Modifier.size(58.dp).clip(RoundedCornerShape(12.dp)))
                else Box(Modifier.size(44.dp).background(accent.copy(alpha = .16f), CircleShape),
                    contentAlignment = Alignment.Center) {
                    Icon(Glyphs.Event, contentDescription = null,
                        tint = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.size(22.dp))
                }
                Column(Modifier.weight(1f)) { CalendarEventHeading(event, zone, calendarName, accent, compact = true) }
            }
            if (meetingAction != null) TextButton(onClick = meetingAction) { Text(meetingLabel) }
        }
    }
}

@Composable
private fun EventSection(icon: ImageVector, content: @Composable () -> Unit) {
    Row(Modifier.fillMaxWidth().padding(vertical = 9.dp), horizontalArrangement = Arrangement.spacedBy(14.dp)) {
        Icon(icon, contentDescription = null, modifier = Modifier.size(22.dp).padding(top = 2.dp),
            tint = MaterialTheme.colorScheme.onSurfaceVariant)
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) { content() }
    }
}

@Composable
private fun EventSectionLabel(label: String) {
    Text(label, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun CalendarEventDetailContent(api: Api, detail: CalendarEventDetail) {
    val event = detail.event
    val calendar = detail.calendar
    val name = calendar?.label ?: detail.calendarName
    val accent = if (calendar == null) detail.color ?: MaterialTheme.colorScheme.primary else calendarColor(calendar)
    val occasion = remember(event.title) { calendarOccasion(event.title) }
    val openUrl = rememberUrlOpener {}
    val sourceOpener = LocalCalendarOpenSource.current
    val snapshotMeetingUrl = detail.meetingUrl.takeUnless { detail.native }.orEmpty()
    val meeting = remember(event.location, event.description, snapshotMeetingUrl) {
        calendarMeetingLink(event.location, event.description, snapshotMeetingUrl)
    }
    val openNative = CalendarHook.openEvent.takeIf { detail.native }
    Column(Modifier.widthIn(max = 684.dp).fillMaxWidth().verticalScroll(rememberScrollState())
        .padding(start = 20.dp, end = 20.dp, top = 8.dp, bottom = 30.dp)) {
        if (occasion != null) BoxWithConstraints(Modifier.fillMaxWidth()) {
            CalendarEventArtwork(occasion,
                Modifier.fillMaxWidth().height((maxWidth * .50f).coerceIn(160.dp, 250.dp)).clip(RoundedCornerShape(22.dp)))
        }
        Row(Modifier.fillMaxWidth().padding(top = if (occasion == null) 8.dp else 20.dp, bottom = 18.dp),
            horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            Box(Modifier.padding(top = 10.dp).size(10.dp).background(accent, CircleShape))
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(7.dp)) {
                CalendarEventHeading(event, detail.zone, name, accent, compact = false)
                if (!event.allDay && event.zone.isNotBlank() && event.zone != detail.zone) {
                    Text("Time zone · ${event.zone}", style = MaterialTheme.typography.bodySmall)
                }
                calendarRecurrenceLabel(event)?.let { Text(it, style = MaterialTheme.typography.bodyMedium) }
            }
        }
        if ((!event.cancelled && meeting != null) || openNative != null) {
            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.padding(bottom = 10.dp)) {
                if (!event.cancelled && meeting != null)
                    FilledTonalButton(onClick = { openUrl(meeting.second) }) { Text(joinLabel(meeting.first)) }
                if (openNative != null)
                    TextButton(onClick = { openNative(event.eventId, event.providerStart, event.providerEnd) }) {
                        Text("Open in calendar")
                    }
            }
        }
        HorizontalDivider(color = MaterialTheme.colorScheme.outlineVariant)
        if (event.location.isNotBlank() && event.location != meeting?.second) {
            EventSection(Glyphs.Place) { CalendarLocation(event.location) }
        }
        if (calendarParticipants(event.organizer, detail.details).isNotEmpty()) {
            EventSection(Glyphs.Group) { CalendarParticipants(api, event.organizer, detail.details) }
        }
        detail.details?.reminders?.takeIf { it.isNotEmpty() }?.let { alerts ->
            EventSection(Glyphs.Snooze) {
                EventSectionLabel("Alerts")
                for (minutes in alerts) Text(calendarEventReminderLabel(minutes, event.allDay),
                    style = MaterialTheme.typography.bodyMedium)
            }
        }
        if (!event.cancelled) detail.details?.selfStatus?.let { response ->
            EventSection(Glyphs.Check) {
                EventSectionLabel("Your calendar response")
                Text(rsvpLabel(response), style = MaterialTheme.typography.bodyMedium)
            }
        }
        if (event.description.isNotBlank()) EventSection(Glyphs.Chat) {
            EventSectionLabel("Description")
            Text(event.description, style = MaterialTheme.typography.bodyMedium)
        }
        if (name.isNotBlank()) EventSection(Glyphs.Event) {
            EventSectionLabel("Calendar")
            CalendarEventCalendarLabel(name, accent)
            val account = calendar?.accountLabel?.ifBlank { calendar.accountName }.orEmpty()
            if (account.isNotBlank() && account != name) Text(account, style = MaterialTheme.typography.bodySmall)
            if (calendar?.subscription == true) Text("Read-only", style = MaterialTheme.typography.bodySmall)
        }
        if (detail.native) MatchedCalendarInvitation(api, event)
        if (sourceOpener != null && detail.sources.isNotEmpty()) EventSection(Glyphs.Layers) {
            EventSectionLabel("Related activity")
            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                for (source in detail.sources) AssistChip(onClick = { sourceOpener(source) },
                    label = { Text(sourceLabel(source), maxLines = 1) },
                    leadingIcon = { NetworkIcon(source.network, 14) })
            }
        }
    }
}

private fun calendarMeetingLink(vararg fields: String): Pair<String, String>? {
    for (field in fields) {
        val match = CalendarMeetingPattern.find(field) ?: continue
        val url = match.value.trimEnd('.', ',', ';', ')')
        val service = when {
            url.startsWith("zoommtg:", ignoreCase = true) || url.contains("zoom.us/", ignoreCase = true) -> "zoom"
            url.contains("meet.google.com/", ignoreCase = true) -> "meet"
            else -> "teams"
        }
        return service to url
    }
    return null
}

private val CalendarMeetingPattern = Regex(
    """(?i)\b(?:https://(?:(?:[\w-]+\.)?zoom\.us/(?:j|w)/\d+|meet\.google\.com/[a-z]{3}-[a-z]{4}-[a-z]{3}|teams\.(?:microsoft\.com|live\.com)/(?:l/meetup-join|meet)/[^\s"'<>]+)[^\s"'<>]*|zoommtg://[^\s"'<>]+)""",
)
