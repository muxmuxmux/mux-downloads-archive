package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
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
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Account and network settings (login-and-health.md "Account settings", "Network settings").

suspend fun Api.setAccountLabel(accountId: String, label: String) {
    client.call("account.set_prefs", buildJsonObject { put("account_id", accountId); put("label", label) })
}

suspend fun Api.setAccountMuted(accountId: String, muted: Boolean) {
    client.call("account.set_prefs", buildJsonObject { put("account_id", accountId); put("muted", muted) })
}

suspend fun Api.setContactsSync(accountId: String, mode: String) {
    client.call("account.set_prefs", buildJsonObject { put("account_id", accountId); put("contacts_sync", mode) })
}

suspend fun Api.reconnectAccount(accountId: String) {
    client.call("account.reconnect", buildJsonObject { put("account_id", accountId) })
}

suspend fun Api.removeAccount(accountId: String) {
    client.call("account.remove", buildJsonObject { put("account_id", accountId) })
}

@Serializable
data class NetworkSettings(
    val slackUnmuteChannels: Boolean = false,
    val linkedinSyncConversations: Int = 0,
    val matrixPrivateReceipts: Boolean = false,
    val matrixUnmuteLargeRooms: Boolean = false,
)

suspend fun Api.networkSettings(): NetworkSettings = client.request("network.settings")

suspend fun Api.setNetworkSettings(values: JsonObject): NetworkSettings = client.request("network.set_settings", values)

/**
 * Returns a function that opens Android's settings for a notification channel, or the app's
 * notification settings when the channel does not exist yet. It does nothing where there are none.
 */
@Composable
expect fun rememberOpenNotificationChannel(): (String) -> Unit

/** The notification channel the app uses for an account (one per account when a network has several). */
fun notificationChannelFor(acc: Account, accountsOnNetwork: Int): String =
    if (accountsOnNetwork > 1) MessageChannelPrefix + acc.id else MessageChannelPrefix + acc.network

/** The prefix of message notification channel IDs (apps.md "Android notifications"). */
const val MessageChannelPrefix = "msg2_"

