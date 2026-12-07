package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put

// LocalSend, opt-in file sharing with devices on the same Wi-Fi (localsend.md). The core runs the
// protocol; these screens turn it on, ask before anything is received, and send only what the user
// picked, to the device the user picked.

/** LocalSend's state (localsend.status and the localsend.state event). */
@Serializable
data class LocalSendStatus(
    val enabled: Boolean = false,
    val mode: String = "open",
    val alias: String = "",
    val fingerprint: String = "",
    val account_id: String = "",
    val port: Int = 0,
    val nearby: Int = 0,
    val running: Boolean = false,
    val scanning: Boolean = false,
    /** Discovery has its Wi-Fi link; Android resends the link while a running core says false. */
    val link: Boolean = true,
)

/** A device nearby. */
@Serializable
data class LocalSendDevice(val fingerprint: String = "", val alias: String = "", val model: String = "", val type: String = "")

@Serializable
data class LocalSendOfferFile(val name: String = "", val size: Long = 0, val mime: String = "", val preview: String = "")

/** An incoming transfer waiting for Accept or Decline. */
@Serializable
data class LocalSendOffer(
    val id: String = "",
    val conversation_id: Long = 0,
    val device: LocalSendDevice = LocalSendDevice(),
    val verified: Boolean = false,
    val text: Boolean = false,
    val size: Long = 0,
    val files: List<LocalSendOfferFile> = emptyList(),
)

/** One of the user's sends. */
@Serializable
data class LocalSendTransfer(
    val id: String = "",
    val conversation_id: Long = 0,
    val fingerprint: String = "",
    val alias: String = "",
    val files: Int = 0,
    val sent: Int = 0,
    val state: String = "",
    val wrong_pin: Boolean = false,
    val pin_generation: Int = 0,
    val error: String = "",
) {
    val active: Boolean get() = state == "queued" || state == "waiting" || state == "receiver_busy" || state == "pin_required" || state == "sending"
}

/** What another app shared to most: files copied into the app's cache, and text. */
data class SharedPayload(val files: List<PickedFile> = emptyList(), val text: String = "")

/** The platform's side of LocalSend. Android sets it at start; elsewhere LocalSend is not offered yet. */
object LocalSendHook {
    /** Whether this platform runs LocalSend (Android first; macOS later, localsend.md). */
    var available: Boolean = false
    /** What the share sheet handed to most, until the user sends or dismisses it. */
    val shared = MutableStateFlow<SharedPayload?>(null)
}

@Serializable private data class DevicesResult(val devices: List<LocalSendDevice> = emptyList())

suspend fun Api.localsendStatus(): LocalSendStatus = client.request("localsend.status")

suspend fun Api.localsendConfigure(enabled: Boolean? = null, mode: String? = null, alias: String? = null): LocalSendStatus =
    client.request("localsend.configure", buildJsonObject {
        enabled?.let { put("enabled", it) }
        mode?.let { put("mode", it) }
        alias?.let { put("alias", it) }
    })

suspend fun Api.localsendDevices(): List<LocalSendDevice> = client.request<DevicesResult>("localsend.devices").devices
suspend fun Api.localsendRefresh() { client.call("localsend.refresh") }
/** Sends to the device the user picked and confirmed (the share sheet). */
suspend fun Api.localsendSend(device: LocalSendDevice, payload: SharedPayload): LocalSendTransfer =
    client.request("localsend.send", buildJsonObject {
        put("fingerprint", device.fingerprint)
        put("picked_alias", device.alias.ifBlank { "Unnamed device" })
        put("files", buildJsonArray {
            for (f in payload.files) add(buildJsonObject { put("path", f.path); put("mime", f.mime); put("name", f.name) })
        })
        if (payload.text.isNotBlank()) put("text", payload.text)
    })

