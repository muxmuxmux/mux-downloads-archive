package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Button
import androidx.compose.material3.TextButton
import androidx.compose.material3.Card
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

// Calendar event cards in conversations and calendar account settings. The platform supplies the
// device provider to the calendar workspace and the existing conversation sync.

/** Whether the phone's calendar is read. */
enum class CalendarAccess { Unavailable, NotGranted, On }

/** The platform's side of the phone calendar. Android sets it at start; elsewhere it stays unavailable. */
object CalendarHook {
    /** The current access, refreshed by the platform whenever it may have changed. */
    val access = MutableStateFlow(CalendarAccess.Unavailable)

    /** Asks for READ_CALENDAR and, once granted, syncs. Called only from a "Use phone calendar" tap. */
    var request: (() -> Unit)? = null

    var requestWrite: (((Boolean) -> Unit) -> Unit)? = null
    var workspaceAvailable = false
    val changed = MutableStateFlow(0)
    var occurrences: (suspend (Set<String>, Long, Long, String) -> List<CalendarOccurrence>)? = null
    var details: (suspend (String) -> CalendarOccurrenceDetails)? = null
    var guestAccess: (suspend (WorkspaceCalendar) -> CalendarGuestAccess)? = null
    var editOptions: (suspend (CalendarOccurrence, WorkspaceCalendar, String) -> List<CalendarEditOption>)? = null
    var write: (suspend (CalendarDraft) -> CalendarSaveResult)? = null
    var verifyNoticeProof: (suspend (CalendarSavedNoticeProof) -> Boolean)? = null

    /** Reads the calendar again now (after a calendar was switched on or off). */
    var resync: (() -> Unit)? = null

    /** Opens one event instance in the phone's calendar app. */
    var openEvent: ((eventId: String, beginMs: Long, endMs: Long) -> Unit)? = null
    var editEvent: ((eventId: String, beginMs: Long, endMs: Long) -> Unit)? = null
}

@Serializable
data class EventPerson(val name: String = "", val email: String = "", val status: String = "", val role: String = "")

/** What an event item stores (the core's devicecalendar.Payload). */
@Serializable
data class EventPayload(
    val calendarId: String = "",
    val calendar: String = "",
    val color: String = "",
    val eventId: String = "",
    val title: String = "",
    val start: Long = 0,
    val end: Long = 0,
    val allDay: Boolean = false,
    val location: String = "",
    val description: String = "",
    val organizer: EventPerson? = null,
    val attendees: List<EventPerson> = emptyList(),
    val selfStatus: String = "",
    val organizedByMe: Boolean = false,
    val reminders: List<Int> = emptyList(),
    val cancelled: Boolean = false,
    val recurring: Boolean = false,
    val joinUrl: String = "",
    val joinKind: String = "",
    val uid: String = "",
    val tz: String = "",
)

/** Another item of an event's activity: its invitation email, or the same event elsewhere. */
@Serializable
data class ActivitySource(
    val itemId: Long,
    val kind: String = "",
    val conversationId: Long = 0,
    val accountId: String = "",
    val network: String = "",
    val title: String = "",
)

@Serializable
data class CalendarChoice(
    val id: String,
    val accountName: String = "",
    val accountType: String = "",
    val name: String = "",
    val color: Long = 0,
    val access: Int = 0,
    val visible: Boolean = true,
    val on: Boolean = false,
    val notify: Boolean = false,
)

@Serializable
data class CalendarSettings(val reminders: Boolean = true, val calendars: List<CalendarChoice> = emptyList())

/** The event an item holds, or null for any other item. */
fun Item.eventPayload(): EventPayload? =
    if (kind != "event") null else payload?.let { runCatching { MostJson.decodeFromJsonElement<EventPayload>(it) }.getOrNull() }

suspend fun Api.calendarSettings(): CalendarSettings = client.request("calendar.settings")

suspend fun Api.setEventReminders(on: Boolean): CalendarSettings =
    client.request("calendar.set_reminders", buildJsonObject { put("on", on) })

suspend fun Api.setCalendarOn(id: String, on: Boolean): CalendarSettings =
    client.request("calendar.set_calendar", buildJsonObject { put("id", id); put("on", on) })

