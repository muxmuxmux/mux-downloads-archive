package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Button
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.layout.height
import androidx.compose.material3.MaterialTheme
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
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

// Bitchat, the opt-in Bluetooth mesh (bitchat.md). The core runs the protocol; the platform's radio
// helper carries frames. Shared screens offer the switch and show the state.

/** The Bitchat state the core reports (bitchat.status and the bitchat.state event). */
@Serializable
data class BitchatStatus(
    val enabled: Boolean = false,
    val mode: String = "open",
    val nickname: String = "",
    val peer_id: String = "",
    val fingerprint: String = "",
    val account_id: String = "",
    val nearby: Int = 0,
    val links: Int = 0,
    val running: Boolean = false,
)

/** The platform's side of Bitchat. Android sets it at start; elsewhere Bitchat is unavailable. */
object BitchatHook {
    /**
     * Asks for the Bluetooth permissions; [onResult] tells whether they were granted. Called only
     * from the user's tap on the switch.
     */
    var requestPermissions: ((onResult: (Boolean) -> Unit) -> Unit)? = null
}

suspend fun Api.bitchatStatus(): BitchatStatus = client.request("bitchat.status")

suspend fun Api.bitchatConfigure(enabled: Boolean? = null, mode: String? = null, nickname: String? = null): BitchatStatus =
    client.request("bitchat.configure", buildJsonObject {
        enabled?.let { put("enabled", it) }
        mode?.let { put("mode", it) }
        nickname?.let { put("nickname", it) }
    })

suspend fun Api.bitchatForget(): BitchatStatus = client.request("bitchat.forget")

/** The state carried by a bitchat.state event, or null for any other event. */
fun bitchatStateOf(evt: JsonObject): BitchatStatus? {
    if (evt.type() != "bitchat.state") return null
    val st = evt["state"] ?: return null
    return runCatching { MostJson.decodeFromJsonElement<BitchatStatus>(st) }.getOrNull()
}

/** "3 nearby": how many peers are in range. */
fun nearbyLabel(n: Int): String = if (n == 0) "No one nearby" else "$n nearby"

/** The privacy and battery costs, said before Bitchat is turned on (bitchat.md "Privacy"). */
@Composable
private fun BitchatNotes() {
    Text(
        "Chat with people nearby over Bluetooth, without internet, through the Bitchat mesh. Public messages " +
            "go to everyone in range; private messages are end-to-end encrypted. No account: mux creates a " +
            "new identity just for Bitchat.",
        style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 6.dp),
    )
    Text(
        "Privacy: anyone nearby with a Bluetooth scanner can tell this phone runs Bitchat, and your nickname " +
            "and a stable ID are sent in the clear, so the phone can be recognised across places. Strangers " +
            "relay your messages and can see who talks to whom.",
        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(top = 6.dp),
    )
    Text(
        "Battery: Bluetooth scanning and advertising cost battery. \"Only while the app is open\" costs the least; " +
            "\"Always\" keeps listening in the background with duty-cycled scanning.",
        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(top = 6.dp),
    )
}

private val bitchatModes = listOf("open" to "Only while the app is open", "always" to "Always")

@Composable
private fun BitchatModeChoice(mode: String, enabled: Boolean, onMode: (String) -> Unit) {
    for ((id, label) in bitchatModes) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            RadioButton(selected = mode == id, enabled = enabled, onClick = { if (mode != id) onMode(id) })
            Text(label, style = MaterialTheme.typography.bodyMedium)
        }
    }
}

/**
 * Bitchat's Add account step (bitchat.md "What the user sees"): the costs, a nickname and the mode,
 * then Add, which asks for the Bluetooth permissions and turns Bitchat on.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun BitchatSetupSheet(api: Api, onDismiss: () -> Unit, onAdded: () -> Unit) {
    val hook = BitchatHook.requestPermissions
    var nick by remember { mutableStateOf("") }
    var mode by remember { mutableStateOf("open") }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api) {
        // A kept identity keeps its nickname and mode as the starting choice.
        runCatching { api.bitchatStatus() }.getOrNull()?.let { if (nick.isBlank()) nick = it.nickname; mode = it.mode.ifBlank { "open" } }
    }
    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp).padding(bottom = 24.dp).verticalScroll(rememberScrollState())) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                NetworkIcon("bitchat", 24)
                Spacer(Modifier.width(10.dp))
                Text("Add Bitchat (nearby mesh)", style = MaterialTheme.typography.titleMedium)
            }
            BitchatNotes()
            Spacer(Modifier.height(12.dp))
            OutlinedTextField(nick, { nick = it.take(32) }, label = { Text("Nickname") }, singleLine = true,
                supportingText = { Text("Shown to everyone nearby. Up to 32 characters.") }, modifier = Modifier.fillMaxWidth())
            Text("Run", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 8.dp))
            BitchatModeChoice(mode, enabled = !busy) { mode = it }
            if (hook == null) Text("Bitchat is not available on this device.", style = MaterialTheme.typography.bodySmall)
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
            Button(enabled = !busy && hook != null && nick.isNotBlank(), modifier = Modifier.padding(top = 8.dp), onClick = {
                busy = true
                hook?.invoke { granted ->
                    if (!granted) {
                        busy = false
                        error = "Bitchat needs the Bluetooth permissions; it stays off."
                    } else scope.launch {
                        try {
                            api.bitchatConfigure(enabled = true, mode = mode, nickname = nick.trim())
                            onAdded()
                        } catch (e: Exception) {
                            e.rethrowCancellation(); error = e.message
                        }
                        busy = false
                    }
                }
            }) { Text(if (busy) "Adding…" else "Add") }
        }
    }
}

/**
 * Bitchat's own settings, on its account's settings page (bitchat.md "What the user sees"): the
 * switch, the mode, the nickname, the peers in range, the costs and Forget identity.
 */
