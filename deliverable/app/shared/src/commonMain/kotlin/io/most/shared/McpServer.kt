package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.Checkbox
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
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
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.put

// The Mux MCP server (mcp-server.md): the settings panel, client access and each
// client's activity chat with its approval cards. Everything goes through Core's mcp.* methods.

@Serializable
data class McpConfig(
    val enabled: Boolean = false,
    val lan: Boolean = false,
    val `interface`: String = "",
    val lanAddress: String = "",
    val availability: String = "foreground",
    val port: Int = 0,
    val scheme: String = "https",
)

@Serializable
data class McpStatus(
    val enabled: Boolean = false,
    val lan: Boolean = false,
    val `interface`: String = "",
    val lanAddress: String = "",
    val availability: String = "foreground",
    val port: Int = 0,
    val scheme: String = "https",
    val active: Boolean = false,
    val listening: List<String> = emptyList(),
    val url: String = "",
    val lanUrl: String = "",
    val fingerprint: String = "",
    val bindError: String = "",
) {
    val config get() = McpConfig(enabled, lan, `interface`, lanAddress, availability, port, scheme)
}

@Serializable
data class McpGrant(
    val profiles: List<String> = emptyList(),
    val networks: List<String> = emptyList(),
    val accounts: List<String> = emptyList(),
    val allAccounts: Boolean = false,
    val scopes: List<String> = emptyList(),
    /** Approval settings per action group; missing groups take the defaults. */
    val policy: Map<String, String> = emptyMap(),
)

@Serializable
data class McpClient(
    val id: String,
    val name: String = "",
    val kind: String = "bearer",
    val grant: McpGrant = McpGrant(),
    val created: String = "",
    val expires: String = "",
    val lastUsed: String = "",
    val revoked: Boolean = false,
    val connected: Boolean = false,
)

@Serializable
data class McpError(val `class`: String = "", val message: String = "")

@Serializable
data class McpProposal(
    val operationId: String,
    val tool: String = "",
    val group: String = "",
    val state: String = "",
    val summary: String = "",
    val detail: JsonElement? = null,
    val profileId: String = "",
    val expires: String = "",
    val error: McpError? = null,
    /** Why the card shows although its group is allowed; such a card offers no Always allow. */
    val reason: String = "",
)

@Serializable
data class McpEntry(
    val id: Long = 0,
    val clientId: String = "",
    val time: String = "",
    val kind: String = "",
    val callId: String = "",
    val tool: String = "",
    val args: JsonElement? = null,
    val result: JsonElement? = null,
    val truncated: Boolean = false,
    val error: McpError? = null,
    val proposal: McpProposal? = null,
    val status: String = "",
    val durationMs: Long = 0,
)

/** An approved event write Core asks the host to perform (mcp-server.md "Reviewed writes"). */
@Serializable
data class McpCalendarWrite(
    val operationId: String,
    val calendarId: String = "",
    val accountName: String = "",
    val accountType: String = "",
    val title: String = "",
    val start: Long = 0,
    val end: Long = 0,
    val zone: String = "",
    val allDay: Boolean = false,
    val location: String = "",
    val description: String = "",
)

/** Performs an approved event write through the platform calendar adapter and answers Core. */
suspend fun Api.mcpPerformCalendarWrite(w: McpCalendarWrite) {
    val write = CalendarHook.write
    val result = if (write == null) null else runCatching {
        write(CalendarDraft(calendarId = w.calendarId, title = w.title, start = w.start, end = w.end, zone = w.zone,
            endZone = w.zone, allDay = w.allDay, location = w.location, description = w.description, alerts = emptyList(),
            accountName = w.accountName, accountType = w.accountType, guests = emptyList()))
    }
    client.call("mcp.calendar.write_done", buildJsonObject {
        put("operation_id", w.operationId)
        put("ok", result?.isSuccess == true)
        result?.getOrNull()?.let { put("event_id", it.eventId) }
        if (result == null) put("error", "unsupported") else result.exceptionOrNull()?.let { put("error", "failed") }
    })
}

@Serializable
data class McpOAuthRequest(val id: String, val appName: String = "", val redirectHost: String = "", val expires: String = "")

@Serializable
data class McpAuditEntry(
    val time: String = "",
    val event: String = "",
    val sessionId: String = "",
    val tool: String = "",
    val outcome: String = "",
    val profileId: String = "",
    val itemCount: Int = 0,
)

@Serializable
data class McpAdded(val client: McpClient, val credential: String = "")

@Serializable
data class McpCredential(val credential: String = "")

@Serializable
data class McpCert(val pem: String = "", val fingerprint: String = "")

// ---- Core calls ----

suspend fun Api.mcpStatus(): McpStatus = client.request("mcp.status")
suspend fun Api.mcpConfigure(cfg: McpConfig): McpStatus =
    client.request("mcp.configure", MostJson.encodeToJsonElement(cfg).jsonObject)
