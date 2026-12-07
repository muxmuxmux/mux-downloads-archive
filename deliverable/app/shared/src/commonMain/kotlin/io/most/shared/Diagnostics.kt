package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Card
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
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
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.concurrent.Volatile

// The on-device health recorder (diagnostics.md): the core's diagnostics.snapshot, the issues the
// platform reports, and Settings → Developer → Diagnostics.

@Serializable
data class DiagnosticIssue(
    val ts: Long = 0,
    val kind: String = "",
    val source: String = "",
    val detail: String = "",
    @SerialName("duration_ms") val durationMs: Long = 0,
    val count: Int = 0,
)

@Serializable
data class DiagnosticMethod(
    val method: String = "",
    val calls: Int = 0,
    val slow: Int = 0,
    @SerialName("max_ms") val maxMs: Long = 0,
    @SerialName("total_ms") val totalMs: Long = 0,
)

@Serializable
data class DiagnosticEvent(val type: String = "", val count: Int = 0)

@Serializable
data class DiagnosticDrain(
    @SerialName("end_ts") val endTs: Long = 0,
    val minutes: Int = 0,
    @SerialName("used_pct") val usedPct: Int = 0,
    @SerialName("pct_per_hour") val pctPerHour: Double = 0.0,
    @SerialName("screen_on") val screenOn: Boolean = false,
)

@Serializable
data class DiagnosticSummary(
    @SerialName("since_ts") val sinceTs: Long = 0,
    val methods: List<DiagnosticMethod> = emptyList(),
    val events: List<DiagnosticEvent> = emptyList(),
    val reconnects: Map<String, Int> = emptyMap(),
    /** Bytes large downloads fetched since the core started, by source ("google_photos"). */
    val transfers: Map<String, Long> = emptyMap(),
    @SerialName("issue_counts") val issueCounts: Map<String, Int> = emptyMap(),
    @SerialName("drain_screen_off") val drainScreenOff: DiagnosticDrain? = null,
    @SerialName("drain_screen_on") val drainScreenOn: DiagnosticDrain? = null,
    @SerialName("wakes_last_hour") val wakesLastHour: Int = 0,
    @SerialName("wakes_last_day") val wakesLastDay: Int = 0,
    @SerialName("wakes_since_ts") val wakesSinceTs: Long = 0,
)

/** The answer of diagnostics.snapshot: the health summary and the recent issues, newest first. */
@Serializable
data class DiagnosticsSnapshot(
    val summary: DiagnosticSummary = DiagnosticSummary(),
    val issues: List<DiagnosticIssue> = emptyList(),
)

/** The kinds the platform may record (diagnostics.md "What is recorded"). */
object DiagnosticKind {
    const val Startup = "startup"
    const val Frames = "frames"
    const val Crash = "crash"
    const val Exit = "exit"
}

suspend fun Api.diagnosticsSnapshot(limit: Int = 100): DiagnosticsSnapshot =
    client.request("diagnostics.snapshot", buildJsonObject { put("limit", limit) })

/** Records one issue the platform saw. It never carries message text, names, addresses or IDs. */
suspend fun Api.recordDiagnostic(kind: String, source: String = "", detail: String = "", durationMs: Long = 0, count: Int = 0, ts: Long = 0) {
    client.call("diagnostics.record", buildJsonObject {
        put("kind", kind); put("source", source); put("detail", detail)
        put("duration_ms", durationMs); put("count", count); if (ts > 0) put("ts", ts)
    })
}

suspend fun Api.clearDiagnostics() {
    client.call("diagnostics.clear")
}

private val kindLabels = mapOf(
    "slow_call" to "Slow call", "event_burst" to "Event burst", "reconnect" to "Reconnect",
    "battery_drain" to "Battery drain", "startup" to "Startup", "frames" to "Slow frames",
    "crash" to "Crash", "exit" to "App exit",
)

fun diagnosticKindLabel(kind: String): String = kindLabels[kind] ?: kind

/** One issue as a line: its kind, source, duration, count and detail. */
fun diagnosticIssueLine(i: DiagnosticIssue): String = buildString {
    append(diagnosticKindLabel(i.kind))
    if (i.source.isNotBlank()) append(" · ").append(i.source)
    if (i.durationMs > 0) append(" · ").append(i.durationMs).append(" ms")
    if (i.count > 0) append(" · ×").append(i.count)
    if (i.detail.isNotBlank()) append(" · ").append(i.detail)
}

fun diagnosticDrainLine(d: DiagnosticDrain?): String =
    if (d == null) "not measured yet" else "${d.pctPerHour} % per hour (${d.usedPct} % over ${d.minutes} min)"

/** The health summary's lines, shared by the page and the report. */
fun diagnosticSummaryLines(s: DiagnosticSummary): List<String> = buildList {
    add("Wake-ups: ${s.wakesLastHour} in the last hour, ${s.wakesLastDay} in the last 24 hours")
    add("Battery, screen off: ${diagnosticDrainLine(s.drainScreenOff)}")
    add("Battery, screen on: ${diagnosticDrainLine(s.drainScreenOn)}")
    add("Reconnects: " + if (s.reconnects.isEmpty()) "none" else s.reconnects.entries.sortedByDescending { it.value }
        .joinToString { "${networkLabel(it.key)} ${it.value}" })
    if (s.transfers.isNotEmpty()) add("Downloads: " + s.transfers.entries.sortedByDescending { it.value }
        .joinToString { "${transferSourceLabel(it.key)} ${formatBytes(it.value)}" })
    val slow = s.methods.filter { it.slow > 0 }
    add("Slow calls: " + if (slow.isEmpty()) "none" else slow.joinToString { "${it.method} ${it.slow}× (max ${it.maxMs} ms)" })
}