internal fun showsAccountRelogin(acc: Account): Boolean =
    acc.bridgeId.isNotBlank() || acc.network in EmailNetworks || acc.network == "github" || acc.attention?.fix == "relogin"

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AccountSettingsScreen(
    api: Api,
    accountId: String,
    onBack: () -> Unit,
    onLogin: (String, LoginFlow) -> Unit,
    onTrackingSettings: () -> Unit = {},
    onTelegramSetup: () -> Unit = {},
    /** Opens another screen, such as the mux profile from the mux account's one row. */
    onOpen: (Screen) -> Unit = {},
) {
    var accounts by remember { mutableStateOf<List<Account>>(emptyList()) }
    var net by remember { mutableStateOf<NetworkInfo?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var info by remember { mutableStateOf<String?>(null) }
    var relogin by remember { mutableStateOf(false) }
    var removeStep by remember { mutableStateOf(0) }
    var labelDraft by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val openNotificationChannel = rememberOpenNotificationChannel()
    val setupNetwork = setupSourceFromAccountId(accountId)
    val acc = accounts.firstOrNull { it.id == accountId }
    val nativeStates by SystemSourcesHook.states.collectAsState()
    val nativeNetwork = (setupNetwork ?: acc?.network)?.takeIf {
        SystemSourcesHook.sync != null && it in nativeMacNetworks
    }
    val nativeState = nativeNetwork?.let { nativeStates[it] ?: "stopped" }
    val contactsAccess by PhoneContactsHook.access.collectAsState()
    val contactsSyncing by PhoneContactsHook.syncing.collectAsState()

    LaunchedEffect(api, accountId) {
        suspend fun load() {
            try {
                accounts = api.accounts()
                val a = accounts.firstOrNull { it.id == accountId }
                net = api.networks().firstOrNull { it.id == a?.network }
            } catch (e: Exception) {
                e.rethrowCancellation(); error = e.message
            }
        }
        load()
        api.client.events.collect { if (it.type() in setOf("account.changed", "account.removed")) load() }
    }
    fun act(done: String? = null, block: suspend () -> Unit) {
        scope.launch {
            try {
                block(); error = null; if (done != null) info = done
            } catch (e: Exception) {
                e.rethrowCancellation(); error = e.message
            }
        }
    }

    Scaffold(topBar = {
        TopAppBar(title = { Text(acc?.let { accountDisplayName(it) } ?: setupNetwork?.let(::accountNetworkLabel) ?: "Account") },
            navigationIcon = { BackIconButton(onBack) })
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp)) {
            error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            info?.let { Text(it, color = MaterialTheme.colorScheme.primary) }
            if (nativeNetwork != null && nativeState != null) {
                Section("System access")
                Text(systemSourceSummary(nativeNetwork, nativeState))
                if (nativeNetwork == MacMessagesNetwork) {
                    if (nativeState == "stopped") {
                        Text("Import iMessage history from Apple Messages on this Mac. To send, use Messages.")
                    }
                    if (nativeState == "stopped" || nativeState == "denied") Text(MacMessagesAccessInstructions)
                    if (nativeState == "stopped" || nativeState == "messages_missing") {
                        if (setupNetwork != null) SystemSourcesHook.openMessages?.let { open ->
                            TextButton(onClick = open) { Text("Open Messages") }
                        }
                    }
                }
                val busy = systemSourceBusy(nativeState)
                SystemSourcesHook.sync?.let { sync ->
                    OutlinedButton(onClick = { sync(nativeNetwork) }, enabled = !busy) {
                        Text(when (nativeState) {
                            "ready" -> "Sync now"
                            "stopped" -> if (setupNetwork == MacMessagesNetwork) "Start syncing" else "Resume sync"
                            else -> "Retry"
                        })
                    }
                }
                SystemSourcesHook.stop?.takeUnless { nativeState == "stopped" }?.let { stop ->
                    TextButton(onClick = { act { stop(nativeNetwork); onBack() } }, enabled = !busy) {
                        Text("Stop syncing")
                    }
                }
                if (setupNetwork != null) return@Column
            }
            if (acc == null) {
                Text(if (accounts.isEmpty()) "Loading…" else "This account is no longer on this device.")
                return@Column
            }
            if (acc.network == "macphotos") ApplePhotosAccountSection(api, nativeState)
            val health = accountHealth(acc)
            AccountHistoryControls(api, acc)
            MessengerHistoryControls(api, acc)

            Section("Label")
            val label = labelDraft ?: acc.prefs.label
            OutlinedTextField(label, { labelDraft = it }, singleLine = true, modifier = Modifier.fillMaxWidth(),
                placeholder = { Text(acc.remoteName.ifBlank { acc.id.substringAfter(':') }) },
                supportingText = { Text("Shown on Accounts and in notifications. Leave empty for the network's name.") })
            if (labelDraft != null && labelDraft != acc.prefs.label) {
                Button(onClick = { act("Label saved") { api.setAccountLabel(acc.id, label); labelDraft = null } }) { Text("Save label") }
            }

            if (acc.network in ReceiveOnlyEmailNetworks) {
                Section("Outgoing mail")
                OutgoingMailSettings(api, acc.id)
            }

            // A phone calendar account: its calendars and event reminders (calendar-meetings.md).
            if (acc.kind == "calendar") CalendarAccountSection(api, acc.id)
            // Quick Share arrivals never notify: Quick Share posts its own (nearby-share.md).
            val notifies = acc.kind != "calendar" && acc.kind != "files"
            if (notifies) Section("Notifications")
            if (notifies) Row(verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Text(if (acc.prefs.muted) "Muted" else "On")
                    Text(if (acc.prefs.muted) "Messages still arrive, without notifications." +
                        (if (accountCanRing(acc) && !acc.prefs.callAlertsOff) " Calls still ring." else "") else "New messages notify.",
                        style = MaterialTheme.typography.bodySmall)
                }
                Switch(checked = !acc.prefs.muted, onCheckedChange = { on -> act { api.setAccountMuted(acc.id, !on) } })
            }
            if (notifies && accountCanRing(acc)) {
                // Incoming calls (chat-networks.md "Incoming calls"): on by default, and apart from
                // the messages' mute above.
                Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(top = 8.dp)) {
                    Column(Modifier.weight(1f)) {
                        Text("Incoming calls")
                        Text(if (acc.prefs.callAlertsOff) "Calls to this account don't ring in mux."
                            else "Rings full screen; Answer opens ${networkLabel(acc.network)}.",
                            style = MaterialTheme.typography.bodySmall)
                    }
                    Switch(checked = !acc.prefs.callAlertsOff, onCheckedChange = { on -> act { api.setAccountCallAlerts(acc.id, on) } })
                }
            }
            if (notifies && acc.kind != "contacts") {
                TextButton(onClick = { openNotificationChannel(notificationChannelFor(acc, accounts.count { it.network == acc.network })) }) {
                    Text("Sound and importance…")
                }
            }

            if (acc.kind == "chat") {
                // The account's own contact directory (directory.md "Sync modes").
                Section("Contacts sync")
                AccountDirectorySection(api, acc.id, acc.network, acc.prefs.contactsSync) { mode -> act { api.setContactsSync(acc.id, mode) } }
            }
            if (acc.network == "androidcalllog") {
                PhoneAppSection()
                DialPadStyleSetting()
                var notifyMissed by remember { mutableStateOf<Boolean?>(null) }
                LaunchedEffect(acc.id) { notifyMissed = runCatching { api.callHistoryNotifyMissed() }.getOrNull() }
                Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(top = 8.dp)) {
                    Column(Modifier.weight(1f)) {
                        Text("Notify missed calls")
                        Text("Off by default: the phone's dialer already notifies.", style = MaterialTheme.typography.bodySmall)
                    }
                    Switch(checked = notifyMissed == true, enabled = notifyMissed != null, onCheckedChange = { on ->
                        notifyMissed = on
                        act { api.setCallHistoryNotifyMissed(on) }
                    })
                }
            }

            if (acc.isPhoneContactsAccount()) {
                Section("Contacts sync")
                val status = if (health.level == HealthLevel.Good) acc.stateMessage.ifBlank { health.label } else health.label
                Text(status, color = if (health.level == HealthLevel.Bad) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurface)
                phoneContactsFix(acc, contactsAccess, contactsSyncing)?.let { fix ->
                    OutlinedButton(onClick = fix.run, enabled = fix.enabled, modifier = Modifier.fillMaxWidth().padding(top = 8.dp)) {
                        Text(fix.label)
                    }
                }
            } else if (acc.kind == "contacts") {
                Section("Contacts sync")
                Text("Not offered by this version yet; the address book syncs on its own. Your choice is kept for when it is.",
                    style = MaterialTheme.typography.bodySmall)
                for ((mode, name) in listOf("off" to "Off", "on_demand" to "On demand", "weekly" to "Weekly")) {
                    Row(Modifier.fillMaxWidth().selectable(selected = acc.prefs.contactsSync == mode, role = Role.RadioButton,
                        onClick = { act { api.setContactsSync(acc.id, mode) } }).padding(vertical = 4.dp),
                        verticalAlignment = Alignment.CenterVertically) {
                        RadioButton(selected = acc.prefs.contactsSync == mode, onClick = null)
                        Spacer(Modifier.width(8.dp))
                        Text(name)
                    }
                }
            }

            if (acc.network == ArrivalsNetwork) {
                Section("Quick Share")
                ArrivalsSettingsSection(api, acc.id, onRemoved = onBack)
            }

            if (acc.network == TrackingNetwork) {
                // Tracking's settings have their own page in Settings (tracking.md "What the user sees").
                Section("Tracking")
                SettingsRow("Tracking settings", "Deliveries, flights, lookback and services · Set in Settings › Tracking",
                    onClick = onTrackingSettings, trailingIcon = SettingsGlyphs.Shortcut)
            }

            if (acc.network == "bitchat") {
                // Bitchat's own settings live on its one account (bitchat.md "What the user sees").
                Section("Bitchat")
                BitchatSettingsSection(api)
            }

            if (acc.network == "localsend") {
                // LocalSend's own settings live on its one account (localsend.md "What the user sees").
                Section("LocalSend")
                LocalSendSettingsSection(api)
            }

            if (acc.network == "kdeconnect") {
                // KDE Connect's own settings live on its one account (kdeconnect.md "What the user sees").
                Section("KDE Connect")
                KdeConnectSettingsSection(api)
            }

            muxAIAssistantSettingsRow(acc.network)?.let { row ->
                // The assistant's settings live only in the mux profile (mux-ai.md "Profile").
                Section("mux assistant")
                SettingsRow(row.title, row.summary, onClick = { onOpen(row.target) })
            }

            if (acc.network == "discord") {
                // The guilds the connector bridges (login-and-health.md "Account settings").
                Section("Servers")
                DiscordServersSection(api, acc.id)
            }

            if (acc.network == "github") {
                GitHubInboxSyncControls(api, acc.id)
                // Per-organisation mute for verifiable GitHub team activity.
                Section("Team activity")
                GitHubTeamMentionsSection(api, acc.id)
                // Co-contributors, reviewers and teammates (github.md "People settings").
                Section("People from GitHub")
                GitHubPeopleSection(api, acc.id)
            }

            if (acc.network == "matrix") {
                // The device, its verification and the key backup (matrix.md "Verification and key backup").
                Section("Encryption")
                MatrixEncryptionSection(api, acc.id)
            }

            Section("Info")
            InfoLine("Network", if (acc.network == "gmessages") "Google Messages (SMS/RCS)" else networkLabel(acc.network))
            if (acc.loginId.isNotBlank()) InfoLine("Login ID", acc.loginId)
            if (acc.remoteName.isNotBlank()) InfoLine("Account name", acc.remoteName)
            if (acc.createdTs > 0) InfoLine("Added", friendlyTime(acc.createdTs, MinuteClock.now))
            InfoLine("State", health.label + if (acc.updatedTs > 0) " · " + friendlyTime(acc.updatedTs, MinuteClock.now) else "")
            val lastError = listOf(acc.stateMessage, acc.stateError).filter { it.isNotBlank() }.distinct().joinToString(" · ")
            if (health.level == HealthLevel.Bad && lastError.isNotBlank()) InfoLine("Last error", lastError)

            Section("Actions")
            if (acc.canReconnect) {
                OutlinedButton(onClick = { act("Reconnecting…") { api.reconnectAccount(acc.id) } }, modifier = Modifier.fillMaxWidth()) {
                    Text("Reconnect")
                }
                Text("Disconnects and connects again, which also catches up on chats.", style = MaterialTheme.typography.bodySmall)
            }
            if (showsAccountRelogin(acc)) {
                OutlinedButton(onClick = { relogin = true }, enabled = net?.flows?.isNotEmpty() == true,
                    modifier = Modifier.fillMaxWidth().padding(top = 8.dp)) {
                    Text("Log in again")
                }
                Text("Signing in to the same account keeps its chats and data.", style = MaterialTheme.typography.bodySmall)
            }
            if (net?.id == acc.network) {
                NetworkSettingsSection(api, acc.network, onTelegramSetup)
            }
            if (acc.network == "imessage") SystemSourcesHook.openMessages?.let { open ->
                OutlinedButton(onClick = open) { Text("Open Messages") }
            }
            if (acc.canRemove) {
                Spacer(Modifier.height(16.dp))
                HorizontalDivider()
                Button(
                    onClick = { removeStep = 1 },
                    colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.error),
                    modifier = Modifier.fillMaxWidth().padding(top = 12.dp),
                ) { Text("Remove account from this device") }
            }
        }
    }

    val n = net
    if (relogin && n != null && acc != null) {
        val messenger = n.id == "messenger" && acc.bridgeId == "messenger" && acc.loginId.isNotBlank() &&
            n.flows.any { it.id in messengerBrowserFlowIds }
        val preferred = remember(acc.id, n.flows) {
            if (messenger) preferredMessengerBrowserFlow(acc.loginId, n.flows) else null
        }
        SignInSheet(n, hasAccount = true, onDismiss = { relogin = false }, onPick = { flow ->
            relogin = false
            if (messenger) onOpen(Screen.Login(n.id, flow.id, flow.name, acc.id))
            else onLogin(n.id, flow)
        }, messengerReconnect = messenger, signedInFlow = preferred)
    }
    if (acc != null && removeStep > 0) {
        val name = accountDisplayName(acc)
        val network = networkLabel(acc.network)
        if (removeStep == 1) {
            AlertDialog(
                onDismissRequest = { removeStep = 0 },
                title = { Text("Remove $name?") },
                text = { Text("Its chats and messages are deleted from this phone. mux does not log out of $network.") },
                confirmButton = { TextButton(onClick = { removeStep = 2 }) { Text("Continue") } },
                dismissButton = { TextButton(onClick = { removeStep = 0 }) { Text("Cancel") } },
            )
        } else {
            AlertDialog(
                onDismissRequest = { removeStep = 0 },
                title = { Text("Remove from this device only") },
                text = {
                    Text(
                        "mux stops using $name on this phone and deletes its chats here.\n\n" +
                            "It does NOT log out or unlink: $network keeps this phone in its list of devices or sessions " +
                            "(for example WhatsApp's Linked devices) until you remove it there yourself. " +
                            "Your messages stay on $network and your other devices.\n\n" +
                            "To use it in mux again, add the account again.",
                    )
                },
                confirmButton = {
                    TextButton(onClick = {
                        removeStep = 0
                        act {
                            SystemSourcesHook.stop?.invoke(acc.network)
                            api.removeAccount(acc.id)
                            onBack()
                        }
                    }) { Text("Remove", color = MaterialTheme.colorScheme.error) }
                },
                dismissButton = { TextButton(onClick = { removeStep = 0 }) { Text("Keep it") } },
            )
        }
    }
}