fun localsendStateOf(evt: JsonObject): LocalSendStatus? {
    if (evt.type() != "localsend.state") return null
    return runCatching { MostJson.decodeFromJsonElement<LocalSendStatus>(evt["state"] ?: return null) }.getOrNull()
}

fun localsendOfferOf(evt: JsonObject): LocalSendOffer? {
    if (evt.type() != "localsend.offer") return null
    return runCatching { MostJson.decodeFromJsonElement<LocalSendOffer>(evt["offer"] ?: return null) }.getOrNull()
}

/** The offer an offer_ended event closes, or null for any other event. */
fun localsendOfferEndedOf(evt: JsonObject): String? =
    if (evt.type() in setOf("localsend.offer_ended", "localsend.offer_answered")) runCatching { evt["offer_id"]?.jsonPrimitive?.content }.getOrNull() else null

fun localsendTransferOf(evt: JsonObject): LocalSendTransfer? {
    if (evt.type() != "localsend.transfer") return null
    return runCatching { MostJson.decodeFromJsonElement<LocalSendTransfer>(evt["transfer"] ?: return null) }.getOrNull()
}

/** "Visible to nearby devices as <alias>" while LocalSend runs (localsend.md "What the user sees"). */
fun localsendVisibility(s: LocalSendStatus): String = when {
    s.running -> "Visible to nearby devices as ${s.alias}"
    s.enabled && s.mode == "open" -> "On while the app is open, as ${s.alias}"
    else -> "Not visible to nearby devices"
}

/** The device fingerprint of a LocalSend thread's native ID ("<account>/dev/<fingerprint>"), or "". */
fun localsendDeviceOf(nativeId: String): String = nativeId.substringAfter("/dev/", "")

/** The incoming prompt's title (localsend.md "Receiving"). */
fun offerTitle(o: LocalSendOffer): String = "Accept files from ${o.device.alias.ifBlank { "a nearby device" }}?"

/** The offer's lines: each file with its size, or the text of a text message. */
fun offerLines(o: LocalSendOffer): List<String> =
    o.files.map { f -> if (o.text) f.preview else "${f.name} · ${byteSize(f.size)}" }

/** The share sheet's confirmation (localsend.md "Sending"). */
fun shareConfirmText(payload: SharedPayload, alias: String): String {
    val n = payload.files.size
    return when {
        n == 0 -> "Send this text to $alias?"
        n == 1 -> "Send 1 file to $alias?"
        else -> "Send $n files to $alias?"
    }
}

/** The header's line about a send in progress, or null when there is none to show. */
fun transferLine(t: LocalSendTransfer): String? = when (t.state) {
    "queued" -> "Queued for ${t.alias}"
    "waiting" -> "Waiting for ${t.alias} to accept…"
    "receiver_busy" -> "${t.alias} is busy. Will try again…"
    "pin_required" -> "${t.alias} asks for a PIN"
    "sending" -> "Sending to ${t.alias}: ${t.sent} of ${t.files}"
    else -> null
}

/** A size in B, KB, MB or GB, with one decimal from MB up. */
fun byteSize(n: Long): String = when {
    n < 1000 -> "$n B"
    n < 1_000_000 -> "${n / 1000} KB"
    n < 1_000_000_000 -> "${(n / 100_000) / 10.0} MB"
    else -> "${(n / 100_000_000) / 10.0} GB"
}

@Composable
private fun LocalSendNotes() {
    Text(
        "Receive files and text from phones and computers on the same Wi-Fi that run LocalSend, and send files " +
            "back. No account: mux creates a certificate just for LocalSend. Nothing is received until you tap Accept.",
        style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 6.dp),
    )
    Text(
        "Privacy: while LocalSend runs, every device on this Wi-Fi sees your name, the device type and a stable " +
            "fingerprint, and can offer you files. Transfers are encrypted, but who sends to whom is visible on the network.",
        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(top = 6.dp),
    )
}

private val localsendModes = listOf("open" to "Only while the app is open", "always" to "Always")

