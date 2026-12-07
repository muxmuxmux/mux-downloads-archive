package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// The diagnostic log (login-and-health.md "Diagnostic log"), over the core's logs.tail / logs.set_debug.

@Serializable
data class LogEntry(
    val time: String = "",
    val level: String = "",
    val network: String = "",
    val message: String = "",
    val error: String = "",
    val raw: JsonElement? = null,
)

@Serializable
data class LogTail(val entries: List<LogEntry> = emptyList(), val debug: Boolean = false)

/** Reads the newest log entries; [network] is a bridge id, "core", or empty for all. */
suspend fun Api.logsTail(network: String, warningsOnly: Boolean, limit: Int = 500): LogTail =
    client.request("logs.tail", buildJsonObject {
        if (network.isNotEmpty()) put("network", network)
        if (warningsOnly) put("min_level", "warn")
        put("limit", limit)
    })

suspend fun Api.logsSetDebug(on: Boolean) {
    client.call("logs.set_debug", buildJsonObject { put("on", on) })
}

/** The Logs screen's filter for the app process's own log (login-and-health.md "Diagnostic log"). */
internal const val APP_LOG_FILTER = "app"

private val logcatLine = Regex("""^(\d\d-\d\d \d\d:\d\d:\d\d\.\d+)\s+\d+\s+\d+\s+([VDIWEFA])\s+([^:]*?)\s*:\s?(.*)$""")

/**
 * One line of the app log as an entry: Android logcat "threadtime" lines are split into time, level,
 * tag and text; any other line (the Mac console) is kept whole at info level.
 */
internal fun appLogEntry(line: String): LogEntry {
    val m = logcatLine.find(line)
    if (m == null) {
        val time = line.substringBefore(' ').takeIf { it.length >= 19 && it[4] == '-' && 'T' in it } ?: ""
        val rest = if (time.isEmpty()) line else line.substringAfter(' ')
        val level = if (rest.startsWith("err ")) "warn" else "info"
        return LogEntry(time = time, level = level, network = APP_LOG_FILTER, message = rest.removePrefix("out ").removePrefix("err "))
    }
    val (time, letter, tag, text) = m.destructured
    val level = when (letter) {
        "V" -> "trace"; "D" -> "debug"; "I" -> "info"; "W" -> "warn"; "E" -> "error"; else -> "fatal"
    }
    return LogEntry(time = "T" + time.substringAfter(' '), level = level, network = APP_LOG_FILTER, message = "$tag: $text")
}

/** The entries the search keeps: message, error or bridge containing [query], ignoring case. */
internal fun filterLogEntries(entries: List<LogEntry>, query: String): List<LogEntry> {
    val q = query.trim()
    if (q.isEmpty()) return entries
    return entries.filter { e ->
        e.message.contains(q, ignoreCase = true) || e.error.contains(q, ignoreCase = true) ||
            e.network.contains(q, ignoreCase = true)
    }
}

private fun levelRank(level: String) = when (level) {
    "trace" -> 0; "debug" -> 1; "info" -> 2; "warn" -> 3; "error" -> 4; else -> 5
}

/** One entry as a copyable text line. */
fun LogEntry.asLine(): String = buildString {
    append(time).append(' ').append(level.uppercase())
    append(" [").append(network.ifBlank { "core" }).append("] ")
    append(message)
    if (error.isNotBlank()) append(": ").append(error)
}

private fun shortTime(time: String): String {
    // zerolog writes RFC 3339; the screen shows the wall-clock part.
    val t = time.substringAfter('T', time)
    return t.take(8)
}