@Composable
private fun NetworkSettingsSection(api: Api, networkId: String, onTelegramSetup: () -> Unit) {
    var settings by remember { mutableStateOf<NetworkSettings?>(null) }
    var syncDraft by remember { mutableStateOf<String?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var saved by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val openNotificationChannel = rememberOpenNotificationChannel()
    LaunchedEffect(api) {
        try { settings = api.networkSettings() } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
    }
    fun set(values: JsonObject) {
        scope.launch {
            try { settings = api.setNetworkSettings(values); saved = true; error = null } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
        }
    }
    Section("Network settings")
    Text("Applies to all ${networkLabel(networkId)} accounts.", style = MaterialTheme.typography.bodySmall)
    error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
    if (saved) Text("Saved. It takes effect the next time mux starts.", color = MaterialTheme.colorScheme.primary)

    Section("Notifications")
    TextButton(onClick = { openNotificationChannel(MessageChannelPrefix + networkId) }) { Text("Sound and importance…") }
    Text("Accounts on a network with several accounts each have their own channel, in the account's settings.",
        style = MaterialTheme.typography.bodySmall)

    val s = settings
    when (networkId) {
        "slack" -> if (s != null) {
            Section("Channels")
            Row(verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Text("Mute channels by default")
                    Text("Direct messages and mentions still notify.", style = MaterialTheme.typography.bodySmall)
                }
                Switch(checked = !s.slackUnmuteChannels, onCheckedChange = { on ->
                    set(buildJsonObject { put("slack_unmute_channels", !on) })
                })
            }
        }
        "linkedin" -> if (s != null) {
            Section("Sync")
            val text = syncDraft ?: if (s.linkedinSyncConversations > 0) s.linkedinSyncConversations.toString() else ""
            OutlinedTextField(text, { syncDraft = it.filter(Char::isDigit).take(4) }, singleLine = true,
                label = { Text("Conversations to sync") }, placeholder = { Text("Default") },
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number), modifier = Modifier.fillMaxWidth(),
                supportingText = { Text("How many recent conversations a sync fetches. Empty keeps the default.") })
            if (syncDraft != null) Button(onClick = {
                set(buildJsonObject { put("linkedin_sync_conversations", syncDraft?.toIntOrNull() ?: 0) }); syncDraft = null
            }) { Text("Save") }
        }
        "matrix" -> if (s != null) {
            Section("Read receipts")
            Row(verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Text("Private read receipts")
                    Text("Marking a chat read tells only your own devices, not the other people.", style = MaterialTheme.typography.bodySmall)
                }
                Switch(checked = s.matrixPrivateReceipts, onCheckedChange = { on ->
                    set(buildJsonObject { put("matrix_private_receipts", on) })
                })
            }
            Section("Rooms")
            Row(verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Text("Mute large rooms by default")
                    Text("New groups with more than 20 members start muted.", style = MaterialTheme.typography.bodySmall)
                }
                Switch(checked = !s.matrixUnmuteLargeRooms, onCheckedChange = { on ->
                    set(buildJsonObject { put("matrix_unmute_large_rooms", !on) })
                })
            }
        }
        "googlechat" -> {
            Section("Session")
            Text(
                "Google Chat runs on your Google account's own session, kept only on this device. To end it, " +
                    "remove the account here, or sign out of the session in your Google Account under " +
                    "Security, Your devices.",
                style = MaterialTheme.typography.bodySmall,
            )
            Section("Sync")
            Text(
                "To keep traffic close to a person's, mux loads the 10 most recent chats at sign-in and up to " +
                    "20 messages of history in each, never sends anything by itself, and never includes Google " +
                    "Chat in broadcasts.",
                style = MaterialTheme.typography.bodySmall,
            )
        }
        "telegram" -> {
            Section("Connection")
            Text(
                "mux keeps Telegram connected with a small ping about once a minute, waking the phone briefly while " +
                    "the screen is off, because Telegram closes a connection after about two minutes of silence.",
                style = MaterialTheme.typography.bodySmall,
            )
            TextButton(onClick = onTelegramSetup) { Text("Telegram app keys…") }
        }
    }

    // The phone settings every network needs to stay connected, only those that fail.
    BackgroundIssues(title = "Background")
}

@Composable
private fun Section(title: String) {
    Spacer(Modifier.height(16.dp))
    Text(title, style = MaterialTheme.typography.titleSmall, color = MaterialTheme.colorScheme.primary)
    Spacer(Modifier.height(4.dp))
}

@Composable
private fun InfoLine(label: String, value: String) {
    Row(Modifier.fillMaxWidth().padding(vertical = 2.dp)) {
        Text(label, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.width(110.dp))
        Text(value, style = MaterialTheme.typography.bodySmall, fontWeight = FontWeight.Medium)
    }
}
