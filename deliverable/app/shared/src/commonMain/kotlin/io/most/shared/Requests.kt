package io.most.shared

import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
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
import androidx.compose.material3.Button
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.Channel.Factory.CONFLATED
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Requests (requests.md): message requests, friend requests and invitations, grouped by network,
// with the actions the core allows for each.

/** One row of the Requests view, as the core's requests.list gives it. */
@Serializable
data class RequestRow(
    val id: String,
    val kind: String = "",
    val network: String = "",
    val accountId: String = "",
    val conversationId: Long = 0,
    val name: String = "",
    val handle: String = "",
    val avatar: String = "",
    val context: String = "",
    val preview: String = "",
    val ts: Long = 0,
    /** The Accept and Decline buttons' labels; empty when most does not offer them. */
    val accept: String = "",
    val decline: String = "",
    val openUrl: String = "",
    val openChat: Boolean = false,
    val dismiss: Boolean = false,
)

@Serializable
data class RequestList(
    val requests: List<RequestRow> = emptyList(),
    val notInContacts: List<RequestRow> = emptyList(),
    val count: Int = 0,
    val notify: Boolean = true,
)

/** The pending requests of [profileId] (null: every profile), as the hub's (requests.md). */
suspend fun Api.requests(profileId: String? = null): RequestList =
    client.request("requests.list", buildJsonObject { profileId?.let { put("profile_id", it) } })

suspend fun Api.answerRequest(id: String, accept: Boolean) {
    client.call(if (accept) "requests.accept" else "requests.decline", buildJsonObject { put("id", id) })
}

suspend fun Api.dismissRequest(id: String) {
    client.call("requests.dismiss", buildJsonObject { put("id", id) })
}

suspend fun Api.refreshRequests() {
    client.call("requests.refresh")
}

suspend fun Api.setRequestsNotify(on: Boolean) {
    client.call("requests.set_notify", buildJsonObject { put("on", on) })
}

/** The events after which Requests reads its list again. */
val RequestEvents = setOf("requests.changed", "request.new", "profiles.changed", "conversation.changed", "conversation.deleted", "core.ready", "account.changed")

/** The networks in the rail's order, then the rest alphabetically (views.md "Channel rail"). */
private val requestNetworkOrder = listOf("whatsapp", "messenger", "telegram", "signal", "gmessages", "discord",
    "instagram", "linkedin", "reddit", "x", "github")

/** Groups rows by network in the rail's order; within a network, newest first. */
fun groupRequests(rows: List<RequestRow>): List<Pair<String, List<RequestRow>>> =
    rows.groupBy { it.network }.entries
        .sortedWith(compareBy({ requestNetworkOrder.indexOf(it.key).let { i -> if (i < 0) requestNetworkOrder.size else i } }, { it.key }))
        .map { (n, list) -> n to list.sortedByDescending { it.ts } }

/**
 * The hub's rows under the rail's Requests filter (requests.md "Requests view"): pending requests in
 * place of the threads, grouped by network, then Not in contacts. The rail stays as it is.
 */