suspend fun Api.mcpBackground(running: Boolean) {
    client.call("mcp.background", buildJsonObject { put("running", running) })
}

@Serializable
data class McpInterface(val name: String = "", val addresses: List<String> = emptyList())

/** Wi-Fi interfaces as Go sees them (Mac); Android supplies its address through [McpPlatformHooks]. */
suspend fun Api.mcpInterfaces(): List<McpInterface> = client.request("mcp.interfaces")
suspend fun Api.mcpClients(): List<McpClient> = client.request("mcp.clients")
suspend fun Api.mcpAddClient(name: String, expiresDays: Int, grant: McpGrant): McpAdded =
    client.request("mcp.client.add", buildJsonObject {
        put("name", name); put("expires_days", expiresDays); put("grant", MostJson.encodeToJsonElement(grant))
    })
suspend fun Api.mcpUpdateClient(id: String, name: String, expiresDays: Int?, grant: McpGrant): McpClient =
    client.request("mcp.client.update", buildJsonObject {
        put("id", id); put("name", name); put("grant", MostJson.encodeToJsonElement(grant))
        expiresDays?.let { put("expires_days", it) }
    })
suspend fun Api.mcpRotate(id: String): McpCredential = client.request("mcp.client.rotate", buildJsonObject { put("id", id) })
suspend fun Api.mcpRevoke(id: String) { client.call("mcp.client.revoke", buildJsonObject { put("id", id) }) }
suspend fun Api.mcpDelete(id: String) { client.call("mcp.client.delete", buildJsonObject { put("id", id) }) }
suspend fun Api.mcpActivity(id: String, before: Long = 0, limit: Int = 100): List<McpEntry> =
    client.request("mcp.activity", buildJsonObject { put("id", id); put("before", before); put("limit", limit) })
suspend fun Api.mcpClearActivity(id: String) { client.call("mcp.activity.clear", buildJsonObject { put("id", id) }) }
suspend fun Api.mcpProposals(id: String): List<McpProposal> = client.request("mcp.proposals", buildJsonObject { put("id", id) })
suspend fun Api.mcpApprove(operationId: String) {
    client.call("mcp.proposal.approve", buildJsonObject { put("operation_id", operationId) })
}

suspend fun Api.mcpSetClientPolicies(id: String, groups: List<String>, decision: String) {
    client.call("mcp.client.policy", buildJsonObject {
        put("id", id)
        put("groups", JsonArray(groups.map { JsonPrimitive(it) }))
        put("decision", decision)
    })
}

/** The groups an MCP client's settings offer: never the phone tools (mcp-server.md "Approval settings"). */
val mcpApprovalGroups = approvalGroups.filter { it.id != "phone" }

fun mcpGroupAllowed(policy: Map<String, String>, group: String): Boolean =
    group != "phone" && approvalDecision(policy, group) == "allow"
suspend fun Api.mcpDecline(operationId: String) {
    client.call("mcp.proposal.decline", buildJsonObject { put("operation_id", operationId) })
}
suspend fun Api.mcpOAuthPending(): List<McpOAuthRequest> = client.request("mcp.oauth.pending")
suspend fun Api.mcpOAuthDecide(id: String, approve: Boolean, name: String, expiresDays: Int, grant: McpGrant) {
    client.call("mcp.oauth.decide", buildJsonObject {
        put("id", id); put("approve", approve); put("name", name); put("expires_days", expiresDays)
        put("grant", MostJson.encodeToJsonElement(grant))
    })
}
suspend fun Api.mcpAudit(): List<McpAuditEntry> = client.request<List<McpAuditEntry>?>("mcp.audit").orEmpty()
suspend fun Api.mcpClearAudit() { client.call("mcp.audit.clear") }
suspend fun Api.mcpCert(): McpCert = client.request("mcp.cert.export")

/** The platform's hooks: Background access and the Wi-Fi address Go cannot read on Android. */
interface McpPlatformHooks {
    /** Whether this platform offers Background access. */
    val backgroundSupported: Boolean

    /** Starts or stops the ongoing notification (Android) or menu bar status (Mac). */
    fun setBackground(on: Boolean)

    /** The current Wi-Fi interface and its private IPv4 address, or null when not on Wi-Fi. */
    fun wifiAddress(): Pair<String, String>?

    /** Whether the system stopped Background access since the user last looked; clears the notice. */
    fun consumeStoppedNotice(): Boolean = false
}

object McpPlatform {
    var hooks: McpPlatformHooks? = null
}

// ---- pure helpers (unit-tested) ----

