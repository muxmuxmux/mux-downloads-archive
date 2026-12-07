package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Switch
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
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

// KDE Connect, the opt-in local-network device (kdeconnect.md). The core runs the protocol; these
// screens offer the switch, the devices and pairing.

/** A computer KDE Connect knows: paired, or connected now. */
@Serializable
data class KdeDevice(
    val id: String = "",
    val name: String = "",
    val type: String = "",
    val reachable: Boolean = false,
    val paired: Boolean = false,
    val state: String = "none",
    val verification_key: String = "",
    val request_id: String = "",
    val address: String = "",
)

/** The KDE Connect state the core reports (kdeconnect.status and the kdeconnect.state event). */
@Serializable
data class KdeConnectStatus(
    val enabled: Boolean = false,
    val mode: String = "open",
    val name: String = "mux",
    val device_id: String = "",
    val account_id: String = "",
    val running: Boolean = false,
    val addresses: List<String> = emptyList(),
    val devices: List<KdeDevice> = emptyList(),
)

/** The platform's side of KDE Connect. Android sets it at start; elsewhere KDE Connect is not offered yet. */
object KdeConnectHook {
    var available: Boolean = false
}

suspend fun Api.kdeconnectStatus(): KdeConnectStatus = client.request("kdeconnect.status")

suspend fun Api.kdeconnectConfigure(
    enabled: Boolean? = null, mode: String? = null, name: String? = null, addresses: List<String>? = null,
): KdeConnectStatus = client.request("kdeconnect.configure", buildJsonObject {
    enabled?.let { put("enabled", it) }
    mode?.let { put("mode", it) }
    name?.let { put("name", it) }
    addresses?.let { list -> put("addresses", buildJsonArray { list.forEach { add(kotlinx.serialization.json.JsonPrimitive(it)) } }) }
})

suspend fun Api.kdeconnectForget(): KdeConnectStatus = client.request("kdeconnect.forget")

/** One device action: pair, cancel, unpair or ping. */
suspend fun Api.kdeconnectDevice(action: String, deviceId: String): KdeConnectStatus =
    client.request("kdeconnect.$action", buildJsonObject { put("device_id", deviceId) })

/** The state carried by a kdeconnect.state event, or null for any other event. */
fun kdeconnectStateOf(evt: JsonObject): KdeConnectStatus? {
    if (evt.type() != "kdeconnect.state") return null
    val st = evt["state"] ?: return null
    return runCatching { MostJson.decodeFromJsonElement<KdeConnectStatus>(st) }.getOrNull()
}

/** A device's line under its name (kdeconnect.md "What the user sees"). */
fun kdeDeviceLabel(d: KdeDevice): String = when {
    d.state == "requested_by_peer" -> "Pairing request in the conversation"
    d.state == "requested" -> "Waiting for ${d.name}…"
    d.paired && d.reachable -> "Connected"
    d.paired -> "Not connected"
    else -> "Not paired"
}

/** The buttons a device's row offers, in order. */
fun kdeDeviceActions(d: KdeDevice): List<String> = when {
    d.state == "requested_by_peer" -> emptyList()
    d.state == "requested" -> listOf("cancel")
    d.paired && d.reachable -> listOf("ping", "unpair")
    d.paired -> listOf("unpair")
    d.reachable -> listOf("pair")
    else -> emptyList()
}

/** A device action's button label. */
fun kdeActionLabel(action: String): String = when (action) {
    "cancel" -> "Cancel"
    "ping" -> "Ping"
    "unpair" -> "Unpair"
    "pair" -> "Pair"
    else -> action
}