@Composable
private fun LocalSendModeChoice(mode: String, enabled: Boolean, onMode: (String) -> Unit) {
    for ((id, label) in localsendModes) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            RadioButton(selected = mode == id, enabled = enabled, onClick = { if (mode != id) onMode(id) })
            Text(label, style = MaterialTheme.typography.bodyMedium)
        }
    }
}

/** LocalSend's Add account step: what nearby devices see, the name and the mode, then Add. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun LocalSendSetupSheet(api: Api, onDismiss: () -> Unit, onAdded: () -> Unit) {
    var alias by remember { mutableStateOf("") }
    var mode by remember { mutableStateOf("open") }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api) {
        runCatching { api.localsendStatus() }.getOrNull()?.let { if (alias.isBlank()) alias = it.alias; mode = it.mode.ifBlank { "open" } }
    }
    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp).padding(bottom = 24.dp).verticalScroll(rememberScrollState())) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                NetworkIcon("localsend", 24)
                Spacer(Modifier.width(10.dp))
                Text("Add LocalSend (nearby sharing)", style = MaterialTheme.typography.titleMedium)
            }
            LocalSendNotes()
            Spacer(Modifier.height(12.dp))
            OutlinedTextField(alias, { alias = it.take(64) }, label = { Text("Name shown to nearby devices") }, singleLine = true,
                supportingText = { Text("Leave empty for a generated name. Up to 64 characters.") }, modifier = Modifier.fillMaxWidth())
            Text("Run", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 8.dp))
            LocalSendModeChoice(mode, enabled = !busy) { mode = it }
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
            Button(enabled = !busy && LocalSendHook.available, modifier = Modifier.padding(top = 8.dp), onClick = {
                busy = true
                scope.launch {
                    try {
                        api.localsendConfigure(enabled = true, mode = mode, alias = alias.trim().ifBlank { null })
                        onAdded()
                    } catch (e: Exception) {
                        e.rethrowCancellation(); error = e.message
                    }
                    busy = false
                }
            }) { Text(if (busy) "Adding…" else "Add") }
        }
    }
}

/** LocalSend's own settings, on its account's settings page (localsend.md "What the user sees"). */
@Composable
fun LocalSendSettingsSection(api: Api) {
    var st by remember { mutableStateOf<LocalSendStatus?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var alias by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api) {
        try {
            st = api.localsendStatus().also { alias = it.alias }
        } catch (e: Exception) {
            e.rethrowCancellation(); error = e.message
        }
        api.client.events.collect { evt -> localsendStateOf(evt)?.let { st = it; if (alias.isBlank()) alias = it.alias } }
    }
    fun run(block: suspend () -> LocalSendStatus) {
        busy = true
        scope.launch {
            try {
                st = block(); error = null
            } catch (e: Exception) {
                e.rethrowCancellation(); error = e.message
            }
            busy = false
        }
    }
    val s = st ?: LocalSendStatus()
    Column(Modifier.fillMaxWidth()) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                Text(if (s.enabled) "On" else "Off", fontWeight = FontWeight.Medium)
                Text(localsendVisibility(s), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                if (s.running) Text(if (s.nearby == 0) "No devices nearby" else "${s.nearby} nearby",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            Switch(checked = s.enabled, enabled = !busy && LocalSendHook.available, onCheckedChange = { on ->
                run { api.localsendConfigure(enabled = on) }
            })
        }
        if (s.running) TextButton(enabled = !busy && !s.scanning, onClick = {
            run { api.localsendRefresh(); api.localsendStatus() }
        }) { Text(if (s.scanning) "Scanning nearby Wi-Fi…" else "Scan again") }
        if (!LocalSendHook.available) Text("LocalSend is not available on this device yet.", style = MaterialTheme.typography.bodySmall,
            modifier = Modifier.padding(top = 6.dp))
        Text("Run", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 8.dp))
        LocalSendModeChoice(s.mode, enabled = !busy && st != null) { mode -> run { api.localsendConfigure(mode = mode) } }
        Row(verticalAlignment = Alignment.CenterVertically) {
            OutlinedTextField(alias, { alias = it.take(64) }, label = { Text("Name shown to nearby devices") }, singleLine = true,
                modifier = Modifier.weight(1f))
            TextButton(enabled = !busy && alias.isNotBlank() && alias.trim() != s.alias,
                onClick = { run { api.localsendConfigure(alias = alias.trim()) } }) { Text("Save") }
        }
        if (s.fingerprint.isNotBlank()) Text("Fingerprint ${s.fingerprint.chunked(4).take(4).joinToString(" ")}…",
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.padding(top = 4.dp))
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
        LocalSendNotes()
    }
}

