package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// The mux profile's Scheduled section (mux-ai.md "Scheduled follow-ups"): each active follow-up's
// next run, recurrence and exact instruction, with Edit (time and text) and Cancel.

@Serializable
data class MuxAIFollowupRepeat(
    val freq: String = "",
    val byDay: List<String> = emptyList(),
    val byHour: List<Int> = emptyList(),
    val byMinute: List<Int> = emptyList(),
    val until: String = "",
    val count: Int = 0,
)

/** One follow-up as core-api.md "muxai.followups.list" sends it. */
@Serializable
data class MuxAIFollowup(
    val id: String = "",
    val profileId: String = "",
    val instruction: String = "",
    val dueTs: Long = 0,
    /** The IANA zone it was saved in; its wall times are kept there. */
    val zone: String = "",
    /** The wall time asked for, YYYY-MM-DDTHH:MM in [zone]. */
    val local: String = "",
    /** The next run's wall time in [zone]. */
    val nextLocal: String = "",
    val anchor: String = "",
    val repeat: MuxAIFollowupRepeat? = null,
    val runs: Int = 0,
    val state: String = "",
)

@Serializable
data class MuxAIFollowupList(
    val followups: List<MuxAIFollowup> = emptyList(),
    /** The device's IANA zone. */
    val zone: String = "",
    /** The device's local time now, YYYY-MM-DDTHH:MM. */
    val nowLocal: String = "",
)

private fun followupParams(profileId: String?, extra: kotlinx.serialization.json.JsonObjectBuilder.() -> Unit = {}) = buildJsonObject {
    profileId?.let { put("profile_id", it) }
    extra()
}

suspend fun Api.muxAIFollowups(profileId: String?): MuxAIFollowupList =
    client.request("muxai.followups.list", followupParams(profileId))

suspend fun Api.muxAIFollowupEdit(profileId: String?, params: JsonObject) {
    client.call("muxai.followups.edit", JsonObject(followupParams(profileId) + params))
}

suspend fun Api.muxAIFollowupCancel(profileId: String?, id: String) {
    client.call("muxai.followups.cancel", followupParams(profileId) { put("id", id) })
}

/** A wall time's parts, from YYYY-MM-DDTHH:MM; null when it is not one. */
internal data class MuxAIWallTime(val year: Int, val month: Int, val day: Int, val hour: Int, val minute: Int) {
    val date: String get() = "${year.toString().padStart(4, '0')}-${pad2(month)}-${pad2(day)}"
    val clock: String get() = "${pad2(hour)}:${pad2(minute)}"
}

private fun pad2(n: Int) = n.toString().padStart(2, '0')

internal fun parseMuxAIWallTime(s: String): MuxAIWallTime? {
    val m = Regex("""^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})$""").matchEntire(s.trim()) ?: return null
    val (y, mo, d, h, mi) = m.destructured.toList().map { it.toInt() }
    if (mo !in 1..12 || d !in 1..muxAIDaysInMonth(y, mo) || h !in 0..23 || mi !in 0..59) return null
    return MuxAIWallTime(y, mo, d, h, mi)
}

internal fun muxAIDaysInMonth(year: Int, month: Int): Int = when (month) {
    2 -> if ((year % 4 == 0 && year % 100 != 0) || year % 400 == 0) 29 else 28
    4, 6, 9, 11 -> 30
    else -> 31
}

/** The weekday of a date, 0 for Monday to 6 for Sunday. */
internal fun muxAIWeekday(year: Int, month: Int, day: Int): Int {
    val t = intArrayOf(0, 3, 2, 5, 0, 3, 5, 1, 4, 6, 2, 4)
    val y = if (month < 3) year - 1 else year
    val sundayFirst = (y + y / 4 - y / 100 + y / 400 + t[month - 1] + day) % 7
    return (sundayFirst + 6) % 7
}

private fun nextDate(w: MuxAIWallTime): String = when {
    w.day < muxAIDaysInMonth(w.year, w.month) -> w.copy(day = w.day + 1).date
    w.month < 12 -> w.copy(month = w.month + 1, day = 1).date
    else -> w.copy(year = w.year + 1, month = 1, day = 1).date
}

private val shortDays = listOf("Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun")
private val longDays = listOf("Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday")
private val shortMonths = listOf("Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec")
private val dayCodes = listOf("MO", "TU", "WE", "TH", "FR", "SA", "SU")

/** A date in words relative to now: Today, Tomorrow, Thu, Dec 3, or with the year when it differs. */
internal fun muxAIFollowupDay(w: MuxAIWallTime, now: MuxAIWallTime?): String {
    if (now != null && w.date == now.date) return "Today"
    if (now != null && w.date == nextDate(now)) return "Tomorrow"
    val base = "${shortDays[muxAIWeekday(w.year, w.month, w.day)]}, ${shortMonths[w.month - 1]} ${w.day}"
    return if (now != null && now.year != w.year) "$base, ${w.year}" else base
}

