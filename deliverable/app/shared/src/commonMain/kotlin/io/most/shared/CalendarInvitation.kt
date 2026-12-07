package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.filter
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
private data class InvitationDate(val value: String = "", val zone: String = "", val kind: String = "", val time: Long = 0)

@Serializable
private data class InvitationEvent(
    val organizer: String = "",
    val title: String = "",
    val location: String = "",
    val start: InvitationDate = InvitationDate(),
    val end: InvitationDate = InvitationDate(),
    val recurrence: InvitationDate = InvitationDate(),
    val recurring: Boolean = false,
    val method: String = "",
)

@Serializable
private data class InvitationCard(
    val itemId: Long,
    val key: String,
    val revision: String,
    val event: InvitationEvent,
    val attendee: String = "",
    val choice: String = "",
    val state: String = "",
    val reason: String = "",
    val canReply: Boolean = false,
)

private fun kotlinx.serialization.json.JsonObject.isInvitationChange() = type() in InvitationChanges
private val InvitationChanges = setOf("calendar.invites_changed", "account.changed", "account.removed")

@Composable
internal fun EmailCalendarInvitations(api: Api, item: Item) {
    val cards by produceState<List<InvitationCard>?>(null, api, item.id, item.payload) {
        suspend fun load() {
            value = try {
                api.client.request("calendar.email_invites", buildJsonObject { put("item_id", item.id) })
            } catch (e: Exception) {
                e.rethrowCancellation()
                emptyList<InvitationCard>()
            }
        }
        load()
        api.client.events.filter { it.isInvitationChange() }.collect { load() }
    }
    val invites = cards
    if (invites.isNullOrEmpty()) {
        Text(if (invites == null) "Calendar invitation" else "Calendar invitation · Open in your calendar app",
            modifier = Modifier.padding(horizontal = 10.dp, vertical = 8.dp), style = MaterialTheme.typography.labelMedium)
    } else {
        Column(Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 6.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp)) {
            for (card in invites) InvitationActions(api, card, showDetails = true)
        }
    }
}

@Composable
internal fun MatchedCalendarInvitation(api: Api, event: CalendarOccurrence) {
    if (event.uid.isBlank() || event.organizer.isBlank() || event.cancelled) return
    val card by produceState<InvitationCard?>(null, api, event.key, event.calendarId, event.uid) {
        suspend fun load() {
            value = try {
                api.client.request("calendar.email_invite_for_event", buildJsonObject {
                    put("calendar_id", event.calendarId)
                    put("uid", event.uid)
                    put("organizer", event.organizer)
                    put("all_day", event.allDay)
                    put("original_start", event.originalStart.takeIf { it != 0L } ?: event.start)
                })
            } catch (e: Exception) {
                e.rethrowCancellation()
                null
            }
        }
        load()
        api.client.events.filter { it.isInvitationChange() }.collect { load() }
    }
    card?.let { InvitationActions(api, it, showDetails = false) }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun InvitationActions(api: Api, initial: InvitationCard, showDetails: Boolean) {
    var card by remember(initial) { mutableStateOf(initial) }
    var pending by remember(initial.key, initial.revision) { mutableStateOf<String?>(null) }
    var busy by remember(initial.key) { mutableStateOf(false) }
    var error by remember(initial.key) { mutableStateOf("") }
    val scope = rememberCoroutineScope()
    val event = card.event

    Surface(shape = MaterialTheme.shapes.medium, color = MaterialTheme.colorScheme.surfaceContainerHigh,
        modifier = Modifier.fillMaxWidth()) {
        Column(Modifier.padding(10.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(
                if (showDetails) event.title.ifBlank { "Calendar invitation" } else "Invitation response",
                style = MaterialTheme.typography.titleSmall,
            )
            if (showDetails) {
                val timing = invitationWhen(event)
                if (timing.isNotEmpty()) Text(timing, style = MaterialTheme.typography.bodySmall)
                if (event.location.isNotBlank()) Text(event.location, style = MaterialTheme.typography.bodySmall)
                if (event.organizer.isNotBlank()) Text("Organizer · ${event.organizer}", style = MaterialTheme.typography.bodySmall)
            }
            if (card.attendee.isNotEmpty()) Text("Invited as · ${card.attendee}", style = MaterialTheme.typography.bodySmall)
            if (card.choice.isNotEmpty()) Text(
                "Response · ${invitationChoice(card.choice)}", style = MaterialTheme.typography.labelMedium,
                color = MaterialTheme.colorScheme.primary,
            )
            if (card.reason.isNotEmpty()) Text(card.reason, style = MaterialTheme.typography.bodySmall)
            if (error.isNotEmpty()) Text(error, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
            if (busy) Text("Sending response…", style = MaterialTheme.typography.bodySmall)
            if (card.canReply) FlowRow(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                for ((choice, label) in InvitationActions) {
                    OutlinedButton(onClick = { pending = choice }, enabled = !busy && card.choice != choice) { Text(label) }
                }
            }
        }
    }

    pending?.let { choice ->
        AlertDialog(
            onDismissRequest = { pending = null },
            title = { Text("${InvitationActions.getValue(choice)} invitation?") },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text(event.title.ifBlank { "Calendar invitation" })
                    Text("From · ${card.attendee}")
                    Text("To · ${event.organizer}")
                    if (event.recurrence.value.isNotBlank()) Text("This occurrence only")
                    else if (event.recurring) Text("The recurring series")
                }
            },
            confirmButton = {
                TextButton(onClick = {
                    pending = null
                    busy = true
                    error = ""
                    val reviewed = card
                    scope.launch {
                        try {
                            card = api.client.request("calendar.email_reply", buildJsonObject {
                                put("item_id", reviewed.itemId)
                                put("key", reviewed.key)
                                put("revision", reviewed.revision)
                                put("choice", choice)
                                put("confirmed", true)
                            })
                        } catch (e: Exception) {
                            e.rethrowCancellation()
                            error = "Could not confirm this response. Reopen the invitation to check its status."
                            card = card.copy(canReply = false)
                        } finally { busy = false }
                    }
                }) { Text("Send response") }
            },
            dismissButton = { TextButton(onClick = { pending = null }) { Text("Cancel") } },
        )
    }
}

private val InvitationActions = linkedMapOf("accepted" to "Accept", "tentative" to "Maybe", "declined" to "Decline")
private fun invitationChoice(choice: String): String = when (choice) {
    "accepted" -> "Accepted"
    "declined" -> "Declined"
    else -> "Maybe"
}

private fun invitationWhen(event: InvitationEvent): String {
    val start = event.start
    val end = event.end
    if (start.kind == "date") {
        val day = calendarDay(start.time, "UTC")
        val finalDay = if (end.kind == "date") calendarDay(end.time, "UTC") - 1 else day
        val dates = if (finalDay <= day) calendarDayHeading(day) else "${calendarDayHeading(day)} – ${calendarDayHeading(finalDay)}"
        return "$dates · All day"
    }
    if (start.kind in setOf("zoned", "utc", "floating")) {
        val zone = if (start.kind == "zoned") start.zone else "UTC"
        val day = calendarDay(start.time, zone)
        val opening = calendarTimeLabel(start.time, zone)
        val finish = if (end.kind in setOf("zoned", "utc", "floating") && end.time > start.time) {
            val endDate = calendarDay(end.time, zone)
            val time = calendarTimeLabel(end.time, zone)
            if (endDate == day) "–$time" else " – ${calendarDayHeading(endDate)} $time"
        } else ""
        val label = if (start.kind == "floating") "" else " · $zone"
        return "${calendarDayHeading(day)} · $opening$finish$label"
    }
    return ""
}