/** Read domains and actions as the grant editor offers them, with their labels. */
val mcpReadScopes = listOf(
    "accounts" to "Accounts", "chats" to "Chats", "messages" to "Messages", "people" to "People",
    "email" to "Email", "calendar" to "Calendar", "stories" to "Stories", "graph" to "Graph",
    "drafts" to "Drafts", "blasts" to "Blasts",
)
val mcpActionScopes = listOf(
    "drafts.write" to "Save drafts", "chat.send" to "Propose messages", "email.send" to "Propose emails",
    "chats.start" to "Propose new chats", "chat.react" to "Propose reactions", "chat.edit" to "Propose edits",
    "chat.delete" to "Propose deletions", "chat.archive" to "Propose archiving", "chat.reminder" to "Propose reminders",
    "calendar.create" to "Propose events", "blasts.write" to "Propose Blast changes", "blasts.send" to "Propose Blast sends",
)

/** The Inbox row kind of an MCP client's chat; its thread ID is "mcp:<client ID>". */
const val McpClientThreadKind = "mcp_client"

/** Expiry choices in days; -1 never expires. */
val mcpExpiryChoices = listOf(7 to "7 days", 30 to "30 days", 90 to "90 days", -1 to "Never")

/** Whether a proposal still awaits the user. */
fun McpProposal.open(): Boolean = state == "pending"

/** The client row's second line. */
fun mcpClientSubtitle(c: McpClient): String = when {
    c.revoked -> "Revoked"
    c.connected -> "Connected"
    c.lastUsed.isNotEmpty() -> "Last used ${c.lastUsed.take(10)}"
    else -> "Not connected yet"
}

/** A short label of a grant for the client row and review. */
fun mcpGrantSummary(g: McpGrant): String {
    val reads = mcpReadScopes.filter { it.first in g.scopes }.map { it.second }
    val actions = mcpActionScopes.count { it.first in g.scopes }
    return buildString {
        append(if (reads.isEmpty()) "No data" else reads.joinToString(", "))
        if (actions > 0) append(" · $actions action${if (actions == 1) "" else "s"}")
        if (!g.allAccounts) append(" · ${g.accounts.size} account${if (g.accounts.size == 1) "" else "s"}")
    }
}

/** One line for an activity entry, shown collapsed. */
fun mcpEntryLine(e: McpEntry): String = when (e.kind) {
    "connected" -> "Connected"
    "disconnected" -> "Disconnected"
    "request" -> "→ ${e.tool}"
    "response" -> if (e.error != null) "← ${e.tool}: ${e.error.`class`}" else "← ${e.tool}${if (e.durationMs > 0) " · ${e.durationMs} ms" else ""}"
    "proposal" -> "Proposal ${e.proposal?.state ?: e.status}: ${e.proposal?.summary.orEmpty()}"
    else -> e.status.ifEmpty { e.kind }
}

/** The client configuration snippet; the credential goes in an environment variable, never a URL. */
fun mcpClientConfig(url: String): String =
    "{\n  \"type\": \"http\",\n  \"url\": \"$url\",\n  \"headers\": { \"Authorization\": \"Bearer \${MUX_MCP_TOKEN}\" }\n}"

object McpGlyphs {
    /** MCP server: a plug in a socket. */
    val Server = glyph("mcp_server") {
        stroked(1.8f) {
            moveTo(8f, 3f); lineTo(8f, 7.5f)
            moveTo(16f, 3f); lineTo(16f, 7.5f)
            moveTo(5.5f, 7.5f); lineTo(18.5f, 7.5f); lineTo(18.5f, 11f)
            curveTo(18.5f, 14.6f, 15.6f, 17.5f, 12f, 17.5f)
            curveTo(8.4f, 17.5f, 5.5f, 14.6f, 5.5f, 11f); close()
            moveTo(12f, 17.5f); lineTo(12f, 21f)
        }
    }
}

