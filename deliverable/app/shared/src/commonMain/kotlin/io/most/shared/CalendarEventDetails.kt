package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.Scaffold
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal val LocalCalendarOpenParticipantChat = staticCompositionLocalOf<((Long) -> Unit)?> { null }
internal val LocalCalendarOpenEvent = staticCompositionLocalOf<((CalendarEventReference) -> Unit)?> { null }
internal val LocalCalendarOpenSource = staticCompositionLocalOf<((ActivitySource) -> Unit)?> { null }

@Serializable
sealed interface CalendarEventReference {
    @Serializable
    data class Delivery(val conversationId: Long) : CalendarEventReference

    @Serializable
    data class Occurrence(val event: CalendarOccurrence, val accountId: String, val zone: String) : CalendarEventReference

    @Serializable
    data class Timeline(
        val conversationId: Long, val itemId: Long = 0, val timestamp: Long = 0,
    ) : CalendarEventReference
}

internal fun Item.eventReference() = CalendarEventReference.Timeline(conversationId, id, ts)

internal data class CalendarEventDetail(
    val event: CalendarOccurrence,
    val zone: String,
    val calendar: WorkspaceCalendar? = null,
    val settings: CalendarWorkspace? = null,
    val calendarName: String = "",
    val color: Color? = null,
    val details: CalendarOccurrenceDetails? = null,
    val meetingUrl: String = "",
    val sources: List<ActivitySource> = emptyList(),
    val editOptions: List<CalendarEditOption> = emptyList(),
    val native: Boolean = false,
)

internal fun EventPayload.inboxOccurrence(timestamp: Long, zone: String): CalendarOccurrence {
    val begin = if (start != 0L) start else timestamp
    val finish = maxOf(end, begin)
    return CalendarOccurrence(eventId, calendarId, begin, finish, allDay, title, location, description,
        organizer?.email.orEmpty(), tz, cancelled, uid,
        providerStart = if (allDay) calendarDay(begin, zone) * CalendarDayMs else begin,
        providerEnd = if (allDay) calendarDay(finish, zone) * CalendarDayMs else finish,
        recurring = recurring,
    )
}

internal fun inboxEventMatches(candidate: CalendarOccurrence, expected: CalendarOccurrence, mac: Boolean = false): Boolean =
    candidate.calendarId == expected.calendarId && candidate.eventId == expected.eventId &&
        candidate.allDay == expected.allDay &&
        (if (mac && expected.allDay) candidate.start == expected.start else candidate.providerStart == expected.providerStart) &&
        (expected.uid.isBlank() || candidate.uid == expected.uid)

