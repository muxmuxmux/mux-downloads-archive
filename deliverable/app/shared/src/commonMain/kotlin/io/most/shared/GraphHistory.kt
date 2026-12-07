package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// The graph history pass's progress and controls (directory.md "History pass"): Settings ›
// People & contacts › Graph history.

/** One account's history job in `history.status`. */
@Serializable
data class HistorySource(
    val accountId: String,
    val network: String = "",
    val name: String = "",
    val job: String = "",
    /** running, waiting, paused, off, done or error. */
    val state: String = "",
    val read: Long = 0,
    val total: Long = 0,
    val percent: Int = 0,
    /** The oldest year read so far, 0 before the first page. */
    val year: Int = 0,
    val error: String = "",
)

/** `history.status`: the switch, the pause, why the device holds the pass, and each source. */
@Serializable
data class HistoryStatus(
    val enabled: Boolean = true,
    val paused: Boolean = false,
    /** offline, metered, battery_saver, low_battery, in_use or device; "" when the device allows it. */
    val hold: String = "",
    val sources: List<HistorySource> = emptyList(),
)

suspend fun Api.historyStatus(): HistoryStatus = client.request("history.status")

suspend fun Api.setHistory(enabled: Boolean? = null, paused: Boolean? = null): HistoryStatus =
    client.request("history.set", buildJsonObject {
        enabled?.let { put("enabled", it) }
        paused?.let { put("paused", it) }
    })

const val GRAPH_HISTORY_TITLE = "Graph history"
const val GRAPH_HISTORY_SWITCH = "Build graph history"
const val GRAPH_HISTORY_NOTE = "Reads who was in your past chats and who wrote to whom, never the messages"

/** Why the device holds the pass, in plain words. */
fun historyHoldText(hold: String): String = when (hold) {
    "offline" -> "Waiting for a connection"
    "metered" -> "Waiting for Wi-Fi"
    "battery_saver" -> "Waiting: Battery Saver is on"
    "low_battery" -> "Waiting for charging (battery low)"
    "in_use" -> "Waiting until the phone is charging or not in use"
    else -> "Waiting"
}

/** A source's state: "Running", "Waiting for Wi-Fi", "Paused", "Done", "Off" or its error. */
fun historyStateText(s: HistorySource, hold: String): String = when (s.state) {
    "running" -> "Running"
    "waiting" -> historyHoldText(hold)
    "paused" -> "Paused"
    "done" -> "Done"
    "off" -> "Off"
    "error" -> s.error.ifBlank { "Stopped on an error" }
    else -> s.state.replaceFirstChar { it.uppercase() }
}

/** What a source reads, counted: threads on Messenger, messages elsewhere. */
private fun historyUnit(s: HistorySource): String = if (s.network == "messenger") "threads" else "messages"

/** A source's progress: "40%", "120 threads read, back to 2019", or "" when done or before the first page. */
fun historyProgressText(s: HistorySource): String = when {
    s.state == "done" -> ""
    s.total > 0 -> "${s.percent}%"
    s.read > 0 -> "${s.read} ${historyUnit(s)} read" + (if (s.year > 0) ", back to ${s.year}" else "")
    else -> ""
}

/** A source's row under its name: "Running · 40%", "Waiting for Wi-Fi · 120 threads read, back to 2019". */
fun historyRowLine(s: HistorySource, hold: String): String =
    listOf(historyStateText(s, hold), historyProgressText(s)).filter { it.isNotEmpty() }.joinToString(" · ")

/** One source in the summary line: "WhatsApp done", "Gmail 12%", "Messenger back to 2019". */
private fun historySummaryPart(s: HistorySource): String {
    val name = s.name.ifBlank { networkLabel(s.network) }
    return when {
        s.state == "done" -> "$name done"
        s.state == "error" -> "$name stopped"
        s.total > 0 -> "$name ${s.percent}%"
        s.year > 0 -> "$name back to ${s.year}"
        else -> "$name starting"
    }
}

