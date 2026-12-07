package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal sealed interface CalendarSubscriptionAction {
    class Add(val url: String) : CalendarSubscriptionAction
    data class Refresh(val id: String) : CalendarSubscriptionAction
    data class Edit(val id: String, val name: String, val color: Long?) : CalendarSubscriptionAction
    data class Remove(val id: String) : CalendarSubscriptionAction
}

internal suspend fun Api.changeCalendarSubscription(profileId: String?, action: CalendarSubscriptionAction): CalendarWorkspace {
    val operation = when (action) {
        is CalendarSubscriptionAction.Add -> "subscription_add"
        is CalendarSubscriptionAction.Refresh -> "subscription_refresh"
        is CalendarSubscriptionAction.Edit -> "subscription_update"
        is CalendarSubscriptionAction.Remove -> "subscription_remove"
    }
    return client.request("calendar.$operation", buildJsonObject {
        put("profile_id", profileId ?: EverythingProfileId)
        when (action) {
            is CalendarSubscriptionAction.Add -> put("url", action.url)
            is CalendarSubscriptionAction.Refresh -> put("id", action.id)
            is CalendarSubscriptionAction.Edit -> {
                put("id", action.id)
                put("name", action.name)
                action.color?.let { put("color", it) }
            }
            is CalendarSubscriptionAction.Remove -> put("id", action.id)
        }
    })
}

internal suspend fun Api.calendarSubscriptionOccurrences(
    profileId: String?, ids: Set<String>, from: Long, to: Long, zone: String,
): List<CalendarOccurrence> = client.request("calendar.subscription_occurrences", buildJsonObject {
    put("profile_id", profileId ?: EverythingProfileId)
    put("calendar_ids", JsonArray(ids.sorted().map(::JsonPrimitive)))
    put("from", from)
    put("to", to)
    put("zone", zone)
})

internal data class CalendarSourceIds(val phone: Set<String>, val subscriptions: Set<String>) {
    val isEmpty get() = phone.isEmpty() && subscriptions.isEmpty()
}

internal fun CalendarWorkspace.forCalendarAccess(phoneAllowed: Boolean): CalendarWorkspace =
    copy(calendars = calendars.mapNotNull { calendar ->
        if (calendar.subscription) calendar.copy(writable = false) else calendar.takeIf { phoneAllowed }
    })

internal fun CalendarWorkspace.calendarSourceIds(): CalendarSourceIds = CalendarSourceIds(
    shown.filter {
        !it.subscription && if (it.accountId.startsWith("maccalendar:")) it.id.isNotBlank()
        else it.id.toLongOrNull()?.let { id -> id > 0 } == true
    }.mapTo(mutableSetOf()) { it.id },
    shown.filter { it.subscription }.mapTo(mutableSetOf()) { it.id },
)

internal data class CalendarSourceRead(val events: List<CalendarOccurrence>?, val failed: Boolean = false)

internal suspend fun readCalendarSources(
    sources: CalendarSourceIds,
    phone: suspend (Set<String>) -> List<CalendarOccurrence>,
    subscriptions: suspend (Set<String>) -> List<CalendarOccurrence>,
    deliveries: (suspend () -> List<CalendarOccurrence>)? = null,
): CalendarSourceRead = coroutineScope {
    if (sources.isEmpty && deliveries == null) return@coroutineScope CalendarSourceRead(emptyList())
    suspend fun read(ids: Set<String>, load: suspend (Set<String>) -> List<CalendarOccurrence>): Result<List<CalendarOccurrence>> =
        try {
            Result.success(load(ids).filter { it.calendarId in ids })
        } catch (e: Exception) {
            e.rethrowCancellation()
            Result.failure(e)
        }
    val native = sources.phone.takeIf { it.isNotEmpty() }?.let { ids -> async { read(ids, phone) } }
    val linked = sources.subscriptions.takeIf { it.isNotEmpty() }?.let { ids -> async { read(ids, subscriptions) } }
    val tracking = deliveries?.let { load -> async { read(setOf(CalendarDeliverySourceId)) { load() } } }
    val reads = listOfNotNull(native?.await(), linked?.await(), tracking?.await())
    val events = reads.mapNotNull { it.getOrNull() }.takeIf { it.isNotEmpty() }
        ?.flatten()?.distinctBy { it.key }?.sortedBy { it.start }
    CalendarSourceRead(events, failed = reads.any { it.isFailure })
}

private val FeedLink = Regex("^(?:https|webcal)://[^/\\s?#]+(?:[/?#][^\\s]*)?$", RegexOption.IGNORE_CASE)
private val FeedHost = Regex("^(?:[A-Za-z0-9][A-Za-z0-9.-]*|\\[[0-9a-fA-F:]+\\])(?::[0-9]+)?$")

internal fun calendarFeedLink(input: String): String? = input.trim().takeIf { FeedLink.matches(it) }

internal fun calendarFeedHost(origin: String): String {
    val host = origin.trim().let { value ->
        if (value.startsWith("https://", ignoreCase = true)) value.drop(8) else value
    }
    return host.takeIf(FeedHost::matches).orEmpty()
}

