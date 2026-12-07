package io.most.shared

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.filter
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable

internal val LocalCalendarEventEditor = staticCompositionLocalOf<((Screen.CalendarEventForm) -> Unit)?> { null }

@Serializable
data class CalendarEventTarget(
    val calendarId: String,
    val accountId: String,
    val eventId: String,
    val uid: String,
    val providerStart: Long,
    val providerEnd: Long,
    val scope: CalendarEditScope,
    val revision: String,
) {
    internal fun matches(event: CalendarOccurrence): Boolean =
        event.calendarId == calendarId && event.eventId == eventId &&
            (uid.isBlank() || event.uid == uid) && event.providerStart == providerStart && event.providerEnd == providerEnd
}

internal fun calendarEventForm(
    profileId: String?, settings: CalendarWorkspace, date: Long, zone: String, edit: CalendarEditOption? = null,
    gridDraft: CalendarGridDraft? = null,
): Screen.CalendarEventForm {
    val target = edit?.let {
        CalendarEventTarget(it.calendar.id, it.calendar.accountId, it.source.eventId, it.source.uid,
            it.source.providerStart, it.source.providerEnd, it.scope, it.revision)
    }
    return Screen.CalendarEventForm(profileId, if (edit == null) date else calendarDay(edit.source.start, zone), zone, target, gridDraft).also {
        it.initialSettings = settings
        it.initialEdit = edit
    }
}

private data class CalendarEditorLoad(val workspace: CalendarWorkspace?, val edit: CalendarEditOption?, val error: String? = null)

@Composable
internal fun CalendarEventPage(api: Api, route: Screen.CalendarEventForm, onBack: () -> Unit) {
    val profiles = LocalProfiles.current
    val profileReady = profiles == null || profiles.loaded
    val profileActive = profiles == null || profiles.activeProfile.id == route.profileId
    val title = if (route.target == null) "New event" else "Edit event"
    var retry by remember(route) { mutableIntStateOf(0) }
    val load by produceState(CalendarEditorLoad(route.initialSettings, route.initialEdit), api, route, profileReady, profileActive, retry) {
        if (!profileReady || !profileActive) return@produceState
        suspend fun read() {
            try {
                val workspace = api.calendarWorkspace(route.profileId)
                val target = route.target
                val edit = if (target == null || value.edit != null) value.edit else {
                    val calendar = workspace.writable.singleOrNull { it.id == target.calendarId && it.accountId == target.accountId }
                    val event = calendar?.let {
                        CalendarHook.occurrences?.invoke(setOf(it.id),
                            zoneMillis(route.date - 1, 0, 0, route.zone), zoneMillis(route.date + 2, 0, 0, route.zone), route.zone)
                            ?.singleOrNull(target::matches)
                    }
                    if (event == null || calendar == null) null else {
                        CalendarHook.editOptions?.invoke(event, calendar, route.zone)
                            ?.singleOrNull { it.scope == target.scope && it.revision == target.revision }
                    }
                }
                value = CalendarEditorLoad(workspace, edit, if (target != null && edit == null) "This event changed. Open it again to edit its current details." else null)
            } catch (e: Exception) {
                e.rethrowCancellation()
                value = value.copy(error = "Calendars could not be refreshed.")
            }
        }
        coroutineScope {
            launch { api.client.events.filter { it.type() in CalendarSettingsEvents }.collect { read() } }
            read()
        }
    }
    val workspace = load.workspace
    val staged = load.edit
    if (profileReady && profileActive && workspace != null && (route.target == null || staged != null)) {
        CalendarEditor(api, route.profileId, workspace, route.date, calendarDay(MinuteClock.now, route.zone), route.zone,
            edit = staged, onDismiss = onBack, calendarError = load.error, gridDraft = route.gridDraft)
        return
    }
    CalendarEditorFrame(title, onBack = onBack) { padding ->
        Box(Modifier.fillMaxSize().padding(padding)) {
            when {
                profileReady && !profileActive -> CalendarMessage("Return to the profile that opened this event.")
                profileReady && load.error != null -> CalendarMessage(load.error.orEmpty(), onRetry = { retry++ })
                else -> LinearProgressIndicator(Modifier.fillMaxWidth())
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun CalendarEditorFrame(
    title: String, onBack: () -> Unit, action: @Composable () -> Unit = {},
    content: @Composable (PaddingValues) -> Unit,
) {
    Scaffold(topBar = {
        TopAppBar(title = { Text(title) }, navigationIcon = {
            IconButton(onClick = onBack) { Icon(Glyphs.Back, contentDescription = "Back", modifier = Modifier.size(22.dp)) }
        }, actions = { action() })
    }, content = content)
}
