package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonObject

// The feedback sheet (login-and-health.md "Feedback").

/** Opens and closes the one feedback sheet, from a shake, Diagnostics or the Mac menu bar. */
object FeedbackHost {
    /** Non-null while the sheet is open; holds the screenshot taken just before, if any. */
    var request by mutableStateOf<FeedbackRequest?>(null)
        private set

    val isOpen: Boolean get() = request != null

    fun open(screenshotPng: ByteArray? = null) {
        if (request == null) request = FeedbackRequest(screenshotPng)
    }

    fun close() {
        request = null
    }
}

class FeedbackRequest(val screenshotPng: ByteArray?)

/** Settings → Developer → Shake to send feedback; on unless saved as "0". */
internal const val FEEDBACK_SHAKE_PREF = "feedback.shake"

internal fun shakeEnabled(prefs: Map<String, String>): Boolean = prefs[FEEDBACK_SHAKE_PREF] != "0"

/** Settings → Developer → Shake sensitivity; Normal unless saved otherwise. */
internal const val FEEDBACK_SHAKE_SENSITIVITY_PREF = "feedback.shake_sensitivity"

/** The shake setting, read once at start and changed from Settings → Developer. */
internal object FeedbackSettings {
    var shake by mutableStateOf(true)
        private set
    var saving by mutableStateOf(false)
        private set
    var sensitivity by mutableStateOf(ShakeSensitivity.Normal)
        private set

    suspend fun load(api: Api) {
        try {
            val prefs = api.prefs()
            shake = shakeEnabled(prefs)
            sensitivity = ShakeSensitivity.of(prefs[FEEDBACK_SHAKE_SENSITIVITY_PREF])
        } catch (e: Exception) {
            e.rethrowCancellation()
        }
    }

    suspend fun setSensitivity(api: Api, value: ShakeSensitivity) {
        if (saving) return
        saving = true
        try {
            api.setPref(key = FEEDBACK_SHAKE_SENSITIVITY_PREF, value = value.key)
            sensitivity = value
        } catch (e: Exception) {
            e.rethrowCancellation()
        } finally {
            saving = false
        }
    }

    suspend fun set(api: Api, on: Boolean) {
        if (saving) return
        saving = true
        try {
            api.setPref(key = FEEDBACK_SHAKE_PREF, value = if (on) "1" else "0")
            shake = on
        } catch (e: Exception) {
            e.rethrowCancellation()
        } finally {
            saving = false
        }
    }
}

/** Counts videos playing now, so a shake while one plays is ignored. */
object VideoPlayback {
    private var playing by mutableStateOf(0)
    val active: Boolean get() = playing > 0
    fun started() { playing++ }
    fun stopped() { if (playing > 0) playing-- }
}

/** Marks a video as playing while [playing] is true and this is in the composition. */
@Composable
internal fun TrackVideoPlayback(playing: Boolean) {
    androidx.compose.runtime.DisposableEffect(playing) {
        if (playing) VideoPlayback.started()
        onDispose { if (playing) VideoPlayback.stopped() }
    }
}

/** UTC ISO 8601 to the second, such as "2026-12-02T14:05:09Z". */
internal fun isoUtc(millis: Long): String {
    val secs = millis.floorDiv(1000L)
    val days = secs.floorDiv(86_400L)
    val rem = secs - days * 86_400L
    // Civil date from days since 1970-01-01 (Howard Hinnant's algorithm).
    val z = days + 719_468
    val era = z.floorDiv(146_097L)
    val doe = z - era * 146_097
    val yoe = (doe - doe / 1460 + doe / 36_524 - doe / 146_096) / 365
    val doy = doe - (365 * yoe + yoe / 4 - yoe / 100)
    val mp = (5 * doy + 2) / 153
    val d = doy - (153 * mp + 2) / 5 + 1
    val m = if (mp < 10) mp + 3 else mp - 9
    val y = yoe + era * 400 + if (m <= 2) 1 else 0
    fun two(n: Long) = n.toString().padStart(2, '0')
    return "${y.toString().padStart(4, '0')}-${two(m)}-${two(d)}T${two(rem / 3600)}:${two(rem % 3600 / 60)}:${two(rem % 60)}Z"
}