/** What is shared and who sees what, said before KDE Connect is turned on (kdeconnect.md "Privacy"). */
@Composable
private fun KdeConnectNotes() {
    Text(
        "Pair this phone with your computers on the same Wi-Fi that run KDE Connect or GSConnect. Each paired " +
            "computer becomes a conversation: files, links and text it shares, its pings and, if you turn its " +
            "Send notifications plugin on, its notifications. No account or cloud.",
        style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 6.dp),
    )
    Text(
        "mux is its own KDE Connect device. If the KDE Connect app is installed too, your computer lists this " +
            "phone twice; pairing either or both is fine.",
        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(top = 6.dp),
    )
    Text(
        "Privacy: every device on the network sees this device's name and a stable ID. Paired computers can send " +
            "to this phone at any time; their traffic is encrypted. Pair only computers you own, and check the key.",
        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(top = 6.dp),
    )
}

private val kdeModes = listOf("open" to "Only while the app is open", "always" to "Always")

@Composable
private fun KdeModeChoice(mode: String, enabled: Boolean, onMode: (String) -> Unit) {
    for ((id, label) in kdeModes) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            RadioButton(selected = mode == id, enabled = enabled, onClick = { if (mode != id) onMode(id) })
            Text(label, style = MaterialTheme.typography.bodyMedium)
        }
    }
}