@Composable
internal fun CalendarAddSubscriptionButton(enabled: Boolean, onFromLink: () -> Unit) {
    var menu by remember { mutableStateOf(false) }
    Box {
        TextButton(enabled = enabled, onClick = { menu = true }) { Text("Add calendar") }
        DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
            DropdownMenuItem(text = { Text("From link") }, onClick = { menu = false; onFromLink() })
        }
    }
}

@Composable
internal fun CalendarSubscriptionMenu(
    calendar: WorkspaceCalendar, enabled: Boolean, onRefresh: () -> Unit, onEdit: () -> Unit, onRemove: () -> Unit,
) {
    var menu by remember(calendar.id) { mutableStateOf(false) }
    Box {
        IconButton(enabled = enabled, onClick = { menu = true }) {
            Icon(Glyphs.More, contentDescription = "Manage ${calendar.label}")
        }
        DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
            DropdownMenuItem(text = { Text("Refresh") }, onClick = { menu = false; onRefresh() })
            DropdownMenuItem(text = { Text("Name and colour") }, onClick = { menu = false; onEdit() })
            DropdownMenuItem(text = { Text("Remove") }, onClick = { menu = false; onRemove() })
        }
    }
}

@Composable
internal fun CalendarSubscriptionStatus(calendar: WorkspaceCalendar) {
    val host = calendarFeedHost(calendar.origin)
    if (host.isNotBlank()) Text(host, style = MaterialTheme.typography.labelSmall)
    val status = when {
        calendar.status == "stale" && calendar.refreshedAt > 0L -> "Refresh failed · updated ${friendlyTime(calendar.refreshedAt)}"
        calendar.status == "stale" -> "Refresh failed"
        calendar.refreshedAt > 0L -> "Updated ${friendlyTime(calendar.refreshedAt)}"
        else -> "Read-only"
    }
    Text(status, style = MaterialTheme.typography.labelSmall, color = if (calendar.status == "stale")
        MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
}

@Composable
internal fun CalendarSubscriptionLinkDialog(
    busy: Boolean, error: String?, onAdd: (String) -> Unit, onDismiss: () -> Unit,
) {
    // Some feed addresses carry access tokens. Keep the text out of saved navigation state.
    var link by remember { mutableStateOf("") }
    val address = calendarFeedLink(link)
    fun add() { if (!busy && address != null) onAdd(address) }
    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        title = { Text("Add calendar from link") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(link, { link = it }, modifier = Modifier.fillMaxWidth(), enabled = !busy, singleLine = true,
                    label = { Text("Calendar link") },
                    placeholder = { Text("https:// or webcal://") },
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Done, autoCorrectEnabled = false),
                    keyboardActions = KeyboardActions(onDone = { add() }))
                if (error != null) Text(error, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
            }
        },
        confirmButton = { TextButton(enabled = !busy && address != null, onClick = ::add) { Text(if (busy) "Adding…" else "Add") } },
        dismissButton = { TextButton(enabled = !busy, onClick = onDismiss) { Text("Cancel") } },
    )
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun CalendarSubscriptionEditDialog(
    calendar: WorkspaceCalendar, busy: Boolean, error: String?, onSave: (String, Long?) -> Unit, onDismiss: () -> Unit,
) {
    var name by remember(calendar.id) { mutableStateOf(calendar.label) }
    var color by remember(calendar.id) { mutableLongStateOf(calendar.color) }
    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        title = { Text("Name and colour") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(name, { name = it }, enabled = !busy, singleLine = true, label = { Text("Calendar name") })
                FlowRow(Modifier.selectableGroup().padding(vertical = 4.dp), horizontalArrangement = Arrangement.spacedBy(5.dp),
                    verticalArrangement = Arrangement.spacedBy(5.dp)) {
                    for (label in labelPalette) {
                        val swatch = labelColor(label)
                        val argb = swatch.toArgb().toLong() and 0xffffffffL
                        val selected = color == argb
                        Box(Modifier.size(24.dp).clip(CircleShape).background(swatch)
                            .then(if (selected) Modifier.border(2.dp, MaterialTheme.colorScheme.onSurface, CircleShape) else Modifier)
                            .semantics { contentDescription = label }
                            .selectable(selected, enabled = !busy, role = Role.RadioButton, onClick = { color = argb }))
                    }
                }
                if (error != null) Text(error, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
            }
        },
        confirmButton = { TextButton(enabled = !busy && name.isNotBlank(), onClick = {
            onSave(name.trim(), color.takeUnless { it == calendar.color })
        }) { Text("Save") } },
        dismissButton = { TextButton(enabled = !busy, onClick = onDismiss) { Text("Cancel") } },
    )
}

@Composable
internal fun CalendarSubscriptionRemoveDialog(
    calendar: WorkspaceCalendar, busy: Boolean, error: String?, onRemove: () -> Unit, onDismiss: () -> Unit,
) {
    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        title = { Text("Remove calendar?") },
        text = { Column {
            Text(calendar.label)
            if (error != null) Text(error, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
        } },
        confirmButton = { TextButton(enabled = !busy, onClick = onRemove) { Text("Remove") } },
        dismissButton = { TextButton(enabled = !busy, onClick = onDismiss) { Text("Cancel") } },
    )
}
