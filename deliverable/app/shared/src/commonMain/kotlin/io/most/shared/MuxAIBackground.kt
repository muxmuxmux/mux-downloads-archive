package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// The mux profile's Background AI section (mux-ai.md "Background AI setting"): Off, With limits or
// No limits. Every number it shows, limits, ranges, per-run bounds and usage, is served by Core
// (core-api.md "Background AI"); the app keeps no copy.

/** The three choices, with Core's wire names. */
enum class MuxAIBackgroundMode(val wire: String, val title: String, val summary: String) {
    Off("off", "Off", "No AI runs from rules or scheduled follow-ups"),
    Limited("limited", "With limits", "Runs stay within the limits below"),
    Unlimited("unlimited", "No limits", "No daily caps or token budgets");

    companion object {
        /** The mode for a wire name; anything unknown is Core's default, With limits. */
        fun of(wire: String): MuxAIBackgroundMode = entries.firstOrNull { it.wire == wire } ?: Limited
    }
}

/** The With limits values, in Core's shape (also its defaults and maximums). */
@Serializable
data class MuxAIBackgroundLimits(
    val runCalls: Int = 0,
    val runTokens: Int = 0,
    val runMinutes: Int = 0,
    val dailyRuns: Int = 0,
    val accountDailyTokens: Int = 0,
)

/** The bounds the next run gets; tokens 0 is no token bound. */
@Serializable
data class MuxAIRunBounds(val calls: Int = 0, val tokens: Int = 0, val minutes: Int = 0)

/** One account's tokens, or one rule's or follow-up's runs, today. */
@Serializable
data class MuxAIBackgroundUsageRow(val id: String = "", val runs: Int = 0, val tokens: Long = 0)

@Serializable
data class MuxAIBackgroundUsage(
    val day: String = "",
    val accounts: List<MuxAIBackgroundUsageRow> = emptyList(),
    val rules: List<MuxAIBackgroundUsageRow> = emptyList(),
    val followups: List<MuxAIBackgroundUsageRow> = emptyList(),
)

/** What muxai.background.get and .set return. */
@Serializable
data class MuxAIBackground(
    val mode: String = "limited",
    val limits: MuxAIBackgroundLimits = MuxAIBackgroundLimits(),
    val defaults: MuxAIBackgroundLimits = MuxAIBackgroundLimits(),
    val maximums: MuxAIBackgroundLimits = MuxAIBackgroundLimits(),
    val run: MuxAIRunBounds = MuxAIRunBounds(),
    val usage: MuxAIBackgroundUsage = MuxAIBackgroundUsage(),
) {
    val choice: MuxAIBackgroundMode get() = MuxAIBackgroundMode.of(mode)
}

suspend fun Api.muxAIBackground(): MuxAIBackground = client.request("muxai.background.get")

/** Saves the mode, and the limits when given; Core refuses a bad value with its range. */
suspend fun Api.setMuxAIBackground(mode: MuxAIBackgroundMode, limits: MuxAIBackgroundLimits? = null): MuxAIBackground =
    client.request("muxai.background.set", buildJsonObject {
        put("mode", mode.wire)
        if (limits != null) put("limits", MostJson.encodeToJsonElement(MuxAIBackgroundLimits.serializer(), limits))
    })

/** The editable limits, in the order they show. */
enum class MuxAIBackgroundLimit(val label: String) {
    RunCalls("Model calls per run"),
    RunTokens("Tokens per run"),
    RunMinutes("Minutes per run"),
    DailyRuns("Runs a day for each rule or follow-up"),
    AccountDailyTokens("Tokens a day for each account"),
}

fun MuxAIBackgroundLimits.limit(l: MuxAIBackgroundLimit): Int = when (l) {
    MuxAIBackgroundLimit.RunCalls -> runCalls
    MuxAIBackgroundLimit.RunTokens -> runTokens
    MuxAIBackgroundLimit.RunMinutes -> runMinutes
    MuxAIBackgroundLimit.DailyRuns -> dailyRuns
    MuxAIBackgroundLimit.AccountDailyTokens -> accountDailyTokens
}