// ---- the server panel ----

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun McpServerScreen(api: Api, onBack: () -> Unit, onOpenClient: (McpClient) -> Unit, onOpenActivityLog: () -> Unit) {
    var status by remember { mutableStateOf(McpStatus()) }
    var clients by remember { mutableStateOf<List<McpClient>>(emptyList()) }
    var oauth by remember { mutableStateOf<List<McpOAuthRequest>>(emptyList()) }
    var error by remember { mutableStateOf<String?>(null) }
    var adding by remember { mutableStateOf(false) }
    var deciding by remember { mutableStateOf<McpOAuthRequest?>(null) }
    var credential by remember { mutableStateOf<Pair<String, String>?>(null) } // name to credential
    var reload by remember { mutableIntStateOf(0) }
    val scope = rememberCoroutineScope()
    val clipboard = LocalClipboardManager.current
    val hooks = McpPlatform.hooks

    LaunchedEffect(api) {
        if (hooks?.consumeStoppedNotice() == true) error = "The system stopped Background access. Turn it on again to keep serving."
    }
    LaunchedEffect(api, reload) {
        runCatching {
            status = api.mcpStatus()
            clients = api.mcpClients()
            oauth = api.mcpOAuthPending()
        }.onFailure { error = it.message }
    }
    LaunchedEffect(api) {
        api.client.events.collect { e ->
            when (e.type()) {
                "mcp.status", "mcp.clients", "mcp.oauth.request" -> reload++
            }
        }
    }
    fun apply(cfg: McpConfig) {
        scope.launch {
            runCatching { api.mcpConfigure(cfg) }
                .onSuccess { status = it; error = null; hooks?.setBackground(it.enabled && it.availability == "background") }
                .onFailure { error = it.message }
        }
    }

    Scaffold(topBar = {
        TopAppBar(title = { Text("MCP server") }, navigationIcon = { BackIconButton(onBack) })
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Text("Serve Mux to MCP clients", style = MaterialTheme.typography.titleMedium)
                    Text(when {
                        !status.enabled -> "Off"
                        status.listening.isNotEmpty() -> "Listening"
                        status.availability == "foreground" -> "On while Mux is open"
                        else -> "On, waiting"
                    }, style = MaterialTheme.typography.bodySmall)
                }
                Switch(status.enabled, onCheckedChange = { apply(status.config.copy(enabled = it)) })
            }
            Text("Each client can use the tools and accounts you grant it. " +
                "A client can keep or forward anything it reads.", style = MaterialTheme.typography.bodySmall)
            error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            if (status.bindError.isNotEmpty()) Text(status.bindError, color = MaterialTheme.colorScheme.error)

            for (req in oauth) Card(Modifier.fillMaxWidth().clickable { deciding = req }) {
                Column(Modifier.padding(12.dp)) {
                    Text("Authorization request", fontWeight = FontWeight.SemiBold)
                    Text("“${req.appName}” (${req.redirectHost}) asks to connect. Tap to review.")
                }
            }

            HorizontalDivider()
            Text("Availability", style = MaterialTheme.typography.titleSmall)
            Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.clickable { apply(status.config.copy(availability = "foreground")) }) {
                RadioButton(status.availability == "foreground", onClick = { apply(status.config.copy(availability = "foreground")) })
                Text("While Mux is open")
            }
            if (hooks?.backgroundSupported == true) Row(verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier.clickable { apply(status.config.copy(availability = "background")) }) {
                RadioButton(status.availability == "background", onClick = { apply(status.config.copy(availability = "background")) })
                Text("Background access, with an ongoing notification and Stop")
            }
            Text("Connection protocol", style = MaterialTheme.typography.titleSmall)
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                FilterChip(status.scheme == "https", onClick = { apply(status.config.copy(scheme = "https")) },
                    label = { Text("HTTPS") })
                FilterChip(status.scheme == "http", onClick = { apply(status.config.copy(scheme = "http")) },
                    enabled = !status.lan, label = { Text("HTTP") })
            }
            Text("HTTP is available only on this device and sends data without encryption.",
                style = MaterialTheme.typography.bodySmall)
            Row(verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Text("LAN access")
                    Text(if (status.lan && status.lanAddress.isNotEmpty()) "${status.`interface`} · ${status.lanAddress}"
                        else "Only this device can connect", style = MaterialTheme.typography.bodySmall)
                }
                Switch(status.lan, enabled = status.scheme == "https", onCheckedChange = { on ->
                    if (!on) apply(status.config.copy(lan = false))
                    else scope.launch {
                        val wifi = hooks?.wifiAddress() ?: runCatching { api.mcpInterfaces() }.getOrDefault(emptyList())
                            .firstOrNull { it.addresses.isNotEmpty() }?.let { it.name to it.addresses.first() }
                        if (wifi == null) error = "Connect to Wi-Fi to allow LAN access"
                        else apply(status.config.copy(lan = true, `interface` = wifi.first, lanAddress = wifi.second))
                    }
                })
            }
            if (status.url.isNotEmpty()) SelectionContainer {
                Column {
                    Text("URL: ${status.url}", fontFamily = FontFamily.Monospace)
                    if (status.lanUrl.isNotEmpty()) Text("LAN URL: ${status.lanUrl}", fontFamily = FontFamily.Monospace)
                }
            }
            if (status.fingerprint.isNotEmpty()) {
                Text("Certificate SHA-256", style = MaterialTheme.typography.titleSmall)
                SelectionContainer { Text(status.fingerprint, fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall) }
                OutlinedButton(onClick = {
                    scope.launch { runCatching { api.mcpCert() }.onSuccess { clipboard.setText(AnnotatedString(it.pem)) } }
                }) { Text("Copy certificate") }
            }

            HorizontalDivider()
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text("Clients", style = MaterialTheme.typography.titleSmall, modifier = Modifier.weight(1f))
                TextButton(onClick = { adding = true }) { Text("Add client") }
            }
            if (clients.isEmpty()) Text("No clients yet.", style = MaterialTheme.typography.bodySmall)
            for (c in clients) McpClientRow(c) { onOpenClient(c) }

            HorizontalDivider()
            SettingsRow("Activity log", "Connections, tool calls and approval decisions", onClick = onOpenActivityLog)
        }
    }

    if (adding) McpGrantDialog(api, title = "Add client", initialName = "", initial = McpGrant(), showExpiry = true,
        confirm = "Add", onDismiss = { adding = false }) { name, days, grant ->
        scope.launch {
            runCatching { api.mcpAddClient(name, days, grant) }
                .onSuccess { adding = false; credential = it.client.name to it.credential; reload++ }
                .onFailure { error = it.message }
        }
    }
    deciding?.let { req ->
        McpGrantDialog(api, title = "Allow “${req.appName}”?", initialName = req.appName, initial = McpGrant(), showExpiry = true,
            confirm = "Allow", dismissLabel = "Decline",
            onDismiss = { scope.launch { runCatching { api.mcpOAuthDecide(req.id, false, "", 0, McpGrant()) }; deciding = null; reload++ } }) { name, days, grant ->
            scope.launch {
                runCatching { api.mcpOAuthDecide(req.id, true, name, days, grant) }.onFailure { error = it.message }
                deciding = null; reload++
            }
        }
    }
    credential?.let { (name, cred) ->
        McpCredentialDialog(name, cred, status.lanUrl.ifEmpty { status.url.ifEmpty { "${status.scheme}://127.0.0.1:${status.port.takeIf { it > 0 } ?: 47630}/mcp" } }) { credential = null }
    }
}