/**
 * The diagnostics as plain text, for Copy report and for another feature's report (such as a feedback
 * report) to attach. [now] is in epoch milliseconds and [isoTime] formats a timestamp.
 */
fun diagnosticsReportText(snapshot: DiagnosticsSnapshot, now: Long, isoTime: (Long) -> String = { it.toString() }): String = buildString {
    appendLine("mux diagnostics, ${isoTime(now)}")
    if (snapshot.summary.sinceTs > 0) appendLine("Core running since ${isoTime(snapshot.summary.sinceTs)}")
    diagnosticSummaryLines(snapshot.summary).forEach { appendLine(it) }
    appendLine()
    appendLine("Recent issues (${snapshot.issues.size}):")
    if (snapshot.issues.isEmpty()) appendLine("none")
    snapshot.issues.forEach { appendLine("${isoTime(it.ts)}  ${diagnosticIssueLine(it)}") }
}

/** Settings → Developer → Performance & battery (diagnostics.md): the health summary and recent issues. */
@Composable
fun DiagnosticsPage(api: Api) {
    var snapshot by remember { mutableStateOf<DiagnosticsSnapshot?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var confirmClear by remember { mutableStateOf(false) }
    var reload by remember { mutableStateOf(0) }
    val scope = rememberCoroutineScope()
    val clipboard = LocalClipboardManager.current
    LaunchedEffect(api, reload) {
        while (true) {
            AppForeground.await()
            try {
                snapshot = api.diagnosticsSnapshot()
                error = null
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message
            }
            delay(10_000)
        }
    }
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
        val snap = snapshot
        if (snap == null) {
            Text("Reading diagnostics…", style = MaterialTheme.typography.bodySmall)
            return@Column
        }
        Text("Kept on this device only. Nothing is uploaded.", style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant)
        Text("Health", style = MaterialTheme.typography.titleSmall, color = MaterialTheme.colorScheme.primary)
        Card(Modifier.fillMaxWidth()) {
            Column(Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                if (snap.summary.sinceTs > 0) Text("Core running since ${friendlyTime(snap.summary.sinceTs)}", fontWeight = FontWeight.Medium)
                diagnosticSummaryLines(snap.summary).forEach { Text(it, style = MaterialTheme.typography.bodySmall) }
            }
        }
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            OutlinedButton(onClick = {
                clipboard.setText(AnnotatedString(diagnosticsReportText(snap, nowMillis()) { friendlyTime(it) }))
            }) { Text("Copy report") }
            OutlinedButton(onClick = { confirmClear = true }, enabled = snap.issues.isNotEmpty()) { Text("Clear") }
        }
        Text("Recent issues", style = MaterialTheme.typography.titleSmall, color = MaterialTheme.colorScheme.primary)
        if (snap.issues.isEmpty()) Text("No issues recorded.", style = MaterialTheme.typography.bodySmall)
        for (issue in snap.issues) {
            Column {
                Text(diagnosticKindLabel(issue.kind) + if (issue.source.isNotBlank()) " · ${issue.source}" else "",
                    fontWeight = FontWeight.Medium)
                Text("${friendlyTime(issue.ts)} · ${diagnosticIssueLine(issue)}", style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
    }
    if (confirmClear) AlertDialog(
        onDismissRequest = { confirmClear = false },
        title = { Text("Clear diagnostics?") },
        text = { Text("Removes the recorded issues from this device. The counters keep counting.") },
        confirmButton = {
            TextButton(onClick = {
                confirmClear = false
                scope.launch {
                    try { api.clearDiagnostics(); reload++ } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
                }
            }) { Text("Clear") }
        },
        dismissButton = { TextButton(onClick = { confirmClear = false }) { Text("Cancel") } },
    )
}

/**
 * The screen on top, by its kind only ("Hub", "Channel", "SettingsPage"), never its parameters, so a
 * platform's slow-frame report can say where the frames were slow.
 */
object DiagnosticsScreen {
    @Volatile
    var current: String = ""
        internal set

    internal fun shown(screen: Screen) {
        current = screen::class.simpleName.orEmpty()
    }
}

private fun transferSourceLabel(source: String): String = when (source) {
    "google_photos" -> "Google Photos"
    else -> source
}

/** Bytes as "512 B", "3.4 MB" or "1.2 GB" (decimal units). */
fun formatBytes(bytes: Long): String {
    if (bytes < 1000) return "$bytes B"
    val units = listOf("kB", "MB", "GB", "TB")
    var v = bytes / 1000.0
    var i = 0
    while (v >= 1000 && i < units.lastIndex) { v /= 1000; i++ }
    val tenths = kotlin.math.round(v * 10).toLong()
    return "${tenths / 10}.${tenths % 10} ${units[i]}"
}