fun MuxAIBackgroundLimits.withLimit(l: MuxAIBackgroundLimit, v: Int): MuxAIBackgroundLimits = when (l) {
    MuxAIBackgroundLimit.RunCalls -> copy(runCalls = v)
    MuxAIBackgroundLimit.RunTokens -> copy(runTokens = v)
    MuxAIBackgroundLimit.RunMinutes -> copy(runMinutes = v)
    MuxAIBackgroundLimit.DailyRuns -> copy(dailyRuns = v)
    MuxAIBackgroundLimit.AccountDailyTokens -> copy(accountDailyTokens = v)
}

/** A limit field's value: a whole number from 1 to [max], digit-group commas and spaces allowed; else null. */
fun muxAILimitValue(text: String, max: Int): Int? {
    val digits = text.trim().replace(",", "").replace(" ", "")
    if (digits.isEmpty() || digits.any { it !in '0'..'9' }) return null
    return digits.toIntOrNull()?.takeIf { it in 1..max }
}

/** The field's error, or null when [text] is a valid value. */
fun muxAILimitError(text: String, max: Int): String? =
    if (muxAILimitValue(text, max) == null) "Enter a whole number from 1 to ${muxAITokens(max.toLong())}" else null

/** The field's label: the limit, its allowed range and its default, as Core serves them. */
fun muxAILimitLabel(l: MuxAIBackgroundLimit, bg: MuxAIBackground): String =
    "${l.label} (1 to ${muxAITokens(bg.maximums.limit(l).toLong())}, default ${muxAITokens(bg.defaults.limit(l).toLong())})"

/** The limits with the edited fields applied, or null while any edited field is not valid. */
fun muxAIEditedLimits(cur: MuxAIBackgroundLimits, edits: Map<MuxAIBackgroundLimit, String>, maximums: MuxAIBackgroundLimits): MuxAIBackgroundLimits? {
    var out = cur
    for ((l, text) in edits) {
        val v = muxAILimitValue(text, maximums.limit(l)) ?: return null
        out = out.withLimit(l, v)
    }
    return out
}

/** "12 of 200,000 tokens today", or "12 tokens today" when nothing caps it. */
fun muxAIUsageOf(used: Long, cap: Long?, one: String, many: String): String {
    val unit = if (cap == null && used == 1L) one else many
    return if (cap == null) "${muxAITokens(used)} $unit today" else "${muxAITokens(used)} of ${muxAITokens(cap)} $unit today"
}

/**
 * The usage lines for one limit: each provider account's tokens next to the account limit, and the
 * busiest rule or follow-up's runs next to the daily runs limit. Per-run limits have none. [accounts]
 * are the known provider accounts (ID to name), shown at 0 when they used nothing; [capped] is
 * false in No limits, where usage shows without a cap.
 */
fun muxAIBackgroundUsageLines(l: MuxAIBackgroundLimit, bg: MuxAIBackground, accounts: List<Pair<String, String>>, capped: Boolean): List<String> =
    when (l) {
        MuxAIBackgroundLimit.AccountDailyTokens -> {
            val used = bg.usage.accounts.associate { it.id to it.tokens }
            val ids = accounts.map { it.first } + bg.usage.accounts.map { it.id }.filter { id -> accounts.none { it.first == id } }
            val names = accounts.toMap()
            val cap = if (capped) bg.limits.accountDailyTokens.toLong() else null
            ids.map { id -> "${names[id] ?: "Removed account"}: ${muxAIUsageOf(used[id] ?: 0L, cap, "token", "tokens")}" }
        }
        MuxAIBackgroundLimit.DailyRuns -> {
            val busiest = (bg.usage.rules + bg.usage.followups).maxOfOrNull { it.runs } ?: 0
            val cap = if (capped) bg.limits.dailyRuns.toLong() else null
            listOf("Busiest rule or follow-up: ${muxAIUsageOf(busiest.toLong(), cap, "run", "runs")}")
        }
        MuxAIBackgroundLimit.RunCalls, MuxAIBackgroundLimit.RunTokens, MuxAIBackgroundLimit.RunMinutes -> emptyList()
    }