/** The People & contacts line: "Building your graph history: WhatsApp done, Messenger 40%, Gmail 12%". */
fun historySummaryLine(st: HistoryStatus): String {
    if (!st.enabled) return "Off. What was recorded is kept"
    val active = st.sources.filter { it.state != "off" }
    if (active.isEmpty()) return "No account has history to read"
    val parts = active.joinToString(", ") { historySummaryPart(it) }
    return when {
        active.all { it.state == "done" } -> "Graph history built: $parts"
        st.paused -> "Paused: $parts"
        else -> "Building your graph history: $parts"
    }
}

/**
 * Loads `history.status` and keeps it current while shown: on return to the app, every 30 seconds,
 * and when the directory changes.
 */
@Composable
private fun rememberHistoryStatus(api: Api, onError: (String?) -> Unit = {}): Pair<HistoryStatus?, (HistoryStatus) -> Unit> {
    var status by remember(api) { mutableStateOf<HistoryStatus?>(null) }
    var reload by remember(api) { mutableStateOf(0) }
    LaunchedEffect(api, reload) {
        while (true) {
            AppForeground.await()
            try {
                status = api.historyStatus()
                onError(null)
            } catch (e: Exception) {
                e.rethrowCancellation()
                onError(e.message)
            }
            delay(30_000)
        }
    }
    LaunchedEffect(api) {
        api.client.events.collect { if (it.type() == "directory.changed" || it.type() == "account.changed") reload++ }
    }
    return status to { s: HistoryStatus -> status = s }
}

/** The Graph history row on People & contacts, with the pass's one-line summary. */
@Composable
internal fun GraphHistoryLinkRow(api: Api, nav: SettingsNav) {
    val (status, _) = rememberHistoryStatus(api)
    SettingsLinkRow("graph-history", nav, status?.let { historySummaryLine(it) } ?: GRAPH_HISTORY_NOTE)
}

/** Settings › People & contacts › Graph history: the switch, Pause or Resume, and a row per source. */
@Composable
fun GraphHistoryPage(api: Api) {
    var error by remember { mutableStateOf<String?>(null) }
    val (status, setStatus) = rememberHistoryStatus(api) { error = it }
    val scope = rememberCoroutineScope()
    val accounts = LocalAccounts.current
    fun set(enabled: Boolean? = null, paused: Boolean? = null) {
        scope.launch {
            try { setStatus(api.setHistory(enabled, paused)); error = null } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
        }
    }
    val st = status
    SettingsSwitchRow(GRAPH_HISTORY_SWITCH, st?.let { historySummaryLine(it) } ?: GRAPH_HISTORY_NOTE,
        st?.enabled == true, enabled = st != null) { want -> set(enabled = want) }
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
        if (st == null) {
            Text("Reading the graph history…", style = MaterialTheme.typography.bodySmall)
            return@Column
        }
        if (st.enabled) {
            OutlinedButton(onClick = { set(paused = !st.paused) }) { Text(if (st.paused) "Resume" else "Pause") }
        }
        Text(GRAPH_HISTORY_NOTE + ". It runs while the phone is charging or not in use, on Wi-Fi.",
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        if (st.sources.isEmpty()) {
            Text("No account has history to read.", style = MaterialTheme.typography.bodySmall)
        }
        for (s in st.sources) {
            Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth()) {
                NetworkIcon(s.network, 18)
                Column(Modifier.weight(1f).padding(start = 10.dp)) {
                    val name = s.name.ifBlank { networkLabel(s.network) }
                    Text(accountLabel(accounts, s.accountId)?.let { "$name · $it" } ?: name, style = MaterialTheme.typography.bodyMedium)
                    Text(historyRowLine(s, st.hold), style = MaterialTheme.typography.bodySmall, maxLines = 3,
                        color = if (s.state == "error") MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
        }
    }
}
