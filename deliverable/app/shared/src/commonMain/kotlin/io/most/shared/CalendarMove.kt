package io.most.shared

import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.composed
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.LayoutCoordinates
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.async
import kotlinx.coroutines.launch
import kotlin.math.roundToInt

internal data class CalendarMoveTarget(val day: Long, val minute: Int? = null)

internal fun calendarMoveTarget(
    point: Offset, width: Float, days: LongRange, rowHeight: Float, rows: Int,
    columns: Int, hourHeight: Float? = null, rtl: Boolean = false,
): CalendarMoveTarget? {
    if (width <= 0 || rowHeight <= 0 || point.x !in 0f..<width || point.y !in 0f..<(rowHeight * rows)) return null
    val physicalColumn = (point.x * columns / width).toInt().coerceAtMost(columns - 1)
    val column = if (rtl) columns - 1 - physicalColumn else physicalColumn
    val day = days.first + (point.y / rowHeight).toInt() * columns + column
    if (day !in days) return null
    val minute = hourHeight?.let { ((point.y * 4 / it).roundToInt() * 15).coerceIn(0, 23 * 60 + 45) }
    return CalendarMoveTarget(day, minute)
}

internal data class CalendarMoveDates(val start: Long, val end: Long)

internal fun calendarMoveDates(
    event: CalendarOccurrence, target: CalendarMoveTarget, grabbedDay: Long, zone: String,
): CalendarMoveDates? {
    val duration = event.providerEnd - event.providerStart
    if (duration <= 0) return null
    val source = zoneParts(event.start, zone)
    val originalMinute = source.hour * 60 + source.minute
    val dayDelta = target.day - grabbedDay
    val start = when {
        event.allDay -> event.providerStart + dayDelta * CalendarDayMs
        else -> {
            val day = source.epochDay + dayDelta
            val minute = target.minute ?: originalMinute
            if (dayDelta == 0L && minute == originalMinute) return null
            val instant = zoneMillis(day, minute / 60, minute % 60, zone)
            val local = zoneParts(instant, zone)
            if (local.epochDay != day || local.hour * 60 + local.minute != minute) return null
            // Preserve the sub-minute component for date moves. Timed drops land on the slot.
            if (target.minute == null) instant + (event.start - event.start.floorToMinute()) else instant
        }
    }
    return CalendarMoveDates(start, start + duration).takeIf { start != event.providerStart }
}

private fun Long.floorToMinute(): Long = this - ((this % 60_000 + 60_000) % 60_000)

internal fun List<CalendarEditOption>.calendarMoveOption(event: CalendarOccurrence): CalendarEditOption? =
    singleOrNull {
        it.scope != CalendarEditScope.Series && it.source == event && it.allDay == event.allDay &&
            it.start == event.providerStart && it.end == event.providerEnd
    }

internal data class CalendarMoveProposal(val option: CalendarEditOption, val dates: CalendarMoveDates) {
    fun draft() = CalendarDraft(
        option.calendar.id, option.title, dates.start, dates.end, option.startZone, option.endZone,
        option.allDay, option.location, option.description, option.alerts, option.calendar.accountName,
        option.calendar.accountType, option.guests, CalendarEditRequest(option, startChanged = true, endChanged = true),
    )
}

internal class CalendarMoveState(
    private val scope: CoroutineScope,
    private val editOptions: suspend (CalendarOccurrence, WorkspaceCalendar) -> List<CalendarEditOption>,
    private val resolveCalendar: suspend (WorkspaceCalendar) -> WorkspaceCalendar?,
    private val allowWriting: suspend () -> Boolean,
    private val write: suspend (CalendarDraft) -> Unit,
) {
    var proposal by mutableStateOf<CalendarMoveProposal?>(null)
        private set
    var busy by mutableStateOf(false)
        private set
    var error by mutableStateOf<String?>(null)
        private set
    private var eligible: Boolean? = null
    private var pending: Deferred<CalendarEditOption?>? = null

    fun begin(event: CalendarOccurrence, calendar: WorkspaceCalendar): Boolean {
        if (busy || proposal != null || error != null || pending != null) return false
        eligible = null
        pending = scope.async {
            try {
                editOptions(event, calendar).calendarMoveOption(event)
            } catch (e: Exception) {
                e.rethrowCancellation()
                null
            }.also { eligible = it != null }
        }
        return true
    }

    fun canPreview(): Boolean = eligible == true

    fun drop(dates: CalendarMoveDates?) {
        val check = pending ?: return
        pending = null
        if (dates == null) {
            check.cancel()
            return
        }
        busy = true
        scope.launch {
            try {
                val option = check.await()
                if (option == null) error = "This event cannot be moved here. Open the event for its available actions."
                else proposal = CalendarMoveProposal(option, dates)
            } finally {
                busy = false
            }
        }
    }

    fun cancel() {
        if (busy) return
        proposal = null
        error = null
    }

    fun confirm() {
        val move = proposal ?: return
        if (busy) return
        busy = true
        scope.launch {
            try {
                val option = move.option
                if (!allowWriting()) {
                    error = "Allow calendar editing in Android to move this event."
                    return@launch
                }
                val calendar = resolveCalendar(option.calendar)
                val current = calendar?.let { editOptions(option.source, it).calendarMoveOption(option.source) }
                if (current == null || current.scope != option.scope || current.revision != option.revision) {
                    error = "This event or calendar changed. Open the event again to see its current time and actions."
                    return@launch
                }
                write(move.draft())
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = (e as? CalendarWriteProblem)?.message ?: "Could not move the event. Check Calendar before trying again."
            } finally {
                proposal = null
                busy = false
            }
        }
    }
}