/** What the chosen mode means, in plain words, with Core's served per-run bounds for No limits. */
fun muxAIBackgroundNotes(bg: MuxAIBackground): List<String> = buildList {
    when (bg.choice) {
        MuxAIBackgroundMode.Off -> add("Background AI is off. Rules don't start AI runs, and a scheduled follow-up that " +
            "comes due is skipped with a note in the mux chat. Skipped runs are not saved up for later. Rules that group " +
            "notifications or leave a draft still work, since they use no AI.")
        MuxAIBackgroundMode.Limited -> add("Rules and scheduled follow-ups run mux within these limits. A change applies " +
            "to the next run. A rule's own lower limits still apply.")
        MuxAIBackgroundMode.Unlimited -> add("No daily caps or token budgets. Each run still stops after ${bg.run.calls} " +
            "model calls or ${bg.run.minutes} minutes, like a chat reply, and your provider's own rate limits still apply.")
    }
    add("Sending limits that protect your accounts still apply.")
}

/** The Background AI section: the three choices, then the limits or today's usage. */
@Composable
fun MuxAIBackgroundPanel(api: Api, providers: MuxAIProviders?) {
    var bg by remember { mutableStateOf<MuxAIBackground?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var edits by remember { mutableStateOf<Map<MuxAIBackgroundLimit, String>>(emptyMap()) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api) {
        suspend fun load() {
            try { bg = api.muxAIBackground() } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
        }
        load()
        api.client.events.collect { evt ->
            when (evt.type()) {
                "muxai.background.changed", "muxai.turn", "muxai.followups.changed" -> load()
            }
        }
    }
    val save: (MuxAIBackgroundMode, MuxAIBackgroundLimits?) -> Unit = { mode, limits ->
        scope.launch {
            try {
                bg = api.setMuxAIBackground(mode, limits)
                error = null
                if (limits != null) edits = emptyMap()
            } catch (e: Exception) {
                e.rethrowCancellation(); error = e.message
            }
        }
    }
    val cur = bg
    if (cur == null) {
        MuxAIBackgroundText(error ?: "Loading…")
        return
    }
    val accounts = providers?.providers.orEmpty().map { it.id to muxAIAccountName(it) }
    for (m in MuxAIBackgroundMode.entries) {
        Row(Modifier.fillMaxWidth().clickable { if (m != cur.choice) save(m, null) }.padding(horizontal = 8.dp, vertical = 2.dp),
            verticalAlignment = Alignment.CenterVertically) {
            RadioButton(selected = m == cur.choice, onClick = { if (m != cur.choice) save(m, null) })
            Column(Modifier.padding(start = 4.dp)) {
                Text(m.title, style = MaterialTheme.typography.bodyLarge)
                Text(m.summary, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
    }
    for (note in muxAIBackgroundNotes(cur)) MuxAIBackgroundText(note)
    error?.let {
        Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
    }
    when (cur.choice) {
        MuxAIBackgroundMode.Limited -> {
            for (l in MuxAIBackgroundLimit.entries) {
                val text = edits[l] ?: cur.limits.limit(l).toString()
                val fieldError = edits[l]?.let { muxAILimitError(it, cur.maximums.limit(l)) }
                OutlinedTextField(text, { edits = edits + (l to it) }, singleLine = true,
                    label = { Text(muxAILimitLabel(l, cur)) }, isError = fieldError != null,
                    supportingText = if (fieldError != null) ({ Text(fieldError) }) else null,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                    modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 2.dp))
                for (line in muxAIBackgroundUsageLines(l, cur, accounts, capped = true)) MuxAIBackgroundLine(line)
            }
            val edited = muxAIEditedLimits(cur.limits, edits, cur.maximums)
            Row(Modifier.fillMaxWidth().padding(horizontal = 8.dp)) {
                TextButton(onClick = { if (edited != null) save(MuxAIBackgroundMode.Limited, edited) },
                    enabled = edits.isNotEmpty() && edited != null) { Text("Save limits") }
                TextButton(onClick = { edits = emptyMap() }, enabled = edits.isNotEmpty()) { Text("Discard") }
            }
        }
        MuxAIBackgroundMode.Unlimited, MuxAIBackgroundMode.Off -> {
            for (l in listOf(MuxAIBackgroundLimit.AccountDailyTokens, MuxAIBackgroundLimit.DailyRuns)) {
                for (line in muxAIBackgroundUsageLines(l, cur, accounts, capped = false)) MuxAIBackgroundLine(line)
            }
        }
    }
}

@Composable
private fun MuxAIBackgroundLine(text: String) {
    Text(text, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(horizontal = 16.dp, vertical = 2.dp))
}

@Composable
private fun MuxAIBackgroundText(text: String) {
    Text(text, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
}