@Composable
private fun McpClientRow(c: McpClient, onClick: () -> Unit) {
    Row(Modifier.fillMaxWidth().clickable(onClick = onClick).padding(vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
        Icon(McpGlyphs.Server, contentDescription = null, modifier = Modifier.size(28.dp))
        Spacer(Modifier.width(12.dp))
        Column(Modifier.weight(1f)) {
            Text(c.name, fontWeight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text("${mcpClientSubtitle(c)} · ${mcpGrantSummary(c.grant)}", style = MaterialTheme.typography.bodySmall,
                maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
    }
}

internal fun McpAuditEntry.activityTitle(): String {
    val action = when (event) {
        "opened" -> "Client connected"
        "call" -> "Tool call"
        "proposal" -> "Approval requested"
        "approved" -> "Approved"
        "auto_approved" -> "Allowed by setting"
        "declined" -> "Declined"
        "expired" -> "Approval expired"
        "executed" -> "Action executed"
        "grant_change" -> "Client access changed"
        "revoked" -> "Client revoked"
        "auth_failure" -> "Authentication failed"
        else -> event.replace('_', ' ').replaceFirstChar { it.uppercase() }.ifBlank { "Server event" }
    }
    return if (tool.isBlank()) action else "$action · $tool"
}

internal fun McpAuditEntry.activityDetails(clientName: String?, timestamp: String): String = listOfNotNull(
    timestamp.takeIf { it.isNotBlank() },
    clientName?.takeIf { it.isNotBlank() },
    outcome.takeIf { it.isNotBlank() }?.let {
        if (it == "ok") "Succeeded" else it.replace('_', ' ').replaceFirstChar(Char::uppercaseChar)
    },
    if (itemCount > 0) "$itemCount ${if (itemCount == 1) "item" else "items"}" else null,
).joinToString(" · ")

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun McpActivityLogScreen(api: Api, onBack: () -> Unit) {
    var entries by remember(api) { mutableStateOf<List<McpAuditEntry>?>(null) }
    var clients by remember(api) { mutableStateOf<Map<String, String>>(emptyMap()) }
    var loading by remember(api) { mutableStateOf(true) }
    var error by remember(api) { mutableStateOf<String?>(null) }
    var confirmingClear by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()

    suspend fun load() {
        loading = true
        error = null
        try {
            entries = api.mcpAudit().takeLast(200).asReversed()
            clients = try { api.mcpClients().associate { it.id to it.name } } catch (e: Exception) {
                e.rethrowCancellation()
                emptyMap()
            }
        } catch (e: Exception) {
            e.rethrowCancellation()
            error = "Couldn’t load the activity log."
        } finally { loading = false }
    }

    LaunchedEffect(api) { load() }
    Scaffold(topBar = {
        TopAppBar(title = { Text("Activity log") }, navigationIcon = { BackIconButton(onBack) })
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize()) {
            val rows = entries
            Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 4.dp),
                verticalAlignment = Alignment.CenterVertically) {
                Text("MCP server", modifier = Modifier.weight(1f), style = MaterialTheme.typography.titleSmall)
                if (!rows.isNullOrEmpty()) TextButton(enabled = !loading, onClick = { confirmingClear = true }) {
                    Text("Clear activity log")
                }
            }
            error?.let { message ->
                Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(message, Modifier.weight(1f), color = MaterialTheme.colorScheme.error)
                    TextButton(enabled = !loading, onClick = { scope.launch { load() } }) { Text("Retry") }
                }
            }
            when {
                rows == null && loading -> Text("Loading…", modifier = Modifier.padding(16.dp))
                rows != null && rows.isEmpty() && error == null -> Text("No MCP server activity yet.", modifier = Modifier.padding(16.dp))
                rows != null -> LazyColumn(Modifier.weight(1f)) {
                    items(rows) { entry ->
                        val ts = goTimeMillis(entry.time)
                        val detail = entry.activityDetails(clients[entry.sessionId],
                            if (ts != null && ts > 0) friendlyTime(ts) else "")
                        Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp)) {
                            Text(entry.activityTitle(), style = MaterialTheme.typography.bodyMedium,
                                maxLines = 2, overflow = TextOverflow.Ellipsis)
                            if (detail.isNotBlank()) Text(detail, style = MaterialTheme.typography.bodySmall,
                                color = MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                        HorizontalDivider()
                    }
                }
            }
        }
    }
    if (confirmingClear) AlertDialog(
        onDismissRequest = { confirmingClear = false },
        title = { Text("Clear MCP server activity log?") },
        text = { Text("This removes all MCP server audit entries on this device. Client chat history stays.") },
        confirmButton = { TextButton(onClick = {
            confirmingClear = false
            loading = true
            scope.launch {
                try {
                    api.mcpClearAudit()
                    entries = null
                    load()
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    error = "Couldn’t clear the activity log."
                    loading = false
                }
            }
        }) { Text("Clear") } },
        dismissButton = { TextButton(onClick = { confirmingClear = false }) { Text("Cancel") } },
    )
}

@Composable
private fun McpCredentialDialog(name: String, credential: String, url: String, onDone: () -> Unit) {
    val clipboard = LocalClipboardManager.current
    AlertDialog(onDismissRequest = {}, title = { Text("Credential for $name") }, text = {
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("This is shown once. Store it in the client's secret store or the MUX_MCP_TOKEN environment variable.")
            if (url.startsWith("https://")) Text("Verify the certificate fingerprint and add the certificate to the client’s trust store.")
            SelectionContainer { Text(credential, fontFamily = FontFamily.Monospace) }
            SelectionContainer { Text(mcpClientConfig(url), fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall) }
        }
    }, confirmButton = {
        TextButton(onClick = { clipboard.setText(AnnotatedString(credential)) }) { Text("Copy credential") }
    }, dismissButton = { TextButton(onClick = onDone) { Text("Done") } })
}

