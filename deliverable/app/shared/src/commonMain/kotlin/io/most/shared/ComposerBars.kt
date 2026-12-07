package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Checkbox
import androidx.compose.material3.DatePicker
import androidx.compose.material3.DatePickerDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TimePicker
import androidx.compose.material3.rememberDatePickerState
import androidx.compose.material3.rememberTimePickerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp

// The composer's mode bars (views.md "Composer"): send later with separate date and time chips, and
// translate with separate From and To chips.

private const val DAY_MS = 86_400_000L
private val ShortMonths = listOf("Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec")
private val ShortWeekdays = listOf("Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun")

/** "Mon 24 Nov" for the date chip. */
fun dateChipLabel(ts: Long): String {
    val p = localParts(ts)
    return "${ShortWeekdays[p.weekday - 1]} ${p.day} ${ShortMonths[p.month - 1]}"
}

/** "14:00" for the time chip. */
fun timeChipLabel(ts: Long): String {
    val p = localParts(ts)
    return "${p.hour.toString().padStart(2, '0')}:${p.minute.toString().padStart(2, '0')}"
}

/** [ts] moved to the date picker's day [utcDayMs], keeping its local time of day. */
fun withDate(ts: Long, utcDayMs: Long): Long {
    val p = localParts(ts)
    return localDateTime(utcDayMs, p.hour, p.minute)
}

/** [ts] at [hour]:[minute] on its own local day. */
fun withTime(ts: Long, hour: Int, minute: Int): Long = localDateTime(localParts(ts).epochDay * DAY_MS, hour, minute)

/** The bar's frame: an icon, the content, and ×. */
@Composable
private fun BarFrame(icon: ImageVector, onClose: () -> Unit, content: @Composable () -> Unit) {
    Row(Modifier.fillMaxWidth().padding(horizontal = 4.dp, vertical = 2.dp).clip(RoundedCornerShape(10.dp))
        .background(MaterialTheme.colorScheme.secondaryContainer).padding(start = 10.dp),
        verticalAlignment = Alignment.CenterVertically) {
        Icon(icon, contentDescription = null, modifier = Modifier.size(18.dp), tint = MaterialTheme.colorScheme.onSecondaryContainer)
        Box(Modifier.weight(1f).padding(horizontal = 6.dp, vertical = 4.dp)) { content() }
        IconButton(onClick = onClose, modifier = Modifier.size(40.dp)) {
            Icon(Glyphs.Close, contentDescription = "Cancel", modifier = Modifier.size(16.dp))
        }
    }
}

/** A tappable chip with a chevron: "Mon 24 Nov ▾". */
@Composable
fun BarChip(label: String, description: String, onClick: () -> Unit) {
    Row(Modifier.clip(RoundedCornerShape(8.dp)).background(MaterialTheme.colorScheme.surface)
        .clickable(onClickLabel = description, onClick = onClick).padding(start = 10.dp, end = 6.dp, top = 6.dp, bottom = 6.dp),
        verticalAlignment = Alignment.CenterVertically) {
        Text(label, style = MaterialTheme.typography.labelLarge, maxLines = 1, overflow = TextOverflow.Ellipsis)
        Icon(Glyphs.ArrowDown, contentDescription = null, modifier = Modifier.size(16.dp))
    }
}

/** A small preset chip, such as "In 1 h". */
@Composable
private fun PresetChip(label: String, onClick: () -> Unit) {
    Text(label, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSecondaryContainer,
        modifier = Modifier.clip(RoundedCornerShape(8.dp)).clickable(onClick = onClick).padding(horizontal = 8.dp, vertical = 6.dp))
}

@Composable
internal fun SendLaterRandomization(checked: Boolean, enabled: Boolean, onCheckedChange: (Boolean) -> Unit) {
    Row(
        Modifier.fillMaxWidth().toggleable(checked, enabled = enabled, role = Role.Checkbox, onValueChange = onCheckedChange),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Checkbox(checked = checked, onCheckedChange = null, enabled = enabled, modifier = Modifier.padding(6.dp))
        Text("Randomize up to 5 minutes after this time", style = MaterialTheme.typography.bodySmall)
    }
}