/**
 * When a follow-up runs next, for its row: "Tomorrow at 09:00", "Thu, Dec 3 at 09:00", with
 * "Next: " for a recurring one, and its zone in parentheses when it is not the device's.
 */
fun muxAIFollowupWhen(f: MuxAIFollowup, nowLocal: String, deviceZone: String): String {
    val w = parseMuxAIWallTime(f.nextLocal.ifBlank { f.local }) ?: return f.nextLocal.ifBlank { f.local }
    val text = muxAIFollowupDay(w, parseMuxAIWallTime(nowLocal)) + " at " + w.clock
    val zone = if (f.zone.isNotBlank() && deviceZone.isNotBlank() && f.zone != deviceZone) " (${f.zone})" else ""
    return (if (f.repeat != null) "Next: " else "") + text + zone
}

/** A recurring follow-up's rule in words, "Every weekday at 08:00"; null for a one-time follow-up. */
fun muxAIFollowupRepeatLine(f: MuxAIFollowup): String? {
    val r = f.repeat ?: return null
    val minutes = r.byMinute.ifEmpty { listOf(0) }
    val clocks = r.byHour.flatMap { h -> minutes.map { m -> h * 60 + m } }.sorted().map { "${pad2(it / 60)}:${pad2(it % 60)}" }
    val days = r.byDay.sortedBy { dayCodes.indexOf(it) }
    val dayText = when (days.joinToString(",")) {
        "", "MO,TU,WE,TH,FR,SA,SU" -> "Every day"
        "MO,TU,WE,TH,FR" -> "Every weekday"
        "SA,SU" -> "Every weekend day"
        else -> "Every " + joinWithAnd(days.mapNotNull { d -> dayCodes.indexOf(d).takeIf { it >= 0 }?.let { longDays[it] } })
    }
    val tail = buildList {
        if (r.until.isNotBlank()) {
            val u = parseMuxAIWallTime(r.until + "T00:00")
            add("until " + (u?.let { "${shortMonths[it.month - 1]} ${it.day}, ${it.year}" } ?: r.until))
        }
        if (r.count > 0) {
            val left = (r.count - f.runs).coerceAtLeast(0)
            add(if (left == 1) "1 more run" else "$left more runs")
        }
    }
    return (dayText + " at " + joinWithAnd(clocks) + tail.joinToString("") { ", $it" })
}

private fun joinWithAnd(xs: List<String>): String = when (xs.size) {
    0 -> ""
    1 -> xs[0]
    else -> xs.dropLast(1).joinToString(", ") + " and " + xs.last()
}

/** The longest instruction Core keeps (mux-ai.md "Limits and storage"). */
internal const val MuxAIFollowupMaxInstruction = 1000

/** HH:MM from what the user typed (9:05, 09:05); null when it is not a time. */
fun normalizeMuxAIClock(s: String): String? {
    val m = Regex("""^(\d{1,2}):(\d{2})$""").matchEntire(s.trim()) ?: return null
    val h = m.groupValues[1].toInt()
    val mi = m.groupValues[2].toInt()
    if (h !in 0..23 || mi !in 0..59) return null
    return "${pad2(h)}:${pad2(mi)}"
}

/**
 * Checks the Scheduled section's edit form; null when it can be saved. [nowLocal] is the device's
 * local time, given only when the follow-up's zone is the device's, so a past time is caught
 * before Core refuses it. A recurring follow-up has no date.
 */
fun validateMuxAIFollowupEdit(text: String, date: String, time: String, recurring: Boolean, nowLocal: String? = null): String? {
    val t = text.trim()
    if (t.isEmpty()) return "Enter what mux should do"
    if (t.length > MuxAIFollowupMaxInstruction) return "Keep it to ${muxAITokens(MuxAIFollowupMaxInstruction.toLong())} characters"
    val clock = normalizeMuxAIClock(time) ?: return "Enter the time as HH:MM, like 09:00"
    if (recurring) return if (date.isBlank()) null else "A repeating follow-up has no date"
    val wall = parseMuxAIWallTime(date.trim() + "T" + clock) ?: return "Enter the date as YYYY-MM-DD"
    val now = nowLocal?.let { parseMuxAIWallTime(it) }
    if (now != null && "${wall.date}T${wall.clock}" <= "${now.date}T${now.clock}") return "That time has already passed"
    return null
}

/** The edit's parameters: only what changed. Empty when nothing did. */
fun muxAIFollowupEditParams(f: MuxAIFollowup, text: String, date: String, time: String): JsonObject {
    val current = parseMuxAIWallTime(f.nextLocal.ifBlank { f.local })
    val clock = normalizeMuxAIClock(time)
    return buildJsonObject {
        if (text.trim() != f.instruction) put("instruction", text.trim())
        val timeChanged = clock != null && clock != current?.clock
        val dateChanged = f.repeat == null && date.trim().isNotEmpty() && date.trim() != current?.date
        if (timeChanged || dateChanged) {
            if (f.repeat == null) put("date", date.trim().ifEmpty { current?.date.orEmpty() })
            put("time", clock ?: current?.clock.orEmpty())
        }
    }.let { o -> if (o.isEmpty()) o else JsonObject(o + ("id" to JsonPrimitive(f.id))) }
}

