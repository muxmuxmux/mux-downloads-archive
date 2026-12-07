package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Icon
import androidx.compose.material3.FloatingActionButton
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.layout.heightIn
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AccountsScreen(
    api: Api,
    onBack: () -> Unit,
    onLogin: (String, LoginFlow) -> Unit,
    onTelegramSetup: (Boolean) -> Unit,
    onAccount: (String) -> Unit = {},
    onGlobalSettings: () -> Unit = {},
    onMuxAccount: () -> Unit = {},
) {
    var accounts by remember { mutableStateOf<List<Account>>(emptyList()) }
    var accountsLoaded by remember { mutableStateOf(false) }
    var nets by remember { mutableStateOf<List<NetworkInfo>>(emptyList()) }
    var error by remember { mutableStateOf<String?>(null) }
    var adding by remember { mutableStateOf<NetworkInfo?>(null) }
    var addingBitchat by remember { mutableStateOf(false) }
    var addingLocalSend by remember { mutableStateOf(false) }
    var addingKdeConnect by remember { mutableStateOf(false) }
    var addingMuxAI by remember { mutableStateOf(false) }
    var addingPhoneSource by remember { mutableStateOf<String?>(null) }
    var importAccountId by rememberSaveable { mutableStateOf<String?>(null) }
    // Whether the core has Tracking, which is added from here rather than signed in to (tracking.md).
    var trackingSupported by remember { mutableStateOf(false) }
    // Accounts a sign-in file listed for linking or signing in again (data-exports.md).
    var loginChecklist by remember { mutableStateOf<List<LoginItem>>(emptyList()) }
    val scope = rememberCoroutineScope()

    LaunchedEffect(api) {
        suspend fun load() {
            try {
                accounts = api.accounts()
                accountsLoaded = true
                nets = api.networks().filter { net ->
                    platformCapabilities.linkableNetworks?.contains(net.id) != false
                }
                error = null
                trackingSupported = platformCapabilities.deviceSources && runCatching { api.trackingStatus() }.isSuccess
                loginChecklist = try { pendingLoginChecklist(api.loginsChecklist()) } catch (e: Exception) {
                    e.rethrowCancellation()
                    emptyList()
                }
            } catch (e: Exception) {
                error = e.message
            }
        }
        load()
        api.client.events.collect { evt ->
            if (evt.type() in AccountListEvents || evt.type() in setOf("network.changed", TrackingChangedEvent)) load()
        }
    }

    fun add(net: NetworkInfo) {
        if (net.id == MuxAINetwork) {
            // The mux assistant has its own setup: ChatGPT sign-in or an endpoint (mux-ai.md "Accounts and providers").
            addingMuxAI = true
        } else if (net.needsConfig == "telegram_api_keys") {
            onTelegramSetup(accounts.any { it.network == "telegram" && it.state != "UNCONFIGURED" })
        } else adding = net
    }
    // Email in Graph's Add more sources opens this screen with Add account showing.
    var pickingNetwork by remember { mutableStateOf(AccountsPicker.consume()) }
    val netById = nets.associateBy { it.id }
    val unavailableSetup = unavailableMacAccountSetup(platformCapabilities.macSystemSources, netById["gmessages"])
    // Google Photos opens its settings page; every other account its account settings.
    fun open(acc: Account) {
        if (acc.importedPlaceholder) {
            if (acc.network == MacMessagesNetwork && platformCapabilities.macSystemSources && SystemSourcesHook.sync != null) {
                onAccount(setupAccountId(acc.network))
            } else netById[acc.network]?.let(::add)
            return
        }
        if (acc.network == GPhotosNetwork) AppNavigation.request(NavRequest.Settings(SettingsSection.GooglePhotos.key))
        else onAccount(acc.id)
    }

    val callAccess by CallHistoryHook.access.collectAsState()
    val smsAccess by PhoneSmsHook.access.collectAsState()
    val arrivalsAccess by ArrivalsHook.access.collectAsState()
    val calendarAccess by CalendarHook.access.collectAsState()
    val phoneSetup = buildSet {
        if (!platformCapabilities.deviceSources) return@buildSet
        if (callHistoryPromptShown(callAccess)) add(PhoneNetwork)
        if (smsAccess == PhoneSmsAccess.Off || smsAccess == PhoneSmsAccess.NeedsAccess) add(PhoneSmsNetwork)
        if (arrivalsPromptShown(arrivalsAccess)) add(ArrivalsNetwork)
        if (calendarAccess == CalendarAccess.NotGranted) add("androidcalendar")
    }
    LaunchedEffect(phoneSetup) {
        if (addingPhoneSource?.let { it !in phoneSetup } == true) addingPhoneSource = null
    }
    val nativeStates by SystemSourcesHook.states.collectAsState()
    val systemSetup = SystemSourcesHook.sync.takeIf { platformCapabilities.macSystemSources }
    val nativeNetworks = if (systemSetup == null) emptySet() else nativeMacNetworks
    val sourceSetup = buildMap<String, () -> Unit> {
        if (BitchatHook.requestPermissions != null) put("bitchat") { addingBitchat = true }
        if (LocalSendHook.available) put("localsend") { addingLocalSend = true }
        if (KdeConnectHook.available) put("kdeconnect") { addingKdeConnect = true }
        if (trackingSupported) put(TrackingNetwork) {
            scope.launch {
                try { api.trackingSet(enabled = true); error = null }
                catch (e: Exception) { e.rethrowCancellation(); error = e.message }
            }
        }
        if (systemSetup != null) for (source in nativeNetworks) put(source) {
            if (source == MacMessagesNetwork) onAccount(setupAccountId(source)) else systemSetup(source)
        }
        for (source in phoneSetup) put(source) { addingPhoneSource = source }
    }
    val layout = remember(accounts, nativeStates) { accountsLayout(accountsWithNativeSetup(accounts, nativeStates)) }
    val choices = accountSetupChoices(accounts, netById.keys + sourceSetup.keys, sourceSetup.keys,
        phoneSetup + (nativeNetworks - nativeStates.keys),
        unavailable = unavailableSetup)
        .filterNot { it.network == GPhotosNetwork || it.network in nativeStates }
    Scaffold(
        topBar = { TopAppBar(title = { Text("Accounts") }, navigationIcon = { BackIconButton(onBack) }) },
        floatingActionButton = {
            FloatingActionButton(onClick = { pickingNetwork = true }) {
                Icon(Glyphs.Add, contentDescription = "Add account")
            }
        },
    ) { padding ->
        LazyColumn(Modifier.padding(padding).fillMaxSize(), contentPadding = PaddingValues(bottom = 88.dp)) {
            item(key = "background") { BackgroundIssues() }
            item(key = "global-settings") {
                SettingsRow(SettingsSection.AccountsGlobal.title, SettingsSection.AccountsGlobal.summary,
                    icon = MenuGlyphs.Settings, onClick = onGlobalSettings)
            }
            item(key = "mux-account") {
                SettingsRow("Mux", "Import and export archives",
                    icon = if (NetworkLogos.colour) MuxLogo else networkGlyph(MuxAINetwork),
                    iconTint = if (NetworkLogos.colour) Color.Unspecified else MaterialTheme.colorScheme.onSurface,
                    onClick = onMuxAccount)
            }
            if (loginChecklist.isNotEmpty()) {
                item(key = "login-checklist") { AccountsGroupHeading("Finish setting up this device") }
                val plan = loginChecklistPlan(loginChecklist, accounts, nowMillis())
                items(plan, key = { "login:${it.item.network}:${it.item.account}" }) { step ->
                    val row = step.item
                    val net = netById[row.network]
                    // One tap: the recommended sign-in, or the network's own setup when it needs one first.
                    val signIn: (() -> Unit)? = net?.takeIf { step.canSignIn }?.let { n ->
                        val flow = loginChecklistFlow(n)
                        if (n.needsConfig.isNotEmpty() || n.id == MuxAINetwork || flow == null) { { add(n) } }
                        else { { onLogin(n.id, flow) } }
                    }
                    LoginChecklistRow(row, step.waitUntilMs, waitingForMeta = !step.canSignIn && row.network in MetaLoginNetworks,
                        onSignIn = signIn,
                        onDismiss = {
                            scope.launch {
                                try { loginChecklist = pendingLoginChecklist(api.loginsChecklistDismiss(row)) }
                                catch (e: Exception) { e.rethrowCancellation(); error = e.message }
                            }
                        })
                }
            }
            error?.let { e -> item(key = "error") { Text(e, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(horizontal = 16.dp)) } }
            if (nets.isEmpty()) item(key = "starting") { Text("Starting networks…", modifier = Modifier.padding(16.dp)) }
            for (net in nets.filter { it.startError.isNotBlank() }) item(key = "start:${net.id}") {
                IssueRow("${net.displayName.ifBlank { accountNetworkLabel(net.id) }} failed to start")
            }
            for (group in AccountGroup.entries) {
                val members = layout.groups[group] ?: continue
                item(key = "group:${group.name}") { AccountsGroupHeading(group.title) }
                items(members, key = { "acct:${it.id}" }) { acc ->
                    AccountListRow(acc, nativeState = nativeStates[acc.network],
                        unavailable = unavailableSetup[acc.network].takeIf { acc.importedPlaceholder },
                        onClick = { open(acc) })
                }
            }
            if (layout.groups.isEmpty() && nets.isNotEmpty()) item(key = "empty") {
                Text("No saved accounts",
                    modifier = Modifier.padding(16.dp), color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            item(key = "group:imports") { AccountsGroupHeading("Imports") }
            items(layout.imports, key = { "import:${it.owner.id}" }) { entry ->
                val owner = entry.owner
                if (entry.provider == GPhotosNetwork) {
                    AccountImportEntry("Takeout import", entry.ownerLabel, icon = { NetworkIcon(GPhotosNetwork, 20) }, onOpen = { open(owner) })
                } else {
                    FileImportRow(api, owner, entry.provider, entry.ownerLabel) { importAccountId = owner.id }
                }
            }

        }
    }
    if (pickingNetwork) ModalBottomSheet(onDismissRequest = { pickingNetwork = false }) {
        LazyColumn(contentPadding = PaddingValues(bottom = 24.dp), modifier = Modifier.heightIn(max = 520.dp)) {
            item { Text("Add account", style = MaterialTheme.typography.titleLarge, modifier = Modifier.padding(16.dp)) }
            items(choices, key = { it.network }) { choice ->
                val net = netById[choice.network]
                val setup = sourceSetup[choice.network]
                AccountSetupPickerRow(choice, enabled = setup != null || net?.let { it.running || it.needsConfig.isNotBlank() } == true,
                    restoreAccess = choice.network in phoneSetup && choice.accountCount > 0) {
                    pickingNetwork = false
                    if (setup != null) setup() else if (net != null) add(net)
                }
            }
            if (choices.isEmpty()) item { Text("No networks available", modifier = Modifier.padding(16.dp)) }
        }
    }
    addingPhoneSource?.takeIf { it in phoneSetup }?.let { network ->
        ModalBottomSheet(onDismissRequest = { addingPhoneSource = null }) {
            when (network) {
                PhoneNetwork -> CallHistoryPrompt()
                PhoneSmsNetwork -> PhoneSmsPrompt()
                ArrivalsNetwork -> ArrivalsPrompt()
                "androidcalendar" -> PhoneCalendarCard()
                else -> Unit
            }
        }
    }
    adding?.let { net ->
        SignInSheet(net, hasAccount = accounts.any { it.network == net.id && it.state != "UNCONFIGURED" }, onDismiss = { adding = null }, onPick = { flow ->
            adding = null
            onLogin(net.id, flow)
        })
    }
    if (addingBitchat) BitchatSetupSheet(api, onDismiss = { addingBitchat = false }, onAdded = { addingBitchat = false })
    if (addingLocalSend) LocalSendSetupSheet(api, onDismiss = { addingLocalSend = false }, onAdded = { addingLocalSend = false })
    if (addingKdeConnect) KdeConnectSetupSheet(api, onDismiss = { addingKdeConnect = false }, onAdded = { addingKdeConnect = false })
    if (addingMuxAI) MuxAISetupSheet(api, onDismiss = { addingMuxAI = false }, onAdded = { conversationId ->
        addingMuxAI = false
        AppNavigation.request(NavRequest.Conversation(conversationId, MuxAIName))
    })
    val importOwner = layout.imports.firstOrNull { it.owner.id == importAccountId }?.owner
    LaunchedEffect(importAccountId, importOwner, accountsLoaded) {
        if (accountsLoaded && importOwner == null) importAccountId = null
    }
    if (importOwner != null) {
        val network = fileImportNetwork(importOwner.network)
        if (network != null) ModalBottomSheet(onDismissRequest = { importAccountId = null }) {
            FileImportPanel(api, importOwner.id, network, legacy = isLegacyFileImport(importOwner.network),
                accountName = importOwner.remoteName, onDone = { importAccountId = null })
        }
    }
}

@Composable
internal fun AccountSetupPickerRow(choice: AccountSetupChoice, enabled: Boolean, restoreAccess: Boolean, onClick: () -> Unit) {
    val canOpen = enabled && choice.unavailable == null
    Row(Modifier.fillMaxWidth().heightIn(min = 56.dp).clickable(enabled = canOpen, onClick = onClick)
        .padding(horizontal = 16.dp, vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
        NetworkIcon(choice.network, 24)
        Spacer(Modifier.width(12.dp))
        Column(Modifier.weight(1f)) {
            Text(if (choice.network == "gmessages" && choice.unavailable != null) "Google Messages" else accountNetworkLabel(choice.network),
                color = if (canOpen) MaterialTheme.colorScheme.onSurface else MaterialTheme.colorScheme.onSurfaceVariant)
            choice.unavailable?.let { Text(it, style = MaterialTheme.typography.bodySmall) }
            if (restoreAccess) Text("Restore access", style = MaterialTheme.typography.bodySmall)
        }
        Text(choice.accountCount.toString(), color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

@Composable
private fun AccountsGroupHeading(title: String) {
    Text(title, style = MaterialTheme.typography.titleSmall,
        modifier = Modifier.padding(start = 16.dp, top = 16.dp, bottom = 4.dp).semantics { heading() })
}

/** An indicator's colour: red or amber. */
private fun indicatorColor(level: HealthLevel): Color = Health(level, "").color

/** An account row opens its details and shows its current status. */
@Composable
internal fun AccountListRow(acc: Account, nativeState: String?, unavailable: String?, onClick: () -> Unit) {
    val health = accountHealth(acc)
    // An address book shows what it last synced (contacts.md), not "Connected".
    val synced = acc.kind == "contacts" && health.level == HealthLevel.Good && acc.stateMessage.isNotBlank()
    val status = buildList {
        add(accountNetworkLabel(acc.network))
        if (unavailable == null) add(if (acc.importedPlaceholder) "Needs sign-in" else
            nativeState?.let { systemSourceSummary(acc.network, it) } ?: if (synced) acc.stateMessage else health.label)
        if (acc.prefs.muted) add("muted")
    }.joinToString(" · ")
    val name = when {
        acc.network == "gmessages" && acc.prefs.label.isBlank() -> "Google Messages (SMS/RCS)"
        acc.network == GPhotosNetwork -> "Google Photos"
        acc.network == PhoneSmsNetwork && acc.prefs.label.isBlank() -> if (unavailable == null) "On this phone" else "Phone SMS"
        else -> accountDisplayName(acc)
    }
    Row(Modifier.fillMaxWidth().heightIn(min = 56.dp).clickable(enabled = unavailable == null, onClickLabel = "Open account settings", onClick = onClick)
        .padding(horizontal = 16.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically) {
        NetworkIcon(acc.network, 20)
        Spacer(Modifier.width(14.dp))
        Column(Modifier.weight(1f)) {
            Text(name, style = MaterialTheme.typography.bodyLarge, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Row(verticalAlignment = Alignment.CenterVertically) {
                val level = when {
                    nativeState == null -> health.level
                    systemSourceBusy(nativeState) -> HealthLevel.Busy
                    nativeState in setOf("ready", "limited", "catching_up") -> HealthLevel.Good
                    else -> HealthLevel.Bad
                }
                level.takeIf { it == HealthLevel.Bad || it == HealthLevel.Busy }?.let {
                    Spacer(Modifier.size(8.dp).clip(CircleShape).background(indicatorColor(it)))
                    Spacer(Modifier.width(6.dp))
                }
                Text(status, style = MaterialTheme.typography.bodySmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
                    color = if (level == HealthLevel.Bad) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
            }
            unavailable?.let { Text(it, style = MaterialTheme.typography.bodySmall) }
        }
        if (unavailable == null) Icon(SettingsGlyphs.Chevron, contentDescription = null,
            modifier = Modifier.size(20.dp), tint = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

/** A short warning line for a network that failed to start. */
@Composable
private fun IssueRow(text: String) {
    Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 2.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(text, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall, modifier = Modifier.weight(1f))
    }
}

/** The name an account goes by: the user's label, else the network's account name. */
fun accountDisplayName(acc: Account): String =
    acc.prefs.label.ifBlank { acc.remoteName.ifBlank { acc.id.substringAfter(':') } }

/**
 * A network's sign-in methods (login-and-health.md "Sign-in methods"): the recommended one first,
 * marked, with its reason, and the network's warnings.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SignInSheet(
    net: NetworkInfo,
    hasAccount: Boolean,
    onDismiss: () -> Unit,
    onPick: (LoginFlow) -> Unit,
    messengerReconnect: Boolean = false,
    signedInFlow: String? = null,
) {
    // Telegram's bot-token and manual-session flows are not personal-account logins.
    val flows = net.flows.filterNot {
        net.id == "telegram" && it.id in setOf("bot", "manual")
    }
        .filter { !messengerReconnect || it.id in messengerBrowserFlowIds }
        .sortedWith(compareByDescending<LoginFlow> { it.id == signedInFlow }.thenByDescending { it.recommended })
    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp).padding(bottom = 24.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                NetworkIcon(net.id, 20)
                Spacer(Modifier.width(10.dp))
                Text(if (messengerReconnect) "Reconnect Messenger" else "Add ${net.displayName} account",
                    style = MaterialTheme.typography.titleMedium)
            }
            Spacer(Modifier.height(8.dp))
            if (messengerReconnect) Text(
                "Continue with the linked account on the provider page. If it’s already signed in here, you can confirm that sign-in.",
                style = MaterialTheme.typography.bodySmall,
            )
            if (hasAccount && !messengerReconnect) Text(
                "Use this for a different ${net.displayName} account. Logging in the same account again replaces this " +
                    "device's link to it and keeps its chats.",
                style = MaterialTheme.typography.bodySmall,
            )
            if (!messengerReconnect && net.id in setOf("whatsapp", "messenger", "instagram")) Text(
                "Each login is a new linked session. Add Meta accounts one at a time, days apart.",
                style = MaterialTheme.typography.bodySmall,
            )
            if (net.id == "gmessages") Text(
                "Pairing Google Messages may end another active web session (for example Beeper's). " +
                    "Only pair after you decided where Google Messages should run.",
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error,
            )
            if (net.id == "googlechat") Text(
                GoogleChatAccountWarning, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error,
            )
            if (net.id == "signal") Text(
                "mux links as one of your Signal devices, like Signal Desktop; Signal stays on your phone. " +
                    "On your phone, open Signal → Settings → Linked devices → Link a new device, and scan the code. " +
                    "Signal allows up to 5 linked devices.",
                style = MaterialTheme.typography.bodySmall,
            )
            if (!net.running) Text("${net.displayName} is still starting.", style = MaterialTheme.typography.bodySmall)
            for (flow in flows) {
                Card(Modifier.fillMaxWidth().padding(top = 8.dp).clickable(enabled = net.running) { onPick(flow) }) {
                    Column(Modifier.padding(12.dp)) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Text(flow.name, fontWeight = FontWeight.SemiBold, modifier = Modifier.weight(1f))
                            if (flow.id == signedInFlow || flow.recommended) Text(
                                if (flow.id == signedInFlow) "Already signed in" else "Recommended",
                                style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.primary,
                            )
                        }
                        if (flow.id != signedInFlow && flow.recommended && flow.reason.isNotBlank()) Text(flow.reason, style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.primary)
                        if (flow.description.isNotBlank()) Text(flow.description, style = MaterialTheme.typography.bodySmall)
                    }
                }
            }
        }
    }
}

/**
 * An account's title and subtitle. Google Messages carries SMS and RCS; the Google account it is
 * paired through is only a subtitle, so it does not read as an email account.
 */
fun accountTitle(acc: Account): Pair<String, String> {
    val name = acc.remoteName.ifBlank { acc.id.substringAfter(':') }
    return when (acc.network) {
        "gmessages" -> "Google Messages (SMS/RCS)" to if (name.isNotBlank()) "paired via $name" else ""
        else -> "${networkLabel(acc.network)} · $name" to ""
    }
}

enum class HealthLevel { Good, Busy, Bad, Unknown }

/** A health badge: its colour, its words, and whether logging in again is the fix. */
data class Health(val level: HealthLevel, val label: String, val relogin: Boolean = false) {
    val color: Color
        get() = when (level) {
            HealthLevel.Good -> Color(0xFF2E9E5B)
            HealthLevel.Busy -> Color(0xFFE0A100)
            HealthLevel.Bad -> Color(0xFFD03A2F)
            HealthLevel.Unknown -> Color(0xFF888888)
        }
}

/** Maps a bridgev2 BridgeState (or a native source's state) to its badge (login-and-health.md). */
fun healthOf(state: String): Health = when (state) {
    "CONNECTED", "RUNNING" -> Health(HealthLevel.Good, "Connected")
    "BACKFILLING" -> Health(HealthLevel.Good, "Connected, syncing history")
    "CONNECTING", "STARTING", "" -> Health(HealthLevel.Busy, "Connecting")
    "TRANSIENT_DISCONNECT" -> Health(HealthLevel.Busy, "Reconnecting")
    "BRIDGE_UNREACHABLE" -> Health(HealthLevel.Busy, "Waiting for the network")
    // An IRC connection closed while most is not open (irc.md "Battery and connection").
    "PAUSED" -> Health(HealthLevel.Unknown, "Paused while mux is closed")
    "BAD_CREDENTIALS" -> Health(HealthLevel.Bad, "Logged out by the network", relogin = true)
    // A working account whose sign-in lacks new permissions (github.md "New permissions").
    "NEEDS_REAUTH" -> Health(HealthLevel.Bad, "Needs new permissions", relogin = true)
    "LOGGED_OUT" -> Health(HealthLevel.Bad, "Logged out", relogin = true)
    "UNCONFIGURED" -> Health(HealthLevel.Bad, "Not set up")
    "UNKNOWN_ERROR" -> Health(HealthLevel.Bad, "Error")
    "CONTACTS_OFF" -> Health(HealthLevel.Bad, "Contacts access off")
    "ACCESS_OFF" -> Health(HealthLevel.Bad, "Access off")
    "SMS_STANDBY" -> Health(HealthLevel.Unknown, "Standby · Google Messages connected")
    else -> Health(HealthLevel.Unknown, state.lowercase().replace('_', ' ').replaceFirstChar { it.uppercase() })
}

/** Telegram app keys: the user creates them at my.telegram.org; most never creates them (safety.md). */
internal fun telegramSignInNetwork(networks: List<NetworkInfo>): NetworkInfo? =
    networks.firstOrNull { it.id == "telegram" && it.running && it.needsConfig.isBlank() }
        ?.let { network ->
            network.copy(flows = network.flows.filter { it.id == "phone" || it.id == "qr" })
                .takeIf { it.flows.isNotEmpty() }
        }

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun TelegramSetupScreen(
    api: Api, onDone: () -> Unit, hasAccount: Boolean = false, onSignIn: ((LoginFlow) -> Unit)? = null,
) {
    var apiId by remember { mutableStateOf("") }
    var apiHash by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    var saved by remember { mutableStateOf(false) }
    var signIn by remember { mutableStateOf<NetworkInfo?>(null) }
    val scope = rememberCoroutineScope()
    Scaffold(topBar = {
        TopAppBar(title = { Text("Set up Telegram") }, navigationIcon = { BackIconButton(onDone) })
    }) { padding ->
        Column(Modifier.padding(padding).padding(16.dp).verticalScroll(rememberScrollState())) {
            Text(
                "1. Open my.telegram.org in a browser and log in with your phone number.\n" +
                    "2. Choose \"API development tools\" and create an app (any name, platform Android).\n" +
                    "3. Copy the api_id and api_hash here. They stay on this device.",
            )
            Spacer(Modifier.height(12.dp))
            if (!saved) {
                OutlinedTextField(apiId, { apiId = it.filter(Char::isDigit) }, label = { Text("api_id") }, singleLine = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number), modifier = Modifier.fillMaxWidth())
                OutlinedTextField(apiHash, { apiHash = it.trim() }, label = { Text("api_hash") }, singleLine = true, modifier = Modifier.fillMaxWidth())
            } else Text("App keys saved. Continue to sign in to your Telegram account.")
            error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            Spacer(Modifier.height(12.dp))
            Button(enabled = !busy && (saved || apiId.toIntOrNull()?.let { it > 0 } == true && apiHash.length >= 16), onClick = {
                busy = true
                scope.launch {
                    try {
                        error = null
                        if (!saved) {
                            api.configureTelegram(apiId.toInt(), apiHash)
                            saved = true
                            apiId = ""
                            apiHash = ""
                        }
                        if (onSignIn == null) onDone()
                        else {
                            signIn = telegramSignInNetwork(api.networks())
                            if (signIn == null) error = "Telegram sign-in is unavailable. Try again."
                        }
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        error = e.message ?: "Telegram setup could not finish."
                    } finally {
                        busy = false
                    }
                }
            }) {
                Text(when {
                    busy -> "Starting Telegram…"
                    saved -> "Continue to sign in"
                    else -> "Save"
                })
            }
        }
    }
    if (onSignIn != null) signIn?.let { network ->
        SignInSheet(network, hasAccount, onDismiss = onDone, onPick = onSignIn)
    }
}

@Composable
private fun LoginChecklistRow(
    item: LoginItem, waitUntilMs: Long?, waitingForMeta: Boolean, onSignIn: (() -> Unit)?, onDismiss: () -> Unit,
) {
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp)) {
        Text(listOf(accountNetworkLabel(item.network), item.label).filter { it.isNotBlank() }.joinToString(" · "),
            maxLines = 1, overflow = TextOverflow.Ellipsis)
        Text(loginChecklistSummary(item), style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant)
        if (waitingForMeta) {
            Text(if (waitUntilMs != null) "Available ${metaWaitLabel(waitUntilMs, nowMillis())}, a few days after the last Meta account."
                else "Available a few days after the Meta account above is linked.",
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Row {
            if (onSignIn != null) TextButton(onClick = onSignIn) { Text("Sign in") }
            TextButton(onClick = onDismiss) { Text("Dismiss") }
        }
    }
}

