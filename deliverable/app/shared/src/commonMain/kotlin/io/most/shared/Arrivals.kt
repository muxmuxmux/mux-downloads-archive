package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch

// Quick Share arrivals (nearby-share.md): the platform reads the granted folder and Quick Share's
// notifications; shared screens offer the opt-in, the account's settings and the arrival actions.

/** The arrivals' network. */
const val ArrivalsNetwork = "quickshare"

/** The blob ref of an arrival is the file's content URI, so its media path is that URI. */
const val ArrivalUriPrefix = "mxc://most.local/content://"

/** Whether an item is a file received by Quick Share: it references the file, never a copy. */
fun Item.isArrival(): Boolean = blobRef.startsWith("content://")

/** Whether a conversation can be sent to; a Quick Share device cannot (nearby-share.md). */
fun PersonChannel.canSend(): Boolean =
    network !in setOf(ArrivalsNetwork, PhoneSmsNetwork, "imessage") && network !in ReceiveOnlyEmailNetworks

/** Whether the arrivals source is used. */
enum class ArrivalsAccess { Unavailable, Off, On }

/** The platform's side of the arrivals. Android sets it at start; elsewhere it stays unavailable. */
object ArrivalsHook {
    val access = MutableStateFlow(ArrivalsAccess.Unavailable)

    /** The granted folder's name, such as "Download/Quick Share". */
    val folder = MutableStateFlow("")

    /** Whether notification access is on, so arrivals are named after their device. */
    val names = MutableStateFlow(false)

    /** A note for the card, such as a folder Android refused. */
    val note = MutableStateFlow("")

    /** Opens the folder picker at Quick Share's folder. Called only from the user's tap. */
    var chooseFolder: (() -> Unit)? = null

    /** Opens Android's notification access settings, for device names. */
    var openNotificationAccess: (() -> Unit)? = null

    /** Opens the app's system settings page, for "Allow restricted settings". */
    var openAppSettings: (() -> Unit)? = null

    /** Releases the folder grant. */
    var stop: (() -> Unit)? = null

    /** Opens the granted folder in the phone's files app. */
    var showInFiles: (() -> Unit)? = null
}

/** Whether the Quick Share card shows its opt-in: while the source is off on a phone that has it. */
fun arrivalsPromptShown(access: ArrivalsAccess): Boolean = access == ArrivalsAccess.Off

/** The rail's Quick Share entry: the device threads (nearby-share.md "What the user sees"). */
val ArrivalsChannel = RailChannel("net:$ArrivalsNetwork", "Quick Share", ArrivalsNetwork)

/** The opt-in inside the Accounts Quick Share card while the source is off: "Use Quick Share arrivals". */
@Composable
fun ArrivalsPrompt(modifier: Modifier = Modifier) {
    val access by ArrivalsHook.access.collectAsState()
    val note by ArrivalsHook.note.collectAsState()
    if (!arrivalsPromptShown(access)) return
    Column(modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp)) {
        Column {
            Text(
                "Files you receive by Quick Share show up in mux, one thread per " +
                    "device. mux reads only the folder you pick, and copies nothing.",
                style = MaterialTheme.typography.bodySmall,
            )
            if (note.isNotBlank()) Text(note, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error,
                modifier = Modifier.padding(top = 4.dp))
            Button(onClick = { ArrivalsHook.chooseFolder?.invoke() }, modifier = Modifier.padding(top = 6.dp)) {
                Text("Use Quick Share arrivals")
            }
        }
    }
}

/** The arrivals' own settings on their account's page (nearby-share.md "What the user sees"). */
@Composable
fun ArrivalsSettingsSection(api: Api, accountId: String, onRemoved: () -> Unit) {
    val folder by ArrivalsHook.folder.collectAsState()
    val names by ArrivalsHook.names.collectAsState()
    val scope = rememberCoroutineScope()
    var askNames by remember { mutableStateOf(false) }
    var askStop by remember { mutableStateOf(false) }
    Column {
        Text("Folder", style = MaterialTheme.typography.labelLarge)
        Text(folder.ifBlank { "No folder" }, style = MaterialTheme.typography.bodyMedium)
        TextButton(onClick = { ArrivalsHook.chooseFolder?.invoke() }) { Text("Change folder") }
        Text("Device names", style = MaterialTheme.typography.labelLarge, modifier = Modifier.padding(top = 8.dp))
        Text(
            if (names) "On: each file goes to the thread of the device that sent it."
            else "Off: arrivals go to \"Unknown device\". Device names come from Quick Share's own notification.",
            style = MaterialTheme.typography.bodySmall,
        )
        TextButton(onClick = { if (names) ArrivalsHook.openNotificationAccess?.invoke() else askNames = true }) {
            Text(if (names) "Notification access settings" else "Turn on device names")
        }
        OutlinedButton(onClick = { askStop = true }, modifier = Modifier.fillMaxWidth().padding(top = 8.dp)) {
            Text("Stop using Quick Share arrivals")
        }
    }
    if (askNames) {
        AlertDialog(
            onDismissRequest = { askNames = false },
            title = { Text("Turn on device names?") },
            text = {
                Text(
                    "mux reads the name of the sending device from Quick Share's \"received\" notification. That needs notification " +
                        "access: turn on mux in the list that opens.\n\n" +
                        "mux reads only Quick Share's notifications, drops every other one unread, and never logs or acts on any.\n\n" +
                        "If the switch is greyed out, Android blocked it because mux was not installed from a store: open the app " +
                        "settings, tap ⋮ at the top right, then Allow restricted settings, and try again.",
                )
            },
            confirmButton = { TextButton(onClick = { askNames = false; ArrivalsHook.openNotificationAccess?.invoke() }) { Text("Open settings") } },
            dismissButton = {
                Row {
                    TextButton(onClick = { askNames = false; ArrivalsHook.openAppSettings?.invoke() }) { Text("App settings") }
                    TextButton(onClick = { askNames = false }) { Text("Cancel") }
                }
            },
        )
    }
    if (askStop) {
        AlertDialog(
            onDismissRequest = { askStop = false },
            title = { Text("Stop using Quick Share arrivals?") },
            text = { Text("mux lets go of the folder and removes these threads from this phone. The files stay where they are.") },
            confirmButton = {
                TextButton(onClick = {
                    askStop = false
                    ArrivalsHook.stop?.invoke()
                    scope.launch { runCatching { api.removeAccount(accountId) }; onRemoved() }
                }) { Text("Stop", color = MaterialTheme.colorScheme.error) }
            },
            dismissButton = { TextButton(onClick = { askStop = false }) { Text("Keep") } },
        )
    }
}

/** Open and Show in Files, under a received file (nearby-share.md). */
@Composable
fun ArrivalActions(item: Item) {
    var error by remember { mutableStateOf<String?>(null) }
    val open = rememberFileOpener { error = it }
    Row(Modifier.padding(horizontal = 4.dp)) {
        TextButton(onClick = { open(item.blobRef, item.mime().ifBlank { "*/*" }) }) { Text("Open") }
        if (ArrivalsHook.showInFiles != null) TextButton(onClick = { ArrivalsHook.showInFiles?.invoke() }) { Text("Show in Files") }
    }
    error?.let { Text(it, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(horizontal = 10.dp)) }
}