/**
 * Send-later mode's bar: a date chip and a time chip, each opening only its own picker, the relative
 * hint, small presets, and ×. A time in the past is refused.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SendLaterBar(
    due: Long, onChange: (Long) -> Unit, onClose: () -> Unit,
    randomize: Boolean = false, onRandomize: ((Boolean) -> Unit)? = null, enabled: Boolean = true,
) {
    var pickDate by remember { mutableStateOf(false) }
    var pickTime by remember { mutableStateOf(false) }
    var pickCustom by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    fun set(ts: Long) {
        if (!enabled) return
        error = sendTimeError(ts, nowMillis())
        if (error == null) onChange(ts)
    }
    if (pickCustom) SendTimePicker(initialMillis = due, onDismiss = { pickCustom = false }, onPicked = { pickCustom = false; set(it) })
    BarFrame(Glyphs.Clock, onClose) {
        Column {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                BarChip(dateChipLabel(due), "Change the date") { pickDate = true }
                BarChip(timeChipLabel(due), "Change the time") { pickTime = true }
                Text(friendlyTime(due, MinuteClock.now), style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSecondaryContainer, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            Row(Modifier.horizontalScroll(rememberScrollState()).padding(top = 2.dp)) {
                // The Snooze sheet's kind of presets, resolved in local time (views.md "Composer").
                val now = MinuteClock.now
                val zone = remember { localZoneId() }
                for (preset in remember(now / 60_000L) { sendLaterPresets(now, zone) }) {
                    PresetChip(preset.label) {
                        set(sendLaterPresets(nowMillis(), zone).firstOrNull { it.label == preset.label }?.ts ?: preset.ts)
                    }
                }
                PresetChip("Custom…") { pickCustom = true }
            }
            if (onRandomize != null) SendLaterRandomization(randomize, enabled, onRandomize)
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
        }
    }
    if (pickDate) {
        val state = rememberDatePickerState(initialSelectedDateMillis = localParts(due).epochDay * DAY_MS)
        DatePickerDialog(
            onDismissRequest = { pickDate = false },
            confirmButton = { TextButton(onClick = { pickDate = false; state.selectedDateMillis?.let { set(withDate(due, it)) } }) { Text("OK") } },
            dismissButton = { TextButton(onClick = { pickDate = false }) { Text("Cancel") } },
        ) { DatePicker(state) }
    }
    if (pickTime) {
        val p = localParts(due)
        val state = rememberTimePickerState(initialHour = p.hour, initialMinute = p.minute)
        AlertDialog(
            onDismissRequest = { pickTime = false },
            title = { Text("Send at") },
            text = { TimePicker(state) },
            confirmButton = { TextButton(onClick = { pickTime = false; set(withTime(due, state.hour, state.minute)) }) { Text("OK") } },
            dismissButton = { TextButton(onClick = { pickTime = false }) { Text("Cancel") } },
        )
    }
}

/**
 * Translate mode's bar: "[English ▾] → [Slovak ▾]", the left chip picking the source (or Detect),
 * the right the target, with the live preview [line] below.
 */
@Composable
fun TranslateBar(
    fromLabel: String,
    to: String,
    from: String?,
    line: String,
    langs: List<String>,
    needsModels: List<String>?,
    onFrom: (String?) -> Unit,
    onTo: (String) -> Unit,
    onDownload: (List<String>) -> Unit,
    onClose: () -> Unit,
) {
    var fromMenu by remember { mutableStateOf(false) }
    var toMenu by remember { mutableStateOf(false) }
    BarFrame(Glyphs.Translate, onClose) {
        Column {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Box {
                    BarChip(fromLabel, "Translate from") { fromMenu = true }
                    DropdownMenu(expanded = fromMenu, onDismissRequest = { fromMenu = false }) {
                        DropdownMenuItem(leadingIcon = menuCheck(from == null), text = { Text("Detect automatically") },
                            onClick = { fromMenu = false; onFrom(null) })
                        HorizontalDivider()
                        for (l in langs) {
                            DropdownMenuItem(leadingIcon = menuCheck(from == l), text = { Text(languageName(l)) },
                                onClick = { fromMenu = false; onFrom(l) })
                        }
                    }
                }
                Text("→", modifier = Modifier.padding(horizontal = 6.dp), color = MaterialTheme.colorScheme.onSecondaryContainer)
                Box {
                    BarChip(languageName(to), "Translate to") { toMenu = true }
                    DropdownMenu(expanded = toMenu, onDismissRequest = { toMenu = false }) {
                        for (l in langs) {
                            DropdownMenuItem(leadingIcon = menuCheck(to == l), text = { Text(languageName(l)) },
                                onClick = { toMenu = false; onTo(l) })
                        }
                    }
                }
                if (needsModels != null) {
                    Spacer(Modifier.width(6.dp))
                    TextButton(onClick = { onDownload(needsModels) }) { Text("Download") }
                }
            }
            Text(line, style = MaterialTheme.typography.bodySmall, maxLines = 3, overflow = TextOverflow.Ellipsis,
                color = MaterialTheme.colorScheme.onSecondaryContainer, modifier = Modifier.padding(top = 2.dp))
        }
    }
}