suspend fun Api.setCalendarNotify(id: String, on: Boolean): CalendarSettings =
    client.request("calendar.set_notify", buildJsonObject { put("id", id); put("on", on) })

internal suspend fun Api.activitySources(itemId: Long, profileId: String?): List<ActivitySource> =
    client.request("calendar.sources", buildJsonObject {
        put("item_id", itemId)
        profileId?.let { put("profile_id", it) }
    })

internal suspend fun Api.calendarOccurrenceSources(
    event: CalendarOccurrence, calendar: WorkspaceCalendar, profileId: String?,
): List<ActivitySource> = client.request("calendar.sources", buildJsonObject {
    put("account_id", calendar.accountId)
    put("calendar_id", event.calendarId)
    put("event_id", event.eventId)
    put("start", event.start)
    profileId?.let { put("profile_id", it) }
})

/** The Join button's label for a meeting service. */
fun joinLabel(kind: String): String = when (kind) {
    "zoom" -> "Join Zoom"
    "meet" -> "Join Meet"
    "teams" -> "Join Teams"
    else -> "Join"
}

/** "#RRGGBB" as a colour, or null. */
fun parseHexColor(hex: String): Color? {
    val v = hex.removePrefix("#").takeIf { it.length == 6 }?.toLongOrNull(16) ?: return null
    return Color(0xFF000000 or v)
}

internal fun rsvpLabel(status: String): String = when (status) {
    "accepted" -> "Going"
    "tentative" -> "Maybe"
    "declined" -> "Declined"
    else -> "Not answered"
}

@Composable
fun CalendarEventCard(item: Item) {
    val payload = item.eventPayload()
    if (payload == null) {
        Text(item.summary)
        return
    }
    val zone = localZoneId()
    val event = remember(payload, item.ts, zone) { payload.inboxOccurrence(item.ts, zone) }
    val openEvent = LocalCalendarOpenEvent.current
    val open = rememberUrlOpener {}
    val canJoin = payload.joinUrl.isNotBlank() && !payload.cancelled && payload.end > MinuteClock.now
    CalendarCompactEvent(
        event, zone, payload.calendar, parseHexColor(payload.color) ?: MaterialTheme.colorScheme.primary,
        onOpen = openEvent?.let { go -> { go(item.eventReference()) } },
        meetingAction = if (canJoin) ({ open(payload.joinUrl) }) else null,
        meetingLabel = joinLabel(payload.joinKind),
    )
}

@Composable
internal fun rememberCalendarEventAvatars(api: Api, item: Item, p: EventPayload): List<AvatarMember> {
    val profiles = LocalProfiles.current
    val profile = if (profiles == null || profiles.loaded) profiles?.scopeId ?: EverythingProfileId else null
    var avatars by remember(api, item.id, profile, p.organizer, p.attendees) { mutableStateOf<List<AvatarMember>?>(null) }
    val initials = remember(p.organizer, p.attendees) {
        calendarParticipants("", CalendarOccurrenceDetails(p.attendees, emptyList(), p.organizer))
            .filterNot { it.role == "resource" }.take(4).mapIndexed { index, person ->
                AvatarMember(-index.toLong() - 1, person.name.ifBlank { person.email })
            }
    }
    LaunchedEffect(api, item.id, profile, p.organizer, p.attendees) {
        if (profile != null && initials.isNotEmpty()) {
            avatars = try {
                api.client.request<List<AvatarMember>>("calendar.event_avatars", buildJsonObject {
                    put("item_id", item.id)
                    put("profile_id", profile)
                })
            } catch (e: Exception) {
                e.rethrowCancellation()
                null
            }
        }
    }
    return avatars ?: initials
}

@Composable
internal fun CalendarEventPicture(members: List<AvatarMember>, api: Api, size: Int = 44, networks: List<String> = emptyList()) {
    Box {
        if (members.isNotEmpty()) {
            MemberAvatarCollage("Event participants", members, api, size)
        } else {
            Box(Modifier.size(size.dp).clip(CircleShape).background(MaterialTheme.colorScheme.secondaryContainer),
                contentAlignment = Alignment.Center) {
                Icon(Glyphs.Event, contentDescription = "Calendar event",
                    tint = MaterialTheme.colorScheme.onSecondaryContainer, modifier = Modifier.size((size / 2).dp))
            }
        }
        AvatarBadges(networks, size)
    }
}