@Composable
fun RequestsList(api: Api, onOpenConversation: (Long, String) -> Unit, modifier: Modifier = Modifier) {
    var list by remember { mutableStateOf<RequestList?>(null) }
    val errors = remember { mutableStateMapOf<String, String>() }
    val busy = remember { mutableStateMapOf<String, Boolean>() }
    val refresh = remember { Channel<Unit>(CONFLATED) }
    val scope = rememberCoroutineScope()
    val uri = androidx.compose.ui.platform.LocalUriHandler.current
    // The active profile's requests; switching profile reads them again (requests.md).
    val profileId = LocalProfiles.current?.scopeId
    LaunchedEffect(api, profileId) {
        launch { api.client.events.collect { if (it.type() in RequestEvents) refresh.trySend(Unit) } }
        refresh.trySend(Unit)
        refresh.receiveAsFlow().collect {
            list = runCatching { api.requests(profileId) }.getOrElse { list ?: RequestList() }
            delay(400)
        }
    }
    fun act(row: RequestRow, block: suspend () -> Unit) {
        if (busy[row.id] == true) return
        busy[row.id] = true
        errors.remove(row.id)
        scope.launch {
            try {
                block()
            } catch (e: Exception) {
                errors[row.id] = e.message ?: "That did not work"
            }
            busy.remove(row.id)
            refresh.trySend(Unit)
        }
    }
    fun actions(row: RequestRow) = RequestActions(
        onAccept = { act(row) { api.answerRequest(row.id, true) } },
        onDecline = { act(row) { api.answerRequest(row.id, false) } },
        onOpenApp = { runCatching { uri.openUri(row.openUrl) } },
        onOpenChat = { onOpenConversation(row.conversationId, row.name) },
        onDismiss = { act(row) { api.dismissRequest(row.id) } },
    )
    val l = list
    LazyColumn(modifier.fillMaxSize()) {
        item(key = "settings") {
            val notify = l?.notify ?: true
            Row(Modifier.fillMaxWidth().padding(start = 16.dp, end = 8.dp, top = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                Text("Notify about new requests", style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(1f))
                Switch(checked = notify, onCheckedChange = { on ->
                    scope.launch { runCatching { api.setRequestsNotify(on) }; refresh.trySend(Unit) }
                })
                TextButton(onClick = { scope.launch { runCatching { api.refreshRequests() } } }) { Text("Refresh") }
            }
        }
        when {
            l == null -> item(key = "loading") { Text("Loading…", modifier = Modifier.padding(16.dp)) }
            l.requests.isEmpty() && l.notInContacts.isEmpty() -> item(key = "empty") {
                Text("No requests. Message requests, friend requests and invitations show here.", modifier = Modifier.padding(16.dp))
            }
            else -> {
                for ((network, rows) in groupRequests(l.requests)) {
                    item(key = "h:$network") { RequestHeader(networkLabel(network), network) }
                    items(rows, key = { it.id }) { row -> RequestItem(api, row, busy[row.id] == true, errors[row.id], actions(row)) }
                }
                if (l.notInContacts.isNotEmpty()) {
                    item(key = "h:contacts") { RequestHeader("Not in contacts", null) }
                    items(l.notInContacts, key = { "c:" + it.id }) { row -> RequestItem(api, row, busy[row.id] == true, errors[row.id], actions(row)) }
                }
            }
        }
    }
}

/** What a request row's buttons and menu do. */
class RequestActions(val onAccept: () -> Unit, val onDecline: () -> Unit, val onOpenApp: () -> Unit,
    val onOpenChat: () -> Unit, val onDismiss: () -> Unit)

/** One action of a request row: its key and its label. */
data class RequestAction(val key: String, val label: String)

/**
 * The actions of a request row (requests.md "Requests view"): one [primary] (Accept where most can
 * accept, otherwise Open in app, otherwise Open chat), at most one [secondary] (Decline, Delete or
 * Ignore, else Dismiss), and everything else in the row's menu, never twice.
 */
data class RequestRowActions(val primary: RequestAction?, val secondary: RequestAction?, val menu: List<RequestAction>)

fun requestRowActions(row: RequestRow): RequestRowActions {
    val all = buildList {
        if (row.accept.isNotBlank()) add(RequestAction("accept", row.accept))
        if (row.decline.isNotBlank()) add(RequestAction("decline", row.decline))
        if (row.openUrl.isNotBlank()) add(RequestAction("open_app", "Open in app"))
        if (row.openChat) add(RequestAction("open_chat", "Open chat"))
        if (row.dismiss) add(RequestAction("dismiss", "Dismiss"))
    }
    fun pick(vararg keys: String) = keys.firstNotNullOfOrNull { k -> all.firstOrNull { it.key == k } }
    val primary = pick("accept", "open_app", "open_chat")
    val secondary = pick("decline", "dismiss")?.takeIf { it != primary }
    return RequestRowActions(primary, secondary, all.filter { it != primary && it != secondary })
}

/**
 * Below this content width a request row puts its actions on a line under the text, so nothing is
 * squeezed: a 360 dp phone with the rail open leaves the list about 304 dp.
 */
val RequestActionsInlineMinWidth = 400.dp

/** Whether a request row of this width keeps its actions beside the text. */
fun requestActionsInline(width: androidx.compose.ui.unit.Dp): Boolean = width >= RequestActionsInlineMinWidth

/** A request action's menu colours: Decline (or Delete, Ignore) is destructive (views.md "Buttons"). */
@Composable
private fun requestMenuColors(key: String) =
    if (key == "decline") destructiveMenuColors() else androidx.compose.material3.MenuDefaults.itemColors()

/** The glyph of a request action, for its menu item and its icon button. */
fun requestActionIcon(key: String): androidx.compose.ui.graphics.vector.ImageVector = when (key) {
    "accept" -> Glyphs.Check
    "decline", "dismiss" -> Glyphs.Close
    "open_app" -> Glyphs.OpenExternal
    else -> Glyphs.Compose
}

@Composable
private fun RequestHeader(title: String, network: String?) {
    Row(Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 16.dp, bottom = 4.dp), verticalAlignment = Alignment.CenterVertically) {
        if (network != null) {
            NetworkIcon(network, 16)
            Spacer(Modifier.width(8.dp))
        }
        Text(title, style = MaterialTheme.typography.titleSmall, color = MaterialTheme.colorScheme.primary)
    }
}