/** Name, expiry, profiles, accounts, read domains and actions. Read-only starts with no data. */
@Composable
fun McpGrantDialog(
    api: Api,
    title: String,
    initialName: String,
    initial: McpGrant,
    showExpiry: Boolean,
    confirm: String,
    dismissLabel: String = "Cancel",
    onDismiss: () -> Unit,
    onConfirm: (name: String, expiresDays: Int, grant: McpGrant) -> Unit,
) {
    var name by remember { mutableStateOf(initialName) }
    var days by remember { mutableIntStateOf(30) }
    var grant by remember { mutableStateOf(initial) }
    var profiles by remember { mutableStateOf<List<Profile>>(emptyList()) }
    var accounts by remember { mutableStateOf<List<Account>>(emptyList()) }
    LaunchedEffect(api) {
        profiles = runCatching { api.profiles().profiles }.getOrDefault(emptyList())
        accounts = runCatching { api.accounts() }.getOrDefault(emptyList())
    }
    fun toggle(list: List<String>, v: String, on: Boolean) = if (on) (list + v).distinct() else list - v
    AlertDialog(onDismissRequest = onDismiss, title = { Text(title) }, text = {
        Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            OutlinedTextField(name, { name = it.take(60) }, label = { Text("Name") }, singleLine = true)
            if (showExpiry) {
                Text("Expires", style = MaterialTheme.typography.titleSmall)
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    for ((d, label) in mcpExpiryChoices) FilterChip(days == d, onClick = { days = d }, label = { Text(label) })
                }
            }
            Text("Profiles", style = MaterialTheme.typography.titleSmall)
            for (p in profiles) CheckRow(p.name.ifEmpty { p.id }, p.id in grant.profiles) { grant = grant.copy(profiles = toggle(grant.profiles, p.id, it)) }
            Text("Accounts", style = MaterialTheme.typography.titleSmall)
            CheckRow("All accounts, including ones added later", grant.allAccounts) { grant = grant.copy(allAccounts = it) }
            if (!grant.allAccounts) for (a in accounts) CheckRow("${networkLabel(a.network)} · ${a.remoteName.ifEmpty { a.id }}", a.id in grant.accounts) {
                grant = grant.copy(accounts = toggle(grant.accounts, a.id, it))
            }
            Text("Can read", style = MaterialTheme.typography.titleSmall)
            for ((s, label) in mcpReadScopes) CheckRow(label, s in grant.scopes) { grant = grant.copy(scopes = toggle(grant.scopes, s, it)) }
            Text("Action access", style = MaterialTheme.typography.titleSmall)
            for ((s, label) in mcpActionScopes) CheckRow(label, s in grant.scopes) { grant = grant.copy(scopes = toggle(grant.scopes, s, it)) }
        }
    }, confirmButton = {
        TextButton(enabled = name.isNotBlank(), onClick = { onConfirm(name.trim(), days, grant) }) { Text(confirm) }
    }, dismissButton = { TextButton(onClick = onDismiss) { Text(dismissLabel) } })
}