internal fun sourceLabel(s: ActivitySource): String = when (s.kind) {
    "email" -> "Invite · " + networkLabel(s.network)
    "event" -> "Event · " + networkLabel(s.network)
    else -> networkLabel(s.network)
}

/** The "Use phone calendar" card: shown while calendar access is not granted. */
@Composable
fun PhoneCalendarCard(modifier: Modifier = Modifier) {
    val access by CalendarHook.access.collectAsState()
    if (access != CalendarAccess.NotGranted) return
    Card(modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp)) {
        Column(Modifier.padding(12.dp)) {
            Text("Phone calendar", style = MaterialTheme.typography.titleSmall)
            Text("Browse the calendars already on this phone and see meetings in conversations with the people in them. " +
                "No extra sign-in is needed.",
                style = MaterialTheme.typography.bodySmall)
            Button(onClick = { CalendarHook.request?.invoke() }, modifier = Modifier.padding(top = 6.dp)) {
                Text("Use phone calendar")
            }
        }
    }
}

/**
 * A phone calendar account's settings (calendar-meetings.md "Which calendars", "Event reminders"):
 * each of its calendars with Show and Remind switches, and the global Event reminders switch.
 */
@Composable
fun CalendarAccountSection(api: Api, accountId: String) {
    var settings by remember { mutableStateOf<CalendarSettings?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    fun act(block: suspend () -> CalendarSettings) {
        scope.launch {
            try { settings = block(); error = null } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
        }
    }
    LaunchedEffect(api, accountId) { act { api.calendarSettings() } }
    val s = settings ?: return
    val mine = s.calendars.filter { "androidcalendar:${it.accountType}/${it.accountName}" == accountId || "maccalendar:${it.accountType}/${it.accountName}" == accountId }
    error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
    Text("Calendars", style = MaterialTheme.typography.titleSmall, color = MaterialTheme.colorScheme.primary,
        modifier = Modifier.padding(top = 16.dp, bottom = 4.dp))
    Text("Events of the calendars shown appear in the conversations with the people in them, an hour before they start.",
        style = MaterialTheme.typography.bodySmall)
    for (c in mine) {
        Row(Modifier.fillMaxWidth().padding(vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            Box(Modifier.size(10.dp).clip(CircleShape).background(Color(0xFF000000 or (c.color and 0xFFFFFF))))
            Column(Modifier.weight(1f).padding(horizontal = 8.dp)) {
                Text(c.name.ifBlank { c.accountName }, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (c.access < 500) Text("Read-only", style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            Column(horizontalAlignment = Alignment.CenterHorizontally) {
                Text("Show", style = MaterialTheme.typography.labelSmall)
                Switch(checked = c.on, onCheckedChange = { on -> act { api.setCalendarOn(c.id, on).also { CalendarHook.resync?.invoke() } } })
            }
            Column(horizontalAlignment = Alignment.CenterHorizontally, modifier = Modifier.padding(start = 8.dp)) {
                Text("Remind", style = MaterialTheme.typography.labelSmall)
                Switch(checked = c.notify, enabled = c.on, onCheckedChange = { on -> act { api.setCalendarNotify(c.id, on) } })
            }
        }
    }
    Row(Modifier.fillMaxWidth().padding(top = 12.dp), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Text("Event reminders")
            Text("When on, Mux reminds at each event's alert time, " +
                "with Join. A calendar's Remind switch overrides this.", style = MaterialTheme.typography.bodySmall)
        }
        Switch(checked = s.reminders, onCheckedChange = { on -> act { api.setEventReminders(on) } })
    }
    val offCount = s.calendars.count { it.on && !it.notify }
    if (offCount > 0) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            val label = if (offCount == 1) "calendar" else "calendars"
            Text("Off for $offCount $label", modifier = Modifier.weight(1f),
                style = MaterialTheme.typography.bodySmall)
            TextButton(onClick = { act { api.client.request<CalendarSettings>("calendar.enable_all_reminders") } }) {
                Text("Turn on for all")
            }
        }
    }
}