private suspend fun Api.resolveCalendarEvent(
    reference: CalendarEventReference, profile: String?, access: CalendarAccess,
): CalendarEventDetail? {
    suspend fun readNative(
        expected: CalendarOccurrence, calendar: WorkspaceCalendar, zone: String, fromTimeline: Boolean,
    ): CalendarOccurrence? {
        val from = zoneMillis(calendarDay(expected.start, zone), 0, 0, zone)
        val to = zoneMillis(calendarDay(expected.start, zone) + 1, 0, 0, zone)
        val ids = setOf(calendar.id)
        val events = if (calendar.subscription) calendarSubscriptionOccurrences(profile, ids, from, to, zone)
        else CalendarHook.occurrences?.invoke(ids, from, to, zone).orEmpty()
        return events.singleOrNull {
            inboxEventMatches(it, expected, mac = fromTimeline && calendar.accountId.startsWith("maccalendar:"))
        }
    }

    suspend fun details(
        event: CalendarOccurrence, zone: String, calendar: WorkspaceCalendar,
        settings: CalendarWorkspace, fallback: CalendarEventDetail? = null,
    ): CalendarEventDetail {
        val native = !calendar.subscription
        val loaded = if (native) try {
            CalendarHook.details?.invoke(event.eventId)
        } catch (e: Exception) {
            e.rethrowCancellation()
            null
        } else null
        val editable = if (native && calendar.writable && !event.cancelled) try {
            CalendarHook.editOptions?.invoke(event, calendar, zone).orEmpty()
        } catch (e: Exception) {
            e.rethrowCancellation()
            emptyList()
        } else emptyList()
        val sources = fallback?.sources ?: try {
            calendarOccurrenceSources(event, calendar, profile)
        } catch (e: Exception) {
            e.rethrowCancellation()
            emptyList()
        }
        return CalendarEventDetail(
            event = event.copy(recurring = event.recurring || fallback?.event?.recurring == true),
            zone, calendar, settings,
            details = loaded ?: fallback?.details,
            meetingUrl = fallback?.meetingUrl.orEmpty(),
            sources = sources,
            editOptions = editable,
            native = native,
        )
    }

    return when (reference) {
        is CalendarEventReference.Delivery -> null
        is CalendarEventReference.Occurrence -> {
            val settings = calendarWorkspace(profile).forCalendarAccess(access == CalendarAccess.On)
            val calendar = settings.shown.singleOrNull {
                it.id == reference.event.calendarId && it.accountId == reference.accountId
            } ?: return null
            val event = readNative(reference.event, calendar, reference.zone, fromTimeline = false) ?: return null
            details(event, reference.zone, calendar, settings)
        }
        is CalendarEventReference.Timeline -> {
            val events = if (reference.itemId == 0L) items(reference.conversationId)
            else channelTimeline(reference.conversationId,
                TimelineQuery(afterTs = reference.timestamp, afterId = reference.itemId, limit = 1))
            val item = events.lastOrNull {
                it.kind == "event" && !it.redacted && it.conversationId == reference.conversationId &&
                    (reference.itemId == 0L || it.id == reference.itemId)
            } ?: return null
            val payload = item.eventPayload() ?: return null
            val zone = localZoneId()
            val snapshot = payload.inboxOccurrence(item.ts, zone)
            val sources = try { activitySources(item.id, profile) } catch (e: Exception) {
                e.rethrowCancellation()
                emptyList()
            }
            val fallback = CalendarEventDetail(
                snapshot, zone, calendarName = payload.calendar, color = parseHexColor(payload.color),
                details = CalendarOccurrenceDetails(payload.attendees, payload.reminders, payload.organizer,
                    selfStatus = payload.selfStatus.takeUnless { payload.organizedByMe }),
                meetingUrl = payload.joinUrl, sources = sources,
            )
            try {
                if (item.accountId.isBlank() || access != CalendarAccess.On) return fallback
                val settings = calendarWorkspace(profile)
                val calendar = settings.shown.singleOrNull {
                    !it.subscription && it.id == snapshot.calendarId && it.accountId == item.accountId
                } ?: return fallback
                val live = readNative(snapshot, calendar, zone, fromTimeline = true) ?: return fallback
                details(live, zone, calendar, settings, fallback)
            } catch (e: Exception) {
                e.rethrowCancellation()
                fallback
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun CalendarEventDetailsPage(api: Api, route: Screen.CalendarEventDetails, onBack: () -> Unit) {
    val delivery = route.event as? CalendarEventReference.Delivery
    if (delivery != null) {
        CalendarDeliveryDetailsPage(api, route.profileId, delivery.conversationId, onBack)
        return
    }
    val profiles = LocalProfiles.current
    val editor = LocalCalendarEventEditor.current
    val access by CalendarHook.access.collectAsState()
    val version by CalendarHook.changed.collectAsState()
    val profileReady = profiles?.loaded != false && profiles?.scopeId == route.profileId
    var retry by remember(route) { mutableIntStateOf(0) }
    var revision by remember(route) { mutableIntStateOf(0) }
    LaunchedEffect(api, route) {
        api.client.events.collect { event ->
            if (event.type() in CalendarSettingsEvents) revision++
        }
    }
    val result by produceState<Result<CalendarEventDetail?>?>(null, api, route, profileReady, access, version, retry, revision) {
        value = null
        if (profileReady) value = try {
            Result.success(api.resolveCalendarEvent(route.event, route.profileId, access))
        } catch (e: Exception) {
            e.rethrowCancellation()
            Result.failure(e)
        }
    }
    val detail = result?.getOrNull().takeIf { profileReady }
    var scopeMenu by remember(route) { mutableStateOf(false) }
    val editOptions = detail?.editOptions.orEmpty()
    fun edit(option: CalendarEditOption) {
        val shown = detail ?: return
        val settings = shown.settings ?: return
        scopeMenu = false
        editor?.invoke(calendarEventForm(
            route.profileId, settings, calendarDay(shown.event.start, shown.zone), shown.zone, option,
        ))
    }
    Scaffold(
        topBar = {
            TopAppBar(title = { Text("Event details") }, navigationIcon = { BackIconButton(onBack) },
                actions = {
                    if (editor != null && editOptions.isNotEmpty()) Box {
                        IconButton(onClick = {
                            editOptions.singleOrNull()?.let(::edit) ?: run { scopeMenu = true }
                        }) { Icon(Glyphs.Compose, contentDescription = "Edit event") }
                        DropdownMenu(expanded = scopeMenu, onDismissRequest = { scopeMenu = false }) {
                            for (option in editOptions) DropdownMenuItem(
                                text = { Text(option.scope.label) }, onClick = { edit(option) },
                            )
                        }
                    }
                })
        },
    ) { padding ->
        Box(Modifier.fillMaxSize().padding(padding), contentAlignment = Alignment.TopCenter) {
            when {
                detail != null -> CalendarEventDetailContent(api, detail)
                profiles?.loaded != false && !profileReady -> CalendarMessage("This event belongs to another profile")
                result == null -> LinearProgressIndicator(Modifier.fillMaxWidth())
                result?.isFailure == true -> CalendarMessage("Event details could not be loaded", onRetry = { retry++ })
                else -> CalendarMessage("This event is no longer available", onRetry = { retry++ })
            }
        }
    }
}

internal fun calendarParticipants(organizerAddress: String, details: CalendarOccurrenceDetails?): List<EventPerson> {
    val people = details?.attendees.orEmpty()
    val organizer = details?.organizer ?: people.firstOrNull { it.role == "organizer" }
        ?: people.firstOrNull { organizerAddress.isNotBlank() && it.email.equals(organizerAddress, ignoreCase = true) }
        ?: organizerAddress.takeIf { it.isNotBlank() }?.let {
            if (calendarGuestEmail(it) != null) EventPerson(email = it) else EventPerson(name = it)
        }
    return buildList {
        if (organizer != null) add(organizer.copy(role = "organizer"))
        addAll(people.filterNot { guest ->
            guest.role == "organizer" || (organizer != null && organizer.email.isNotBlank() &&
                guest.email.equals(organizer.email, ignoreCase = true))
        })
    }.filter { it.name.isNotBlank() || it.email.isNotBlank() }
        .distinctBy { person -> person.email.trim().lowercase().ifBlank { "${person.role}/${person.name}" } }
}

@Serializable
internal data class CalendarParticipantChat(val personId: Long, val name: String = "", val avatar: String = "")

private fun EventPerson.chatAddress(): String? =
    calendarGuestEmail(email)?.lowercase()?.takeUnless { role == "resource" }

private suspend fun Api.calendarParticipantChats(
    profileId: String, emails: List<String>,
): Map<String, CalendarParticipantChat> =
    client.request("calendar.participant_chats", buildJsonObject {
        put("profile_id", profileId)
        put("emails", JsonArray(emails.map(::JsonPrimitive)))
    })

@Composable
internal fun CalendarParticipants(api: Api, organizer: String, details: CalendarOccurrenceDetails?) {
    val people = remember(organizer, details) { calendarParticipants(organizer, details) }
    if (people.isEmpty()) return
    val profiles = LocalProfiles.current
    val activeProfile = profiles?.takeIf { it.loaded }?.activeProfile?.id
    val openChat = LocalCalendarOpenParticipantChat.current
    val emails = people.mapNotNull(EventPerson::chatAddress).distinct()
    val contacts by produceState<Pair<String?, Map<String, CalendarParticipantChat>>>(
        null to emptyMap(), api, activeProfile, emails, openChat != null,
    ) {
        value = activeProfile to emptyMap()
        if (activeProfile != null && openChat != null) for (batch in emails.chunked(100)) {
            val result = try {
                api.calendarParticipantChats(activeProfile, batch)
            } catch (e: Exception) {
                e.rethrowCancellation()
                emptyMap()
            }
            value = activeProfile to (value.second + result)
        }
    }
    val scope = rememberCoroutineScope()
    val currentEmails by rememberUpdatedState(emails)
    val screenActive by rememberUpdatedState(LocalScreenActive.current)
    var opening by remember { mutableStateOf(false) }
    val clipboard = LocalClipboardManager.current
    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Text("People", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        for (person in people) {
            val email = person.chatAddress()
            val match = contacts.second[email]?.takeIf { contacts.first == activeProfile && it.personId > 0 }
            val title = match?.name.orEmpty().ifBlank { person.name.ifBlank { person.email } }
            val role = when (person.role) {
                "organizer" -> "Organizer"
                "optional" -> "Optional guest"
                "required" -> "Required guest"
                "resource" -> "Resource"
                else -> "Guest"
            }
            val response = when (person.status) {
                "accepted" -> "Going"
                "declined" -> "Declined"
                "tentative" -> "Maybe"
                "invited" -> "Invited"
                else -> ""
            }
            val action = if (activeProfile != null && email != null && match != null && openChat != null) {
                Modifier.clickable(onClickLabel = "Open chat") {
                    if (!opening && screenActive && profiles?.activeProfile?.id == activeProfile) {
                        opening = true
                        scope.launch {
                            try {
                                val current = api.calendarParticipantChats(activeProfile, listOf(email))[email]
                                if (current?.personId == match.personId && profiles.activeProfile.id == activeProfile &&
                                    screenActive && email in currentEmails
                                ) {
                                    openChat(match.personId)
                                }
                            } catch (e: Exception) {
                                e.rethrowCancellation()
                            } finally {
                                opening = false
                            }
                        }
                    }
                }
            } else Modifier
            Row(
                Modifier.fillMaxWidth().then(action).padding(vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Avatar(title, "", match?.avatar.orEmpty(), api, size = 32)
                Column(Modifier.weight(1f)) {
                    Text(title, style = MaterialTheme.typography.bodyMedium)
                    Text(listOf(role, response).filter { it.isNotBlank() }.joinToString(" · "),
                        style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                if (match != null && openChat != null) {
                    Icon(Glyphs.Chat, contentDescription = null, modifier = Modifier.size(20.dp))
                } else if (email != null) {
                    TextButton(onClick = { clipboard.setText(AnnotatedString(person.email.trim())) }) { Text("Copy email") }
                }
            }
        }
    }
}

private val LocationScheme = Regex("^[a-z][a-z0-9+.-]*:(?!\\s)", RegexOption.IGNORE_CASE)
private val WebMapLocation = Regex("^https://(?:www\\.google\\.com/maps(?:[/?]|$)|maps\\.google\\.com[/?]|maps\\.app\\.goo\\.gl/|maps\\.apple\\.com[/?])[^\\s]*$", RegexOption.IGNORE_CASE)
private val Coordinates = Regex("^(?:geo:)?(-?\\d+(?:\\.\\d+)?),\\s*(-?\\d+(?:\\.\\d+)?)$", RegexOption.IGNORE_CASE)

internal fun calendarMapTarget(location: String): MapsTarget? {
    val place = location.lineSequence().firstOrNull { it.isNotBlank() }?.trim().orEmpty()
    if (place.isBlank() || place.filter { it.isLetter() }.lowercase() in setOf("online", "virtual", "remote", "zoom", "googlemeet", "microsoftteams")) return null
    Coordinates.matchEntire(place)?.let { match ->
        val lat = match.groupValues[1].toDoubleOrNull()
        val lon = match.groupValues[2].toDoubleOrNull()
        return if (lat != null && lon != null && lat in -90.0..90.0 && lon in -180.0..180.0) MapsTarget(lat, lon) else null
    }
    return if (LocationScheme.containsMatchIn(place)) null else MapsTarget(address = place)
}

internal fun calendarMapLink(location: String): String? = location.trim().takeIf(WebMapLocation::matches)

@Composable
internal fun CalendarLocation(location: String) {
    val maps = rememberMapsOpener()
    val open = rememberUrlOpener {}
    val target = remember(location) { calendarMapTarget(location) }
    val link = remember(location) { calendarMapLink(location) }
    var error by remember(location) { mutableStateOf<String?>(null) }
    val action: (() -> Unit)? = when {
        target != null -> ({ error = maps.show(target) })
        link != null -> ({ open(link) })
        else -> null
    }
    Row(
        modifier = Modifier.fillMaxWidth().then(if (action == null) Modifier else Modifier.clickable(onClickLabel = "Open in Maps", onClick = action)),
        horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Text("Location", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
            Text(location, style = MaterialTheme.typography.bodyMedium)
        }
        if (action != null) Icon(Glyphs.OpenExternal, contentDescription = null, modifier = Modifier.size(18.dp))
    }
    error?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error) }
}