@Composable
private fun CheckRow(label: String, checked: Boolean, onChange: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth().clickable { onChange(!checked) }, verticalAlignment = Alignment.CenterVertically) {
        Checkbox(checked, onCheckedChange = onChange)
        Text(label, maxLines = 2, overflow = TextOverflow.Ellipsis)
    }
}

// ---- a client's chat ----

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun McpClientScreen(api: Api, clientId: String, onBack: () -> Unit) {
    var client by remember { mutableStateOf<McpClient?>(null) }
    var entries by remember { mutableStateOf<List<McpEntry>>(emptyList()) }
    var proposals by remember { mutableStateOf<List<McpProposal>>(emptyList()) }
    var expanded by remember { mutableStateOf(setOf<Long>()) }
    var menu by remember { mutableStateOf(false) }
    var editing by remember { mutableStateOf(false) }
    var rotated by remember { mutableStateOf<String?>(null) }
    var confirmRevoke by remember { mutableStateOf(false) }
    var approvals by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    var reload by remember { mutableIntStateOf(0) }
    val scope = rememberCoroutineScope()

    LaunchedEffect(api, clientId, reload) {
        runCatching {
            client = api.mcpClients().firstOrNull { it.id == clientId }
            entries = api.mcpActivity(clientId)
            proposals = api.mcpProposals(clientId).filter { it.open() }
        }.onFailure { error = it.message }
    }
    LaunchedEffect(api, clientId) {
        api.client.events.collect { e ->
            // Approving an event proposal here waits for this screen to write it to the calendar.
            if (e.type() == "mcp.calendar.write") {
                val data = e["data"] as? JsonObject ?: return@collect
                val w = runCatching { MostJson.decodeFromJsonElement<McpCalendarWrite>(data) }.getOrNull() ?: return@collect
                scope.launch { runCatching { api.mcpPerformCalendarWrite(w) } }
                return@collect
            }
            if (e.type() !in setOf("mcp.activity", "mcp.proposal", "mcp.clients")) return@collect
            val data = e["data"] as? JsonObject
            val forClient = data?.get("client_id")?.let { (it as? kotlinx.serialization.json.JsonPrimitive)?.content }
            if (e.type() != "mcp.activity" || forClient == null || forClient == clientId) reload++
        }
    }
    val c = client
    Scaffold(topBar = {
        TopAppBar(title = { Text(c?.name ?: "Client", maxLines = 1, overflow = TextOverflow.Ellipsis) },
            navigationIcon = { BackIconButton(onBack) },
            actions = {
                Box {
                    IconButton(onClick = { menu = true }) { Icon(Glyphs.More, contentDescription = "More") }
                    DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                        if (c != null && !c.revoked) {
                            MenuItem("Edit access", MenuGlyphs.Edit, onClick = { menu = false; editing = true })
                            MenuItem("Tool permissions", MenuGlyphs.Settings, onClick = { menu = false; approvals = true })
                            MenuItem("Rotate credential", MenuGlyphs.Settings, onClick = {
                                menu = false
                                scope.launch { runCatching { api.mcpRotate(clientId) }.onSuccess { rotated = it.credential; reload++ }.onFailure { error = it.message } }
                            })
                            MenuItem("Revoke", MenuGlyphs.Delete, destructive = true, onClick = { menu = false; confirmRevoke = true })
                        }
                        MenuItem("Clear history", MenuGlyphs.Delete, onClick = {
                            menu = false
                            scope.launch { runCatching { api.mcpClearActivity(clientId) }; reload++ }
                        })
                        if (c?.revoked == true) MenuItem("Delete", MenuGlyphs.Delete, destructive = true, onClick = {
                            menu = false
                            scope.launch { runCatching { api.mcpDelete(clientId) }.onSuccess { onBack() } }
                        })
                    }
                }
            })
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize()) {
            if (c != null) Text("${mcpClientSubtitle(c)} · ${mcpGrantSummary(c.grant)}", style = MaterialTheme.typography.bodySmall,
                modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(horizontal = 16.dp)) }
            for (p in proposals) McpApprovalCard(p,
                onApprove = { scope.launch { runCatching { api.mcpApprove(p.operationId) }.onFailure { error = it.message }; reload++ } },
                onDecline = { scope.launch { runCatching { api.mcpDecline(p.operationId) }; reload++ } })
            LazyColumn(Modifier.fillMaxSize(), reverseLayout = true) {
                items(entries, key = { it.id }) { e ->
                    McpEntryRow(e, e.id in expanded) { expanded = if (e.id in expanded) expanded - e.id else expanded + e.id }
                }
            }
        }
    }
    if (editing && c != null) McpGrantDialog(api, "Edit access", c.name, c.grant, showExpiry = true, confirm = "Save",
        onDismiss = { editing = false }) { name, days, grant ->
        scope.launch {
            runCatching { api.mcpUpdateClient(clientId, name, days, grant) }.onFailure { error = it.message }
            editing = false; reload++
        }
    }
    if (approvals && c != null) {
        var saving by remember { mutableStateOf(false) }
        var permissionError by remember { mutableStateOf<String?>(null) }
        fun change(groups: List<String>, decision: String) {
            saving = true
            scope.launch {
                try {
                    api.mcpSetClientPolicies(clientId, groups, decision)
                    client = api.mcpClients().firstOrNull { it.id == clientId }
                    permissionError = null
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    permissionError = e.message
                } finally {
                    saving = false
                }
            }
        }
        AlertDialog(onDismissRequest = { approvals = false },
            title = { Text("Tool permissions for ${c.name}") },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState())) {
                    OutlinedButton(enabled = !saving, onClick = {
                        change(mcpApprovalGroups.map { it.id }, "allow")
                    }) { Text("Allow all") }
                    Text("The client’s access still limits what it can use. Some actions require a safety review.",
                        style = MaterialTheme.typography.bodySmall)
                    permissionError?.let { Text(it, color = MaterialTheme.colorScheme.error) }
                    for (group in mcpApprovalGroups) {
                        Text(group.label, style = MaterialTheme.typography.titleSmall)
                        val allowed = mcpGroupAllowed(c.grant.policy, group.id)
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            FilterChip(allowed, onClick = { change(listOf(group.id), "allow") },
                                enabled = !saving, label = { Text("Allow") })
                            FilterChip(!allowed, onClick = { change(listOf(group.id), "never") },
                                enabled = !saving, label = { Text("Don’t allow") })
                        }
                    }
                }
            },
            confirmButton = { TextButton(onClick = { approvals = false }) { Text("Done") } })
    }
    if (confirmRevoke) AlertDialog(onDismissRequest = { confirmRevoke = false }, title = { Text("Revoke ${c?.name}?") },
        text = { Text("The client is disconnected and its open proposals are cancelled. Its history stays until you delete it.") },
        confirmButton = { TextButton(onClick = { confirmRevoke = false; scope.launch { runCatching { api.mcpRevoke(clientId) }; reload++ } }) { Text("Revoke") } },
        dismissButton = { TextButton(onClick = { confirmRevoke = false }) { Text("Cancel") } })
    rotated?.let { cred -> McpCredentialDialog(c?.name.orEmpty(), cred, "") { rotated = null } }
}