@OptIn(androidx.compose.foundation.ExperimentalFoundationApi::class)
@Composable
private fun RequestItem(api: Api, row: RequestRow, busy: Boolean, error: String?, actions: RequestActions) {
    val title = row.name.ifBlank { "Someone" }
    var menu by remember { mutableStateOf(false) }
    fun run(key: String) = when (key) {
        "accept" -> actions.onAccept()
        "decline" -> actions.onDecline()
        "open_app" -> actions.onOpenApp()
        "open_chat" -> actions.onOpenChat()
        else -> actions.onDismiss()
    }
    val acts = requestRowActions(row)
    val writes = setOf("accept", "decline", "dismiss")
    @Composable
    fun ActionButtons() {
        Row(verticalAlignment = Alignment.CenterVertically) {
            acts.primary?.let { a ->
                val enabled = !busy || a.key !in writes
                if (a.key == "accept") Button(onClick = { run(a.key) }, enabled = enabled,
                    contentPadding = androidx.compose.foundation.layout.PaddingValues(horizontal = 14.dp)) { Text(a.label, maxLines = 1) }
                else OutlinedButton(onClick = { run(a.key) }, enabled = enabled,
                    contentPadding = androidx.compose.foundation.layout.PaddingValues(horizontal = 12.dp)) { Text(a.label, maxLines = 1) }
            }
            acts.secondary?.let { a ->
                IconButton(onClick = { run(a.key) }, enabled = !busy) {
                    Icon(requestActionIcon(a.key), contentDescription = a.label, modifier = Modifier.size(20.dp))
                }
            }
            if (acts.menu.isNotEmpty()) {
                IconButton(onClick = { menu = true }) { Icon(Glyphs.More, contentDescription = "More", modifier = Modifier.size(20.dp)) }
            }
        }
    }
    androidx.compose.foundation.layout.Box {
        androidx.compose.foundation.layout.BoxWithConstraints(Modifier.fillMaxWidth()) {
            // The list's own width, which the rail narrows, not the screen's (views.md "Channel rail").
            val inline = requestActionsInline(maxWidth)
            Column(Modifier.fillMaxWidth()
                .combinedClickable(onClick = { if (row.openChat) actions.onOpenChat() else menu = true }, onLongClick = { menu = true })
                .padding(horizontal = 12.dp, vertical = 8.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    // Only pictures most already holds; a web address would be a request to the network.
                    Avatar(title, row.network, if (row.avatar.startsWith("mxc://")) row.avatar else "", api, size = 40)
                    Spacer(Modifier.width(12.dp))
                    Column(Modifier.weight(1f)) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            NetworkIcon(row.network, 14)
                            Spacer(Modifier.width(6.dp))
                            Text(title, fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                            if (row.ts > 0) FriendlyTime(row.ts, style = MaterialTheme.typography.labelSmall)
                        }
                        val second = row.preview.ifBlank { row.context }
                        if (second.isNotBlank()) {
                            Text(second.replace('\n', ' '), maxLines = if (row.preview.isNotBlank()) 2 else 1, overflow = TextOverflow.Ellipsis,
                                style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                        if (row.preview.isNotBlank() && row.context.isNotBlank()) {
                            Text(row.context, maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.labelSmall,
                                color = MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                    }
                    if (inline) {
                        Spacer(Modifier.width(8.dp))
                        ActionButtons()
                    }
                }
                if (!inline) Row(Modifier.padding(start = 52.dp, top = 2.dp)) { ActionButtons() }
                if (error != null) {
                    Text(error, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall,
                        modifier = Modifier.padding(start = 52.dp, top = 2.dp))
                }
            }
        }
        // The menu holds everything not on the row (a long-press shows it too).
        DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
            for (a in acts.menu) DropdownMenuItem(
                leadingIcon = menuIcon(requestActionIcon(a.key)), colors = requestMenuColors(a.key),
                text = { Text(a.label) }, enabled = !busy || a.key !in writes,
                onClick = { menu = false; run(a.key) })
            if (acts.menu.isEmpty()) {
                // Nothing else to offer: the long-press repeats the row's own actions.
                for (a in listOfNotNull(acts.primary, acts.secondary)) DropdownMenuItem(
                    leadingIcon = menuIcon(requestActionIcon(a.key)), colors = requestMenuColors(a.key),
                    text = { Text(a.label) }, enabled = !busy || a.key !in writes,
                    onClick = { menu = false; run(a.key) })
            }
        }
    }
}