@Composable
internal fun CalendarMoveDialog(state: CalendarMoveState, zone: String) {
    val move = state.proposal
    if (move != null) {
        val option = move.option
        fun range(start: Long, end: Long): String {
            val displayZone = if (option.allDay) "UTC" else zone
            fun label(at: Long): String {
                val day = calendarDay(at, displayZone)
                val date = "${calendarDayHeading(day)}, ${calendarDateParts(day).year}"
                return if (option.allDay) date else "$date, ${calendarTimeLabel(at, displayZone)}"
            }
            val first = label(start)
            val last = label(if (option.allDay) end - 1 else end)
            return if (first == last) first else "$first – $last"
        }
        AlertDialog(
            onDismissRequest = state::cancel,
            title = { Text("Move event?") },
            text = {
                Column(
                    Modifier.verticalScroll(rememberScrollState()),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Text(option.source.label)
                    Text(option.calendar.label)
                    if (option.scope != CalendarEditScope.Single) Text(option.scope.label)
                    Text("From: ${range(option.start, option.end)}")
                    Text("To: ${range(move.dates.start, move.dates.end)}")
                    if (!option.allDay) Text("Times shown in $zone")
                    if (option.mayNotifyGuests) Text("Your calendar service may notify guests about this change.")
                }
            },
            dismissButton = { TextButton(onClick = state::cancel, enabled = !state.busy) { Text("Cancel") } },
            confirmButton = { Button(onClick = state::confirm, enabled = !state.busy) { Text(if (state.busy) "Moving…" else "Move") } },
        )
    }
    state.error?.let { error ->
        AlertDialog(onDismissRequest = state::cancel, title = { Text("Event could not be moved") },
            text = { Text(error) }, confirmButton = { TextButton(onClick = state::cancel) { Text("Close") } })
    }
}

internal class CalendarMoveSurface {
    var content: LayoutCoordinates? = null
    var viewport: LayoutCoordinates? = null
    var preview by mutableStateOf<CalendarMoveTarget?>(null)

    fun point(source: LayoutCoordinates?, position: Offset, bottomInset: Float): Offset? {
        val sourceLayout = source?.takeIf { it.isAttached } ?: return null
        val viewportLayout = viewport?.takeIf { it.isAttached } ?: return null
        val contentLayout = content?.takeIf { it.isAttached } ?: return null
        val visible = viewportLayout.localPositionOf(sourceLayout, position)
        if (visible.x !in 0f..<viewportLayout.size.width.toFloat() ||
            visible.y !in 0f..<(viewportLayout.size.height - bottomInset)) return null
        return contentLayout.localPositionOf(sourceLayout, position)
    }
}

private class CalendarMoveSource {
    var layout: LayoutCoordinates? = null
}

internal fun Modifier.calendarMoveDrag(
    event: CalendarOccurrence, calendar: WorkspaceCalendar?, state: CalendarMoveState?, surface: CalendarMoveSurface,
    zone: String, bottomInset: Float = 0f, target: (Offset) -> CalendarMoveTarget?,
    timedGrab: Boolean = false,
): Modifier {
    if (state == null || calendar == null || !calendar.shown || !calendar.writable || event.cancelled || event.isDelivery ||
        event.providerEnd <= event.providerStart) return this
    return composed {
        val source = remember { CalendarMoveSource() }
        val hit by rememberUpdatedState(target)
        val inset by rememberUpdatedState(bottomInset)
        Modifier.onGloballyPositioned { source.layout = it }.pointerInput(event, calendar, state, surface, zone, timedGrab) {
            awaitEachGesture {
                val down = awaitFirstDown(requireUnconsumed = false)
                val held = withTimeoutOrNull(viewConfiguration.longPressTimeoutMillis) {
                    while (true) {
                        val event = awaitPointerEvent()
                        val pointer = event.changes.singleOrNull() ?: return@withTimeoutOrNull false
                        if (!pointer.pressed || pointer.isConsumed ||
                            (pointer.position - down.position).getDistance() > viewConfiguration.touchSlop) {
                            return@withTimeoutOrNull false
                        }
                        if (awaitPointerEvent(PointerEventPass.Final).changes.any { it.isConsumed }) {
                            return@withTimeoutOrNull false
                        }
                    }
                    @Suppress("UNREACHABLE_CODE")
                    false
                }
                if (held == false) return@awaitEachGesture
                val origin = surface.point(source.layout, down.position, inset) ?: return@awaitEachGesture
                val grabbed = hit(origin) ?: return@awaitEachGesture
                val start = zoneParts(event.start, zone)
                // The timed slot follows the block's start while the pointer holds its original grab offset.
                val anchorY = if (timedGrab) down.position.y else 0f
                val grabbedDay = if (timedGrab) start.epochDay else grabbed.day
                if (!state.begin(event, calendar)) return@awaitEachGesture
                try {
                    while (true) {
                        val pointer = awaitPointerEvent(PointerEventPass.Initial).changes.singleOrNull() ?: break
                        if (pointer.isConsumed) break
                        val point = surface.point(source.layout, pointer.position, inset)
                        val moveTarget = point?.let {
                            if (timedGrab) hit(it.copy(y = (it.y - anchorY).coerceAtLeast(0f))) else hit(it)
                        }
                        val dates = moveTarget?.let { calendarMoveDates(event, it, grabbedDay, zone) }
                            ?.takeIf { (pointer.position - down.position).getDistance() > viewConfiguration.touchSlop }
                        surface.preview = moveTarget.takeIf { dates != null && state.canPreview() }
                        pointer.consume()
                        if (!pointer.pressed) {
                            state.drop(dates)
                            break
                        }
                    }
                } finally {
                    surface.preview = null
                    state.drop(null)
                }
            }
        }
    }
}