/** KDE Connect's Add account step: the notes, the device name and the mode, then Add. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun KdeConnectSetupSheet(api: Api, onDismiss: () -> Unit, onAdded: () -> Unit) {
    var name by remember { mutableStateOf("mux") }
    var mode by remember { mutableStateOf("open") }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api) {
        runCatching { api.kdeconnectStatus() }.getOrNull()?.let { name = it.name.ifBlank { "mux" }; mode = it.mode.ifBlank { "open" } }
    }
    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp).padding(bottom = 24.dp).verticalScroll(rememberScrollState())) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                NetworkIcon("kdeconnect", 24)
                Spacer(Modifier.width(10.dp))
                Text("Add KDE Connect (your computers)", style = MaterialTheme.typography.titleMedium)
            }
            KdeConnectNotes()
            Spacer(Modifier.height(12.dp))
            OutlinedTextField(name, { name = it.take(32) }, label = { Text("Device name") }, singleLine = true,
                supportingText = { Text("Shown to every device on the network.") }, modifier = Modifier.fillMaxWidth())
            Text("Run", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 8.dp))
            KdeModeChoice(mode, enabled = !busy) { mode = it }
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
            Button(enabled = !busy && name.isNotBlank(), modifier = Modifier.padding(top = 8.dp), onClick = {
                busy = true
                scope.launch {
                    try {
                        api.kdeconnectConfigure(enabled = true, mode = mode, name = name.trim())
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

/** One device's row: name, state, key while pairing, and its actions. */
@Composable
private fun KdeDeviceRow(d: KdeDevice, busy: Boolean, onAction: (String) -> Unit) {
    Row(Modifier.fillMaxWidth().padding(vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Text(d.name, fontWeight = FontWeight.Medium)
            Text(kdeDeviceLabel(d), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            if (d.state == "requested" && d.verification_key.isNotBlank()) Text("Key ${d.verification_key}", style = MaterialTheme.typography.bodySmall,
                fontFamily = FontFamily.Monospace)
        }
        for (a in kdeDeviceActions(d)) TextButton(enabled = !busy, onClick = { onAction(a) }) { Text(kdeActionLabel(a)) }
    }
}

/**
 * KDE Connect's own settings, on its account's settings page (kdeconnect.md "What the user sees"):
 * the switch, mode, device name, devices, Add by IP address, the notes and Forget identity.
 */
@Composable
fun KdeConnectSettingsSection(api: Api) {
    var st by remember { mutableStateOf<KdeConnectStatus?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var name by remember { mutableStateOf("") }
    var address by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    var confirmForget by remember { mutableStateOf(false) }
    var confirmUnpair by remember { mutableStateOf<KdeDevice?>(null) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api) {
        try {
            st = api.kdeconnectStatus().also { name = it.name }
        } catch (e: Exception) {
            e.rethrowCancellation(); error = e.message
        }
        api.client.events.collect { evt -> kdeconnectStateOf(evt)?.let { st = it; if (name.isBlank()) name = it.name } }
    }
    fun run(block: suspend () -> KdeConnectStatus) {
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
    val s = st ?: KdeConnectStatus()
    Column(Modifier.fillMaxWidth()) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                Text(if (s.enabled) "On" else "Off", fontWeight = FontWeight.Medium)
                Text(
                    when {
                        !s.enabled -> "Not on the local network"
                        s.running -> "Listening on the local network"
                        else -> "Listens while the app is open"
                    },
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            Switch(checked = s.enabled, enabled = !busy && st != null, onCheckedChange = { on -> run { api.kdeconnectConfigure(enabled = on) } })
        }
        Text("Run", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 8.dp))
        KdeModeChoice(s.mode, enabled = !busy && st != null) { mode -> run { api.kdeconnectConfigure(mode = mode) } }
        Row(verticalAlignment = Alignment.CenterVertically) {
            OutlinedTextField(name, { name = it.take(32) }, label = { Text("Device name") }, singleLine = true, modifier = Modifier.weight(1f))
            TextButton(enabled = !busy && name.isNotBlank() && name.trim() != s.name,
                onClick = { run { api.kdeconnectConfigure(name = name.trim()) } }) { Text("Save") }
        }
        Text("Devices", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 12.dp))
        if (s.devices.isEmpty()) Text(
            if (s.running) "No computers found yet. Open KDE Connect on your computer, on the same Wi-Fi." else "Turn KDE Connect on to find your computers.",
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        for (d in s.devices) KdeDeviceRow(d, busy) { action ->
            when (action) {
                "unpair" -> confirmUnpair = d
                "cancel" -> run { api.kdeconnectDevice("reject", d.id) }
                else -> run { api.kdeconnectDevice(action, d.id) }
            }
        }
        Text("Add by IP address", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 12.dp))
        Text("For networks that block discovery: mux also announces itself to these addresses.",
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        for (a in s.addresses) Row(verticalAlignment = Alignment.CenterVertically) {
            Text(a, Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium)
            TextButton(enabled = !busy, onClick = { run { api.kdeconnectConfigure(addresses = s.addresses - a) } }) { Text("Remove") }
        }
        Row(verticalAlignment = Alignment.CenterVertically) {
            OutlinedTextField(address, { address = it.trim().take(64) }, label = { Text("IP address") }, singleLine = true,
                modifier = Modifier.weight(1f))
            TextButton(enabled = !busy && address.isNotBlank() && address !in s.addresses, onClick = {
                val a = address
                address = ""
                run { api.kdeconnectConfigure(addresses = s.addresses + a) }
            }) { Text("Add") }
        }
        if (s.device_id.isNotBlank()) Text("Your device ID ${s.device_id}", style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 8.dp))
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
        KdeConnectNotes()
        if (s.device_id.isNotBlank()) OutlinedButton(enabled = !busy, onClick = { confirmForget = true },
            modifier = Modifier.padding(top = 6.dp)) { Text("Forget identity") }
    }
    confirmUnpair?.let { d ->
        AlertDialog(
            onDismissRequest = { confirmUnpair = null },
            title = { Text("Unpair ${d.name}?") },
            text = { Text("${d.name} is told and its certificate is forgotten. Its conversation stays until you remove the account.") },
            confirmButton = { TextButton(onClick = { confirmUnpair = null; run { api.kdeconnectDevice("unpair", d.id) } }) { Text("Unpair") } },
            dismissButton = { TextButton(onClick = { confirmUnpair = null }) { Text("Cancel") } },
        )
    }
    if (confirmForget) AlertDialog(
        onDismissRequest = { confirmForget = false },
        title = { Text("Forget your KDE Connect identity?") },
        text = { Text("KDE Connect turns off, the connected computers are unpaired and every pairing and key is deleted. " +
            "Turning it on again creates a new device. Conversations stay until you remove the account.") },
        confirmButton = { TextButton(onClick = { confirmForget = false; run { api.kdeconnectForget() } }) { Text("Forget") } },
        dismissButton = { TextButton(onClick = { confirmForget = false }) { Text("Cancel") } },
    )
}
