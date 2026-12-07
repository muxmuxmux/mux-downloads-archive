package io.most.shared

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.DatePicker
import androidx.compose.material3.DatePickerDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TimePicker
import androidx.compose.material3.rememberDatePickerState
import androidx.compose.material3.rememberTimePickerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

// The Snooze sheet (views.md "Reminders and snooze"): presets resolved in local time, a row that
// nudges the selected time, Custom… and a Snooze button. The time math is pure, a function of now
// and the time zone, so it is tested without a device.

private const val MINUTE_MS = 60_000L
private const val HOUR_MS = 60 * MINUTE_MS
private const val DAY_MS = 24 * HOUR_MS

/** A preset of the Snooze sheet and the moment it resolves to. */
data class SnoozePreset(val label: String, val ts: Long)

/**
 * The presets at [now] in [zone]: In 1 hour and In 3 hours (to the minute), This evening (18:00,
 * before 17:00 only), Tomorrow morning (10:00), This weekend (Saturday 10:00, Monday to Thursday)
 * and Next week (the following Monday 10:00).
 */
fun snoozePresets(now: Long, zone: String): List<SnoozePreset> {
    val p = zoneParts(now, zone)
    val minute = now - now.mod(MINUTE_MS)
    val out = mutableListOf(
        SnoozePreset("In 1 hour", minute + HOUR_MS),
        SnoozePreset("In 3 hours", minute + 3 * HOUR_MS),
    )
    if (p.hour < 17) out += SnoozePreset("This evening", zoneMillis(p.epochDay, 18, 0, zone))
    out += SnoozePreset("Tomorrow morning", zoneMillis(p.epochDay + 1, 10, 0, zone))
    if (p.weekday in 1..4) out += SnoozePreset("This weekend", zoneMillis(p.epochDay + 6 - p.weekday, 10, 0, zone))
    out += SnoozePreset("Next week", zoneMillis(p.epochDay + 8 - p.weekday, 10, 0, zone))
    return out
}

/** The units of the sheet's nudge row. */
enum class SnoozeUnit(val short: String) { Hour("h"), Day("d"), Week("w") }

/**
 * [ts] moved by [by] [unit]s in [zone]. Hours are exact; days and weeks keep the wall-clock time, so
 * Tomorrow 10:00 + 1 d is 10:00 the day after even across a daylight saving change.
 */
fun adjustSnooze(ts: Long, unit: SnoozeUnit, by: Int, zone: String): Long {
    if (unit == SnoozeUnit.Hour) return ts + by * HOUR_MS
    val p = zoneParts(ts, zone)
    val days = if (unit == SnoozeUnit.Week) 7L * by else by.toLong()
    return zoneMillis(p.epochDay + days, p.hour, p.minute, zone)
}

/** Whether nudging [ts] keeps it after [now]; the sheet disables a step that would not. */
fun canAdjustSnooze(ts: Long, unit: SnoozeUnit, by: Int, now: Long, zone: String): Boolean =
    adjustSnooze(ts, unit, by, zone) > now

private val Weekdays = listOf("Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun")
private val Months = listOf("Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec")

/**
 * The resolved time of a snooze: "Today 15:40", "Tomorrow 10:00", "Sat 10:00" within the week,
 * then "Mon 7 Dec 10:00", with the year when it differs from [now]'s.
 */
fun snoozeTimeLabel(ts: Long, now: Long, zone: String): String {
    val t = zoneParts(ts, zone)
    val n = zoneParts(now, zone)
    val clock = "${t.hour}:${t.minute.toString().padStart(2, '0')}"
    return when (val days = t.epochDay - n.epochDay) {
        0L -> "Today $clock"
        1L -> "Tomorrow $clock"
        in 2L..6L -> "${Weekdays[t.weekday - 1]} $clock"
        else -> "${Weekdays[t.weekday - 1]} ${t.day} ${Months[t.month - 1]}" +
            (if (t.year != n.year) " ${t.year}" else "") + " $clock"
    }
}

/**
 * The Snooze sheet. Tapping a preset selects it, the nudge row moves the selection, and Snooze
 * confirms; long-pressing a preset snoozes to it at once.
 */