/** The exact action a client proposed, with Send and Decline (mcp-server.md "Reviewed writes"). */
@Composable
fun McpApprovalCard(p: McpProposal, onApprove: () -> Unit, onDecline: () -> Unit) {
    Card(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp)) {
        Column(Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Text("Review: ${p.summary}", fontWeight = FontWeight.SemiBold)
            if (p.reason.isNotBlank()) Text(p.reason, style = MaterialTheme.typography.bodySmall)
            p.detail?.let { d ->
                // Rendered as plain text: every value here may come from the client or other people.
                SelectionContainer { Text(MostJsonPretty.encodeToString(JsonElement.serializer(), d), fontFamily = FontFamily.Monospace,
                    style = MaterialTheme.typography.bodySmall) }
            }
            Text("Expires ${p.expires.take(19).replace('T', ' ')}", style = MaterialTheme.typography.bodySmall)
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Button(onClick = onApprove) { Text("Allow once") }
                OutlinedButton(onClick = onDecline) { Text("Decline") }
            }
        }
    }
}

@Composable
private fun McpEntryRow(e: McpEntry, open: Boolean, onToggle: () -> Unit) {
    Column(Modifier.fillMaxWidth().clickable(onClick = onToggle).padding(horizontal = 16.dp, vertical = 6.dp)) {
        Row {
            Text(e.time.take(19).substringAfter('T'), style = MaterialTheme.typography.bodySmall, fontFamily = FontFamily.Monospace)
            Spacer(Modifier.width(8.dp))
            Text(mcpEntryLine(e), style = MaterialTheme.typography.bodyMedium,
                color = if (e.error != null) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurface,
                maxLines = if (open) Int.MAX_VALUE else 1, overflow = TextOverflow.Ellipsis)
        }
        if (open) SelectionContainer {
            Column {
                e.args?.let { Text("Arguments\n" + MostJsonPretty.encodeToString(JsonElement.serializer(), it), fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall) }
                e.result?.let { Text("Result\n" + MostJsonPretty.encodeToString(JsonElement.serializer(), it), fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall) }
                if (e.truncated) Text("Result truncated", style = MaterialTheme.typography.bodySmall)
                e.error?.let { Text("${it.`class`}: ${it.message}", style = MaterialTheme.typography.bodySmall) }
            }
        }
    }
}

private val MostJsonPretty = kotlinx.serialization.json.Json { prettyPrint = true }