/** Lines of the core log for the report: the raw JSON entries, newest last. */
private suspend fun gatherCoreLog(api: Api): List<String> = try {
    api.logsTail("", warningsOnly = false, limit = 2000).entries.map { e -> e.raw?.toString() ?: e.asLine() }
} catch (e: Exception) {
    e.rethrowCancellation()
    listOf("(the core log could not be read: ${e::class.simpleName})")
}

/**
 * The feedback sheet, shown while [FeedbackHost] has a request. [diagnostics] reads the performance
 * and battery snapshot, when that is available.
 */
@Composable
fun FeedbackSheetHost(api: Api, buildId: String?, diagnostics: (suspend () -> JsonObject?)? = null) {
    val request = FeedbackHost.request ?: return
    androidx.compose.runtime.key(request) {
        Dialog(onDismissRequest = { FeedbackHost.close() }, properties = DialogProperties(usePlatformDefaultWidth = false)) {
            Surface(Modifier.fillMaxSize()) {
                FeedbackSheet(api, request, buildId, diagnostics)
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun FeedbackSheet(api: Api, request: FeedbackRequest, buildId: String?, diagnostics: (suspend () -> JsonObject?)?) {
    val build = rememberAppBuildInfo()
    val send = rememberFeedbackSender(api)
    val scope = rememberCoroutineScope()
    var description by remember { mutableStateOf("") }
    var choices by remember { mutableStateOf(FeedbackChoices(screenshot = request.screenshotPng != null)) }
    var inputs by remember { mutableStateOf<FeedbackInputs?>(null) }
    var files by remember { mutableStateOf<List<FeedbackFile>>(emptyList()) }
    var previewing by remember { mutableStateOf<FeedbackFile?>(null) }
    var sending by remember { mutableStateOf(false) }
    var status by remember { mutableStateOf<String?>(null) }
    val screenshot: ImageBitmap? = remember(request) { request.screenshotPng?.let { decodeImage(it) } }

    LaunchedEffect(request) {
        val accounts = try { api.accounts() } catch (e: Exception) { e.rethrowCancellation(); emptyList() }
        val snapshot = diagnostics?.let { read ->
            try { read() } catch (e: Exception) { e.rethrowCancellation(); null }
        }
        val appLog = try { readAppLog(2000) } catch (e: Exception) {
            e.rethrowCancellation(); listOf("(the app log could not be read: ${e::class.simpleName})")
        }
        inputs = FeedbackInputs(
            description = "", build = build, buildId = buildId, platform = feedbackPlatform,
            device = feedbackDeviceInfo(), coreLog = gatherCoreLog(api), appLog = appLog,
            diagnostics = snapshot, accounts = accounts, screenshotPng = request.screenshotPng,
            createdAt = isoUtc(nowMillis()),
        )
    }
    LaunchedEffect(inputs, choices, description) {
        val base = inputs ?: return@LaunchedEffect
        delay(250) // typing settles before the logs are redacted again
        files = withContext(Dispatchers.Default) { feedbackFiles(base.copy(description = description), choices) }
    }

    Scaffold(topBar = {
        TopAppBar(
            title = { Text("Send feedback") },
            navigationIcon = { BackIconButton { FeedbackHost.close() } },
            actions = {
                TextButton(enabled = inputs != null && !sending, onClick = {
                    val base = inputs ?: return@TextButton
                    sending = true
                    status = null
                    scope.launch {
                        try {
                            val (zip, name) = withContext(Dispatchers.Default) {
                                val all = feedbackFiles(base.copy(description = description), choices)
                                zipFeedbackFiles(all) to feedbackZipName(base.createdAt)
                            }
                            when (val result = send(zip, name, feedbackEmailBody(build))) {
                                FeedbackHandoff.Composer -> FeedbackHost.close()
                                is FeedbackHandoff.Saved -> status = "No email composer opened. The report was saved to ${result.location}. " +
                                    "Attach it to an email to $FEEDBACK_ADDRESS."
                                is FeedbackHandoff.Failed -> status = result.message
                            }
                        } catch (e: Exception) {
                            e.rethrowCancellation()
                            status = "The report could not be prepared."
                        } finally {
                            sending = false
                        }
                    }
                }) { Text(if (sending) "Preparing…" else "Send") }
            },
        )
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = 16.dp)) {
            Text(
                "Opens your email app with a report for $FEEDBACK_ADDRESS. You review and send it; mux never sends it.",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
            Spacer(Modifier.size(8.dp))
            OutlinedTextField(
                value = description, onValueChange = { description = it },
                modifier = Modifier.fillMaxWidth().heightIn(min = 120.dp),
                label = { Text("What happened?") },
            )
            status?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(vertical = 8.dp)) }
            Spacer(Modifier.size(8.dp))
            if (screenshot != null) {
                ChoiceRow("Screenshot", "The screen just before this opened", choices.screenshot) { choices = choices.copy(screenshot = it) }
                if (choices.screenshot) {
                    Image(screenshot, contentDescription = "Screenshot to attach", modifier = Modifier.heightIn(max = 220.dp).padding(vertical = 4.dp))
                }
            }
            ChoiceRow("Recent logs", "Newest core, bridge and app log lines", choices.logs) { choices = choices.copy(logs = it) }
            ChoiceRow(
                "Diagnostics snapshot",
                if (diagnostics == null || (inputs != null && inputs?.diagnostics == null)) "Diagnostics snapshot unavailable"
                else "Performance and battery counters",
                choices.diagnostics && diagnostics != null,
                enabled = diagnostics != null,
            ) { choices = choices.copy(diagnostics = it) }
            ChoiceRow("App version", build.line + (buildId?.let { ", build ID $it" } ?: ""), true, enabled = false) {}
            ChoiceRow("Device and OS", "Maker, model and OS version", choices.device) { choices = choices.copy(device = it) }
            ChoiceRow("Network and account health", "Account counts and reason codes per network", choices.health) { choices = choices.copy(health = it) }
            ChoiceRow(
                "Include phone numbers, emails and message text",
                "Off: they are masked in the logs and your text. Secrets are always masked.",
                choices.includePersonal,
            ) { choices = choices.copy(includePersonal = it) }
            HorizontalDivider(Modifier.padding(vertical = 8.dp))
            Text("Preview", style = MaterialTheme.typography.titleSmall)
            if (inputs == null) Text("Gathering…", style = MaterialTheme.typography.bodySmall)
            val total = files.sumOf { it.size }
            if (files.isNotEmpty()) {
                Text("${files.size} files, ${feedbackSizeLabel(total)} before compression. Tap a file to see exactly what is attached.",
                    style = MaterialTheme.typography.bodySmall)
            }
            for (file in files) {
                Row(
                    Modifier.fillMaxWidth().clickable(enabled = file.text != null) { previewing = file }.padding(vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(file.name, fontFamily = FontFamily.Monospace, modifier = Modifier.weight(1f))
                    Text(feedbackSizeLabel(file.size), style = MaterialTheme.typography.bodySmall)
                }
            }
            Spacer(Modifier.size(24.dp))
        }
    }

    previewing?.let { file -> FeedbackFilePreview(file) { previewing = null } }
}

@Composable
private fun ChoiceRow(title: String, summary: String, checked: Boolean, enabled: Boolean = true, onChange: (Boolean) -> Unit) {
    Row(
        Modifier.fillMaxWidth().clickable(enabled = enabled) { onChange(!checked) }.padding(vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Column(Modifier.weight(1f)) {
            Text(title, style = MaterialTheme.typography.bodyLarge)
            Text(summary, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Spacer(Modifier.width(8.dp))
        Switch(checked = checked, enabled = enabled, onCheckedChange = onChange)
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun FeedbackFilePreview(file: FeedbackFile, onClose: () -> Unit) {
    val lines = remember(file) { file.text.orEmpty().lines() }
    Dialog(onDismissRequest = onClose, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize()) {
            Scaffold(topBar = {
                TopAppBar(title = { Text(file.name) }, navigationIcon = { BackIconButton(onClose) })
            }) { padding ->
                SelectionContainer(Modifier.padding(padding)) {
                    LazyColumn(Modifier.fillMaxSize().padding(horizontal = 8.dp)) {
                        items(lines) { line -> Text(line, fontFamily = FontFamily.Monospace, fontSize = 11.sp) }
                    }
                }
            }
        }
    }
}