private fun levelColor(level: String): Color = when (level) {
    "error", "fatal", "panic" -> Color(0xFFD03A2F)
    "warn" -> Color(0xFFE0A100)
    "debug", "trace" -> Color(0xFF888888)
    else -> Color(0xFF2E9E5B)
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun LogsScreen(api: Api, onBack: () -> Unit, initialFilter: String = "") {
    var networks by remember { mutableStateOf<List<String>>(emptyList()) }
    var filter by remember { mutableStateOf(initialFilter) } // "" all, "core", or a bridge id
    var warningsOnly by remember { mutableStateOf(false) }
    var autoRefresh by remember { mutableStateOf(true) }
    var debug by remember { mutableStateOf(false) }
    var entries by remember { mutableStateOf<List<LogEntry>>(emptyList()) }
    var error by remember { mutableStateOf<String?>(null) }
    var selected by remember { mutableStateOf<LogEntry?>(null) }
    var reload by remember { mutableIntStateOf(0) }
    var copied by remember { mutableStateOf(false) }
    var query by remember { mutableStateOf("") }
    var shareStatus by remember { mutableStateOf<String?>(null) }
    val shareLogs = rememberLogSharer()
    val clipboard = LocalClipboardManager.current
    val scope = rememberCoroutineScope()

    LaunchedEffect(api) {
        networks = runCatching { api.networks().map { it.id } }.getOrDefault(emptyList())
    }
    LaunchedEffect(filter, warningsOnly, autoRefresh, reload) {
        while (true) {
            AppForeground.await()
            try {
                if (filter == APP_LOG_FILTER) {
                    entries = readAppLog(1000).map(::appLogEntry).filter { !warningsOnly || levelRank(it.level) >= 3 }
                } else {
                    val tail = api.logsTail(filter, warningsOnly)
                    entries = tail.entries
                    debug = tail.debug
                }
                error = null
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message
            }
            if (!autoRefresh) break
            delay(2000)
        }
    }
    LaunchedEffect(copied) {
        if (copied) {
            delay(1500); copied = false
        }
    }

    Scaffold(topBar = {
        TopAppBar(
            title = { Text("Logs") },
            navigationIcon = { BackIconButton(onBack) },
            actions = {
                TextButton(onClick = {
                    clipboard.setText(AnnotatedString(filterLogEntries(entries, query).joinToString("\n") { it.asLine() }))
                    copied = true
                }) { Text(if (copied) "Copied" else "Copy") }
                TextButton(onClick = {
                    scope.launch {
                        val text = filterLogEntries(entries, query).joinToString("\n", postfix = "\n") { it.asLine() }
                        shareStatus = when (val r = shareLogs(text, "mux-logs-${isoUtc(nowMillis()).filter { it.isDigit() }}.txt")) {
                            FeedbackHandoff.Composer -> null
                            is FeedbackHandoff.Saved -> "Saved to ${r.location}"
                            is FeedbackHandoff.Failed -> r.message
                        }
                    }
                }) { Text("Share") }
            },
        )
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize()) {
            Row(
                Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                FilterChip(selected = filter == "", onClick = { filter = "" }, label = { Text("All") })
                FilterChip(selected = filter == "core", onClick = { filter = "core" }, label = { Text("Core") })
                FilterChip(selected = filter == APP_LOG_FILTER, onClick = { filter = APP_LOG_FILTER }, label = { Text("App") })
                for (n in networks) {
                    FilterChip(selected = filter == n, onClick = { filter = n }, label = { Text(networkLabel(n)) })
                }
            }
            Row(
                Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                FilterChip(selected = warningsOnly, onClick = { warningsOnly = !warningsOnly }, label = { Text("Warnings+") })
                Spacer(Modifier.width(4.dp))
                Text("Debug", style = MaterialTheme.typography.bodyMedium)
                Switch(checked = debug, onCheckedChange = { on ->
                    scope.launch {
                        try {
                            api.logsSetDebug(on); debug = on; reload++
                        } catch (e: Exception) {
                            error = e.message
                        }
                    }
                })
                Spacer(Modifier.width(4.dp))
                Text("Auto-refresh", style = MaterialTheme.typography.bodyMedium)
                Switch(checked = autoRefresh, onCheckedChange = { autoRefresh = it })
                if (!autoRefresh) TextButton(onClick = { reload++ }) { Text("Refresh") }
            }
            OutlinedTextField(
                value = query, onValueChange = { query = it }, singleLine = true,
                placeholder = { Text("Search logs") },
                modifier = Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 4.dp),
            )
            shareStatus?.let { Text(it, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(horizontal = 12.dp)) }
            if (debug) {
                Text(
                    "Debug detail is on until the app restarts.",
                    style = MaterialTheme.typography.bodySmall,
                    modifier = Modifier.padding(horizontal = 12.dp),
                )
            }
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(12.dp)) }
            HorizontalDivider(Modifier.padding(top = 4.dp))
            // Newest first, so a fresh problem is at the top.
            val shown = remember(entries, query) { filterLogEntries(entries, query).asReversed() }
            if (shown.isEmpty() && error == null) {
                Text(if (query.isBlank()) "No entries." else "No entries match.", modifier = Modifier.padding(12.dp))
            }
            LazyColumn(Modifier.fillMaxSize()) {
                items(shown) { e ->
                    LogRow(e) { selected = e }
                    HorizontalDivider()
                }
            }
        }
    }

    selected?.let { e ->
        AlertDialog(
            onDismissRequest = { selected = null },
            confirmButton = { TextButton(onClick = { selected = null }) { Text("Close") } },
            dismissButton = {
                TextButton(onClick = { clipboard.setText(AnnotatedString(fieldsText(e))) }) { Text("Copy") }
            },
            title = { Text(e.message.ifBlank { "(no message)" }, maxLines = 3, overflow = TextOverflow.Ellipsis) },
            text = {
                SelectionContainer {
                    Column(Modifier.heightIn(max = 480.dp).verticalScroll(rememberScrollState())) {
                        Text(fieldsText(e), fontFamily = FontFamily.Monospace, fontSize = 12.sp)
                    }
                }
            },
        )
    }
}

@Composable
private fun LogRow(e: LogEntry, onClick: () -> Unit) {
    Column(Modifier.fillMaxWidth().clickable(onClick = onClick).padding(horizontal = 12.dp, vertical = 6.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(shortTime(e.time), fontFamily = FontFamily.Monospace, fontSize = 12.sp)
            Spacer(Modifier.width(6.dp))
            Text(e.level.uppercase(), color = levelColor(e.level), fontWeight = FontWeight.SemiBold, fontSize = 12.sp)
            Spacer(Modifier.width(6.dp))
            Text(
                when (e.network) { "" -> "Core"; APP_LOG_FILTER -> "App"; else -> networkLabel(e.network) },
                color = if (e.network.isBlank() || e.network == APP_LOG_FILTER) MaterialTheme.colorScheme.onSurfaceVariant else networkColor(e.network),
                fontSize = 12.sp,
            )
        }
        Text(e.message, style = MaterialTheme.typography.bodyMedium, maxLines = 3, overflow = TextOverflow.Ellipsis)
        if (e.error.isNotBlank()) {
            Text(e.error, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error,
                maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
    }
}

/** Every field of the entry, one "key: value" per line, in the order the core wrote them. */
private fun fieldsText(e: LogEntry): String {
    val obj = e.raw as? JsonObject ?: return e.asLine()
    return obj.entries.joinToString("\n") { (k, v) ->
        k + ": " + ((v as? JsonPrimitive)?.takeIf { it.isString }?.content ?: v.toString())
    }
}