/**
 * The header line of a LocalSend thread: visible as <alias> or off, whether the device is nearby,
 * and the transfer count, with progress and Cancel in the transfer list.
 */
@Composable
internal fun LocalSendHeaderChip(
    api: Api, conversationId: Long, nativeId: String, profileId: String, transfers: List<LocalSendTransfer>,
    onError: (String) -> Unit,
) {
    var st by remember { mutableStateOf<LocalSendStatus?>(null) }
    var showTransfers by remember(api, conversationId) { mutableStateOf(false) }
    var nearby by remember { mutableStateOf(false) }
    val fingerprint = localsendDeviceOf(nativeId)
    val scope = rememberCoroutineScope()
    val pinRequired = transfers.any { it.state == "pin_required" }
    LaunchedEffect(pinRequired, transfers.isEmpty()) {
        if (pinRequired || transfers.isEmpty()) showTransfers = false
    }
    LaunchedEffect(api, conversationId) {
        suspend fun loadNearby() {
            nearby = runCatching { api.localsendDevices() }.getOrDefault(emptyList()).any { it.fingerprint.equals(fingerprint, ignoreCase = true) }
        }
        st = runCatching { api.localsendStatus() }.getOrNull()
        loadNearby()
        api.client.events.collect { evt ->
            localsendStateOf(evt)?.let { st = it; loadNearby() }
            if (evt.type() == "localsend.devices") loadNearby()
        }
    }
    val s = st ?: return
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text(if (s.running) "· " + localsendVisibility(s) + (if (nearby) " · nearby now" else " · not nearby") else "· LocalSend is off",
            modifier = Modifier.weight(1f, fill = false), maxLines = 1, overflow = TextOverflow.Ellipsis,
            style = MaterialTheme.typography.labelSmall,
            color = if (s.running) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant)
        if (transfers.isNotEmpty()) {
            Spacer(Modifier.width(8.dp))
            Text(if (transfers.size == 1) "1 transfer" else "${transfers.size} transfers",
                modifier = Modifier.clickable(onClickLabel = "View LocalSend transfers") { showTransfers = true },
                style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.primary)
        }
    }
    if (showTransfers && transfers.isNotEmpty()) {
        AlertDialog(
            onDismissRequest = { showTransfers = false },
            title = { Text("LocalSend transfers") },
            text = {
                Column(Modifier.heightIn(max = 300.dp).verticalScroll(rememberScrollState())) {
                    for (transfer in transfers.sortedBy { it.state == "queued" }) {
                        val line = transferLine(transfer) ?: continue
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Text(line, Modifier.weight(1f), style = MaterialTheme.typography.bodySmall)
                            TextButton(onClick = { scope.launch {
                                try {
                                    api.localsendCancel(conversationId, profileId, transfer.id)
                                } catch (e: Exception) {
                                    e.rethrowCancellation()
                                    onError(e.message ?: "Could not cancel the transfer")
                                }
                            } }) { Text("Cancel") }
                        }
                    }
                }
            },
            confirmButton = { TextButton(onClick = { showTransfers = false }) { Text("Done") } },
        )
    }
}