@Composable
fun BitchatSettingsSection(api: Api) {
    val hook = BitchatHook.requestPermissions
    var st by remember { mutableStateOf<BitchatStatus?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var nick by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    var confirmForget by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api) {
        try {
            st = api.bitchatStatus().also { nick = it.nickname }
        } catch (e: Exception) {
            e.rethrowCancellation(); error = e.message
        }
        api.client.events.collect { evt -> bitchatStateOf(evt)?.let { st = it; if (nick.isBlank()) nick = it.nickname } }
    }
    fun run(block: suspend () -> BitchatStatus) {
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
    val s = st ?: BitchatStatus()
    Column(Modifier.fillMaxWidth()) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                Text(if (s.enabled) "On" else "Off", fontWeight = FontWeight.Medium)
                Text(if (s.enabled) nearbyLabel(s.nearby) else "Not listening for people nearby",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            Switch(checked = s.enabled, enabled = !busy && hook != null, onCheckedChange = { on ->
                if (!on) run { api.bitchatConfigure(enabled = false) }
                else hook?.invoke { granted ->
                    if (granted) run { api.bitchatConfigure(enabled = true) }
                    else error = "Bitchat needs the Bluetooth permissions; it stays off."
                }
            })
        }
        if (hook == null) Text("Bitchat is not available on this device.", style = MaterialTheme.typography.bodySmall,
            modifier = Modifier.padding(top = 6.dp))
        Text("Run", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 8.dp))
        BitchatModeChoice(s.mode, enabled = !busy && st != null) { mode -> run { api.bitchatConfigure(mode = mode) } }
        Row(verticalAlignment = Alignment.CenterVertically) {
            OutlinedTextField(nick, { nick = it.take(32) }, label = { Text("Nickname") }, singleLine = true,
                modifier = Modifier.weight(1f))
            TextButton(enabled = !busy && nick.isNotBlank() && nick.trim() != s.nickname,
                onClick = { run { api.bitchatConfigure(nickname = nick.trim()) } }) { Text("Save") }
        }
        if (s.peer_id.isNotBlank()) Text("Your peer ID ${s.peer_id}", style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 4.dp))
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
        BitchatNotes()
        if (s.peer_id.isNotBlank()) OutlinedButton(enabled = !busy, onClick = { confirmForget = true },
            modifier = Modifier.padding(top = 6.dp)) { Text("Forget identity") }
    }
    if (confirmForget) AlertDialog(
        onDismissRequest = { confirmForget = false },
        title = { Text("Forget your Bitchat identity?") },
        text = { Text("Bitchat turns off and its keys are deleted. Turning it on again creates a new identity, so peers " +
            "won't recognise you. Your Bitchat conversations stay until you remove the account.") },
        confirmButton = { TextButton(onClick = { confirmForget = false; run { api.bitchatForget() } }) { Text("Forget") } },
        dismissButton = { TextButton(onClick = { confirmForget = false }) { Text("Cancel") } },
    )
}

/** The "Nearby" indicator for Bitchat conversations: how many peers are in range, or that it is off. */
@Composable
fun BitchatNearbyChip(api: Api) {
    var st by remember { mutableStateOf<BitchatStatus?>(null) }
    LaunchedEffect(api) {
        st = runCatching { api.bitchatStatus() }.getOrNull()
        api.client.events.collect { evt -> bitchatStateOf(evt)?.let { st = it } }
    }
    val s = st ?: return
    Text(
        if (s.enabled) "· " + nearbyLabel(s.nearby) else "· Bitchat is off",
        style = MaterialTheme.typography.labelSmall,
        color = if (s.enabled && s.nearby > 0) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant,
    )
}
