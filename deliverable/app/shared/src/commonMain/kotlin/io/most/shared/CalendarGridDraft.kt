package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectDragGestures
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.unit.dp
import kotlinx.serialization.Serializable
import kotlin.math.floor
import kotlin.math.roundToInt

internal const val CalendarGridDraftStep = 15
private const val DayMinutes = 24 * 60

@Serializable
data class CalendarGridDraft(val day: Long, val startMinute: Int, val endMinute: Int) {
    internal val endDay get() = if (endMinute == DayMinutes) day + 1 else day
    internal val endClockMinute get() = if (endMinute == DayMinutes) 0 else endMinute

    internal fun times(zone: String): Pair<Long, Long>? {
        if (startMinute !in 0..DayMinutes - CalendarGridDraftStep ||
            endMinute !in (startMinute + CalendarGridDraftStep)..DayMinutes
        ) return null
        val start = calendarDraftTime(day, startMinute, zone, false) ?: return null
        val end = calendarDraftTime(endDay, endClockMinute, zone, false) ?: return null
        return (start to end).takeIf { end > start }
    }
}

internal fun calendarGridDraftAt(point: Offset, width: Float, hourHeight: Float, days: LongRange, rtl: Boolean, zone: String): CalendarGridDraft? {
    val target = calendarMoveTarget(point, width, days, hourHeight * 24, 1, days.count(), rtl = rtl) ?: return null
    val minute = floor(point.y * 4 / hourHeight).toInt()
        .coerceIn(0, DayMinutes / CalendarGridDraftStep - 1) * CalendarGridDraftStep
    val draft = CalendarGridDraft(target.day, minute, (minute + 60).coerceAtMost(DayMinutes))
    return draft.takeIf { it.times(zone) != null }
}

internal fun CalendarGridDraft.adjust(
    dayDelta: Int, minuteDelta: Int, days: LongRange, zone: String, resize: Boolean,
): CalendarGridDraft? {
    val next = if (resize) {
        copy(endMinute = (endMinute + minuteDelta).coerceIn(startMinute + CalendarGridDraftStep, DayMinutes))
    } else {
        val duration = endMinute - startMinute
        val start = (startMinute + minuteDelta).coerceIn(0, DayMinutes - duration)
        CalendarGridDraft((day + dayDelta).coerceIn(days.first, days.last), start, start + duration)
    }
    return next.takeIf { it.times(zone) != null }
}

@Composable
internal fun Modifier.calendarGridDraftDrag(
    draft: CalendarGridDraft, days: LongRange, dayWidth: Float, hourHeight: Float, zone: String, rtl: Boolean,
    resize: Boolean, onChange: (CalendarGridDraft) -> Unit,
): Modifier {
    val current by rememberUpdatedState(draft)
    val change by rememberUpdatedState(onChange)
    return pointerInput(days, zone, dayWidth, hourHeight, rtl, resize) {
        var initial = current
        var delta = Offset.Zero
        detectDragGestures(
            onDragStart = {
                initial = current
                delta = Offset.Zero
            },
            onDrag = { _, amount ->
                delta += amount
                val columns = (delta.x / dayWidth).roundToInt() * if (rtl) -1 else 1
                val minutes = (delta.y * 4 / hourHeight).roundToInt() * CalendarGridDraftStep
                initial.adjust(columns, minutes, days, zone, resize)?.let(change)
            },
        )
    }
}

@Composable
internal fun CalendarGridDraftPeek(
    draft: CalendarGridDraft, zone: String, onExpand: () -> Unit, onClose: () -> Unit, modifier: Modifier = Modifier,
) {
    val times = draft.times(zone) ?: return
    val expand by rememberUpdatedState(onExpand)
    Surface(
        modifier = modifier.padding(horizontal = 12.dp).widthIn(max = 560.dp).fillMaxWidth(),
        shape = RoundedCornerShape(topStart = 22.dp, topEnd = 22.dp),
        tonalElevation = 3.dp,
        shadowElevation = 5.dp,
    ) {
        Column(
            Modifier.pointerInput(Unit) {
                var delta = 0f
                detectVerticalDragGestures(
                    onDragStart = { delta = 0f },
                    onDragEnd = { if (delta <= -24.dp.toPx()) expand() },
                    onVerticalDrag = { _, amount -> delta += amount },
                )
            },
        ) {
            Box(Modifier.fillMaxWidth().height(20.dp).clickable(onClickLabel = "Open event editor", onClick = onExpand),
                contentAlignment = Alignment.Center) {
                Box(Modifier.size(32.dp, 4.dp).background(MaterialTheme.colorScheme.outlineVariant, RoundedCornerShape(2.dp)))
            }
            Row(
                Modifier.fillMaxWidth().padding(start = 14.dp, end = 4.dp, bottom = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Column(Modifier.weight(1f).clickable(onClickLabel = "Open event editor", onClick = onExpand)) {
                    Text("New event", style = MaterialTheme.typography.titleMedium)
                    Text(
                        "${calendarDayHeading(draft.day)} · ${calendarTimeLabel(times.first, zone)}–${calendarTimeLabel(times.second, zone)}",
                        style = MaterialTheme.typography.bodySmall,
                    )
                }
                TextButton(onClick = onExpand) { Text("Edit details") }
                IconButton(onClick = onClose) { Icon(Glyphs.Close, contentDescription = "Discard event draft") }
            }
        }
    }
}