/** LocalSend's explicit share-sheet entry point. */
@Composable
fun LocalSendHost(api: Api, onOpenConversation: (Long, String) -> Unit) {
    val shared by LocalSendHook.shared.collectAsState()
    shared?.let { payload -> ShareToLocalSendSheet(api, payload, onDone = { LocalSendHook.shared.value = null }, onOpenConversation = onOpenConversation) }
}

/** Send with LocalSend (localsend.md "Sending"): pick a device nearby, then confirm. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun ShareToLocalSendSheet(api: Api, payload: SharedPayload, onDone: () -> Unit, onOpenConversation: (Long, String) -> Unit) {
    var st by remember { mutableStateOf<LocalSendStatus?>(null) }
    var devices by remember { mutableStateOf<List<LocalSendDevice>>(emptyList()) }
    var picked by remember { mutableStateOf<LocalSendDevice?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api) {
        st = runCatching { api.localsendStatus() }.getOrNull()
        devices = runCatching { api.localsendDevices() }.getOrDefault(emptyList())
        api.client.events.collect { evt ->
            localsendStateOf(evt)?.let { st = it }
            if (evt.type() == "localsend.devices" || evt.type() == "localsend.state") devices = runCatching { api.localsendDevices() }.getOrDefault(devices)
        }
    }
    ModalBottomSheet(onDismissRequest = onDone) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp).padding(bottom = 24.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                NetworkIcon("localsend", 24)
                Spacer(Modifier.width(10.dp))
                Text("Send with LocalSend", style = MaterialTheme.typography.titleMedium, modifier = Modifier.weight(1f))
                if (st?.running == true) TextButton(enabled = st?.scanning != true, onClick = {
                    scope.launch {
                        try {
                            api.localsendRefresh()
                            st = api.localsendStatus()
                        } catch (e: Exception) {
                            e.rethrowCancellation()
                            error = e.message
                        }
                    }
                }) { Text(if (st?.scanning == true) "Scanning…" else "Scan again") }
            }
            val what = if (payload.files.isEmpty()) payload.text.take(120) else payload.files.joinToString(", ") { it.name }
            Text(what, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 2, modifier = Modifier.padding(vertical = 6.dp))
            val s = st
            when {
                s == null -> Text("Loading…")
                !s.enabled -> Text("LocalSend is off. Turn it on in Accounts to send to devices nearby.")
                !s.running -> Text("LocalSend is starting…")
                devices.isEmpty() -> Text("No devices nearby yet. Open LocalSend on the other device, on the same Wi-Fi.")
                else -> {
                    for (d in devices) Row(Modifier.fillMaxWidth().clickable { picked = d }.padding(vertical = 12.dp),
                        verticalAlignment = Alignment.CenterVertically) {
                        Column(Modifier.weight(1f)) {
                            Text(d.alias.ifBlank { "Unnamed device" }, style = MaterialTheme.typography.bodyLarge)
                            Text(listOf(d.model, d.type).filter { it.isNotBlank() }.joinToString(" · "),
                                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                    }
                }
            }
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
        }
    }
    picked?.let { d ->
        AlertDialog(
            onDismissRequest = { picked = null },
            title = { Text(shareConfirmText(payload, d.alias.ifBlank { "this device" })) },
            text = { Text("${d.alias} will be asked to accept.") },
            confirmButton = {
                TextButton(enabled = !busy, onClick = {
                    busy = true
                    scope.launch {
                        try {
                            val t = api.localsendSend(d, payload)
                            picked = null
                            onDone()
                            onOpenConversation(t.conversation_id, t.alias)
                        } catch (e: Exception) {
                            e.rethrowCancellation(); error = e.message; picked = null
                        }
                        busy = false
                    }
                }) { Text("Send") }
            },
            dismissButton = { TextButton(onClick = { picked = null }) { Text("Cancel") } },
        )
    }
}