/** Scheduled follow-ups in Settings → Mux AI. */
@Composable
fun MuxAIScheduledPanel(api: Api, profileId: String?) {
    val scope = rememberCoroutineScope()
    var list by remember { mutableStateOf<MuxAIFollowupList?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var editing by remember { mutableStateOf<MuxAIFollowup?>(null) }
    var cancelling by remember { mutableStateOf<MuxAIFollowup?>(null) }

    suspend fun load() {
        try {
            list = api.muxAIFollowups(profileId)
            error = null
        } catch (e: Exception) {
            e.rethrowCancellation(); error = e.message
        }
    }
    LaunchedEffect(api, profileId) {
        load()
        api.client.events.collect { evt -> if (evt.type() == "muxai.followups.changed") load() }
    }

    Column(Modifier.fillMaxWidth()) {
        Text("Ask mux in its chat to run again later, like \"in 2 hours check whether Alice replied\". " +
            "Follow-ups are kept only on this device.",
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
        error?.let {
            Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall,
                modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
        }
        val current = list
        when {
            current == null -> Text("Loading…", modifier = Modifier.padding(16.dp))
            current.followups.isEmpty() -> Text("Nothing scheduled.", modifier = Modifier.padding(16.dp),
                color = MaterialTheme.colorScheme.onSurfaceVariant)
            else -> current.followups.forEachIndexed { i, f ->
                if (i > 0) HorizontalDivider()
                Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(muxAIFollowupWhen(f, current.nowLocal, current.zone), fontWeight = FontWeight.SemiBold)
                    muxAIFollowupRepeatLine(f)?.let {
                        Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    Text("“${f.instruction}”", style = MaterialTheme.typography.bodyMedium)
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        TextButton(onClick = { editing = f }) { Text("Edit") }
                        TextButton(onClick = { cancelling = f }) { Text("Cancel") }
                    }
                }
            }
        }
    }
    editing?.let { f ->
        val nowLocal = list?.takeIf { it.zone == f.zone }?.nowLocal
        MuxAIFollowupEditDialog(f, nowLocal, onDismiss = { editing = null }, onSave = { params ->
            api.muxAIFollowupEdit(profileId, params)
            editing = null
            load()
        })
    }
    cancelling?.let { f ->
        AlertDialog(onDismissRequest = { cancelling = null },
            title = { Text("Cancel this follow-up?") },
            text = { Text("“${f.instruction}”") },
            confirmButton = {
                TextButton(onClick = {
                    cancelling = null
                    scope.launch {
                        try {
                            api.muxAIFollowupCancel(profileId, f.id)
                        } catch (e: Exception) {
                            e.rethrowCancellation(); error = e.message
                        }
                        load()
                    }
                }) { Text("Cancel follow-up") }
            },
            dismissButton = { TextButton(onClick = { cancelling = null }) { Text("Keep") } })
    }
}

/** Edits a follow-up's text and time; the date only for a one-time follow-up. */
@Composable
private fun MuxAIFollowupEditDialog(f: MuxAIFollowup, nowLocal: String?, onDismiss: () -> Unit, onSave: suspend (JsonObject) -> Unit) {
    val scope = rememberCoroutineScope()
    val wall = parseMuxAIWallTime(f.nextLocal.ifBlank { f.local })
    val recurring = f.repeat != null
    var text by remember(f.id) { mutableStateOf(f.instruction) }
    var date by remember(f.id) { mutableStateOf(if (recurring) "" else wall?.date.orEmpty()) }
    var time by remember(f.id) { mutableStateOf(wall?.clock.orEmpty()) }
    var error by remember(f.id) { mutableStateOf<String?>(null) }
    AlertDialog(onDismissRequest = onDismiss,
        title = { Text("Edit follow-up") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(text, { text = it }, label = { Text("What mux should do") })
                if (!recurring) OutlinedTextField(date, { date = it }, label = { Text("Date (YYYY-MM-DD)") }, singleLine = true)
                OutlinedTextField(time, { time = it }, label = { Text(if (recurring) "Time of day (HH:MM)" else "Time (HH:MM)") },
                    singleLine = true)
                if (f.zone.isNotBlank()) {
                    Text("Times are in ${f.zone}.", style = MaterialTheme.typography.bodySmall)
                }
                error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
            }
        },
        confirmButton = {
            TextButton(onClick = {
                val problem = validateMuxAIFollowupEdit(text, date, time, recurring, nowLocal)
                if (problem != null) {
                    error = problem
                    return@TextButton
                }
                val params = muxAIFollowupEditParams(f, text, date, time)
                if (params.isEmpty()) {
                    onDismiss()
                    return@TextButton
                }
                scope.launch {
                    try {
                        onSave(params)
                    } catch (e: Exception) {
                        e.rethrowCancellation(); error = e.message
                    }
                }
            }) { Text("Save") }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Close") } })
}