@OptIn(ExperimentalMaterial3Api::class, ExperimentalFoundationApi::class)
@Composable
fun SnoozeSheet(onSnooze: (dueTs: Long) -> Unit, onDismiss: () -> Unit) {
    val zone = remember { localZoneId() }
    val now = MinuteClock.now
    val presets = remember(now / MINUTE_MS) { snoozePresets(now, zone) }
    var selected by remember { mutableLongStateOf(presets.first().ts) }
    var custom by remember { mutableStateOf(false) }
    if (custom) {
        SnoozeCustomPicker(selected, zone, onPicked = { selected = it; custom = false }, onCancel = { custom = false })
        return
    }
    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp).padding(bottom = 24.dp)) {
            Text("Snooze until", style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.onSurfaceVariant)
            Text(snoozeTimeLabel(selected, now, zone), style = MaterialTheme.typography.headlineMedium,
                modifier = Modifier.padding(top = 4.dp, bottom = 12.dp))
            for (preset in presets) {
                val on = preset.ts == selected
                Row(
                    Modifier.fillMaxWidth()
                        .then(if (on) Modifier.background(MaterialTheme.colorScheme.secondaryContainer, RoundedCornerShape(8.dp)) else Modifier)
                        .combinedClickable(onClick = { selected = preset.ts }, onLongClick = { onSnooze(preset.ts) })
                        .padding(horizontal = 8.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(preset.label, modifier = Modifier.weight(1f))
                    Text(snoozeTimeLabel(preset.ts, now, zone), style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
            Row(
                Modifier.fillMaxWidth().combinedClickable(onClick = { custom = true }).padding(horizontal = 8.dp, vertical = 12.dp),
            ) { Text("Custom…") }
            Row(Modifier.fillMaxWidth().padding(vertical = 8.dp), horizontalArrangement = Arrangement.SpaceBetween) {
                for (unit in SnoozeUnit.entries) {
                    for (by in listOf(-1, 1)) {
                        TextButton(
                            onClick = { selected = adjustSnooze(selected, unit, by, zone) },
                            enabled = by > 0 || canAdjustSnooze(selected, unit, by, nowMillis(), zone),
                            contentPadding = PaddingValues(horizontal = 6.dp),
                            modifier = Modifier.weight(1f),
                        ) { Text((if (by < 0) "−1 " else "+1 ") + unit.short, maxLines = 1) }
                    }
                }
            }
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End, verticalAlignment = Alignment.CenterVertically) {
                TextButton(onClick = onDismiss) { Text("Cancel") }
                Spacer(Modifier.width(8.dp))
                Button(onClick = { onSnooze(selected) }, enabled = selected > now) { Text("Snooze") }
            }
        }
    }
}

/** Custom…: a date and then a time, starting from [initial]. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun SnoozeCustomPicker(initial: Long, zone: String, onPicked: (Long) -> Unit, onCancel: () -> Unit) {
    val start = remember { zoneParts(initial, zone) }
    // The date picker works in UTC midnights.
    val dateState = rememberDatePickerState(initialSelectedDateMillis = start.epochDay * DAY_MS)
    val timeState = rememberTimePickerState(initialHour = start.hour, initialMinute = start.minute)
    var step by remember { mutableStateOf(1) }
    var error by remember { mutableStateOf<String?>(null) }
    if (step == 1) {
        DatePickerDialog(onDismissRequest = onCancel,
            confirmButton = { TextButton(enabled = dateState.selectedDateMillis != null, onClick = { step = 2 }) { Text("Next") } },
            dismissButton = { TextButton(onClick = onCancel) { Text("Cancel") } }) { DatePicker(dateState) }
        return
    }
    AlertDialog(onDismissRequest = onCancel,
        title = { Text("Time") },
        text = {
            Column {
                TimePicker(timeState)
                error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = {
            TextButton(onClick = {
                val day = (dateState.selectedDateMillis ?: return@TextButton).floorDiv(DAY_MS)
                val ts = zoneMillis(day, timeState.hour, timeState.minute, zone)
                if (ts <= nowMillis()) error = "Pick a time in the future." else onPicked(ts)
            }) { Text("Set") }
        },
        dismissButton = { TextButton(onClick = { step = 1 }) { Text("Back") } })
}
