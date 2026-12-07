package io.most.shared

import androidx.compose.foundation.clickable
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
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FloatingActionButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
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

// Broadcast dispatch records (outbound.md "Broadcasts") and one-off broadcast history.

@Serializable
data class BroadcastChannel(
    val conversationId: Long = 0,
    val network: String = "",
    val accountId: String = "",
    val kind: String = "",
    val title: String = "",
    val lastActivityTs: Long = 0,
    val lastSentTs: Long = 0,
    val routeId: String = "",
    val address: String = "",
    val accountLabel: String = "",
)

@Serializable
data class UnavailableBroadcastChannel(val network: String = "", val reason: String = "")

@Serializable
data class BroadcastPreviewRecipient(
    val threadId: String,
    val kind: String = "person",
    val personId: Long? = null,
    val name: String = "",
    val avatar: String = "",
    val channels: List<BroadcastChannel> = emptyList(),
    val conversationId: Long = 0,
    val network: String = "",
    val accountId: String = "",
    val text: String = "",
    val eligible: Boolean = false,
    val reason: String = "",
    val preferredConversationId: Long? = null,
    val routeId: String = "",
    val preferredRouteId: String = "",
    val unavailableChannels: List<UnavailableBroadcastChannel> = emptyList(),
)

@Serializable
data class BroadcastRecipient(
    val id: Long,
    val conversationId: Long = 0,
    val network: String = "",
    val name: String = "",
    val text: String = "",
    val status: String = "queued",
    val error: String = "",
    val sentTs: Long = 0,
    val itemStatus: String = "",
    val itemError: String = "",
    val itemNativeId: String = "",
)

@Serializable
data class Broadcast(
    val id: Long,
    val bodyTemplate: String = "",
    val createdTs: Long = 0,
    val status: String = "",
    val total: Int = 0,
    val queued: Int = 0,
    val sent: Int = 0,
    val failed: Int = 0,
    val cancelled: Int = 0,
    val attention: Int = 0,
    val recipients: List<BroadcastRecipient> = emptyList(),
    val blastGroupId: Long = 0,
)

suspend fun Api.broadcasts(): List<Broadcast> = client.request("broadcast.list")
suspend fun Api.broadcast(id: Long): Broadcast = client.request("broadcast.get", buildJsonObject { put("broadcast_id", id) })
suspend fun Api.retryBroadcast(id: Long): Broadcast = client.request("broadcast.retry", buildJsonObject { put("broadcast_id", id) })
suspend fun Api.stopBroadcast(id: Long): Broadcast = client.request("broadcast.stop", buildJsonObject { put("broadcast_id", id) })

private fun broadcastProgress(b: Broadcast): String = buildString {
    append("${b.sent} of ${b.total} sent")
    if (b.failed > 0) append(" · ${b.failed} failed")
    if (b.queued > 0) append(" · ${b.queued} waiting")
    if (b.cancelled > 0) append(" · ${b.cancelled} stopped")
}

/** The Broadcasts screen: past broadcasts with their progress, and New broadcast. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun BroadcastsScreen(api: Api, onBack: () -> Unit, onNew: () -> Unit, onOpen: (Long) -> Unit, onOpenBlast: (Long) -> Unit) {
    val blasts = rememberBlastGroups(api)
    var list by remember { mutableStateOf<List<Broadcast>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    val refresh = remember { Channel<Unit>(CONFLATED) }
    LaunchedEffect(api) {
        launch { api.client.events.collect { if (it.type() == "broadcasts.changed" || it.type() == "item.changed") refresh.trySend(Unit) } }
        refresh.trySend(Unit)
        refresh.receiveAsFlow().collect {
            try { list = api.broadcasts().filter { it.blastGroupId == 0L }; error = null } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
            delay(500)
        }
    }
    Scaffold(topBar = {
        TopAppBar(title = { Text("Broadcasts") }, navigationIcon = { BackIconButton(onBack) })
    }, floatingActionButton = {
        FloatingActionButton(onClick = onNew) { Icon(Glyphs.Add, contentDescription = "New broadcast", modifier = Modifier.size(24.dp)) }
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize()) {
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(12.dp)) }
            val l = list
            when {
                l == null -> Text("Loading…", modifier = Modifier.padding(16.dp))
                l.isEmpty() && blasts.isEmpty() -> Text("No broadcasts yet.", modifier = Modifier.padding(16.dp))
                else -> LazyColumn(Modifier.fillMaxSize()) {
                    if (blasts.isNotEmpty()) {
                        item(key = "blasts") { SectionLabel("Saved Blasts") }
                        items(blasts, key = { "blast:${it.id}" }) { b -> BlastHubRow(b, api) { onOpenBlast(b.id) } }
                    }
                    if (l.isNotEmpty()) item(key = "history") { SectionLabel("History") }
                    items(l, key = { "history:${it.id}" }) { b ->
                        Column(Modifier.fillMaxWidth().clickable { onOpen(b.id) }.padding(horizontal = 16.dp, vertical = 12.dp)) {
                            Text(b.bodyTemplate.replace('\n', ' '), maxLines = 1, overflow = TextOverflow.Ellipsis, fontWeight = FontWeight.Medium)
                            Text("${friendlyTime(b.createdTs, MinuteClock.now)} · ${broadcastProgress(b)}", style = MaterialTheme.typography.bodySmall,
                                color = MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                        HorizontalDivider(thickness = 0.5.dp)
                    }
                }
            }
        }
    }
}

internal fun blastRouteLabel(c: BroadcastChannel?, network: String): String {
    val base = networkLabel(network)
    if (c == null) return base
    return when {
        c.kind == "email_thread" && c.title.isNotBlank() -> "$base · ${c.title}"
        c.accountId.isNotBlank() && network in EmailNetworks -> "$base · ${c.accountId.substringAfter(':')}"
        else -> base
    }
}

private fun recipientStatus(r: BroadcastRecipient): Pair<String, Boolean> = when {
    r.status == "sent" && r.itemStatus == "failed" -> "Failed: ${r.itemError.ifBlank { "the network refused it" }}" to true
    r.status == "sent" && (r.itemStatus == "pending" || r.itemStatus == "retrying") -> "Sending" to false
    r.status == "sent" -> "Sent ${friendlyTime(r.sentTs, MinuteClock.now)}" to false
    r.status == "failed" -> "Failed: ${r.error}" to true
    r.status == "sending" -> "Sending" to false
    r.status == "cancelled" -> "Stopped" to false
    else -> "Waiting" to false
}

/** One broadcast: every recipient's status, Retry failed and Stop. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun BroadcastScreen(api: Api, broadcastId: Long, onBack: () -> Unit, onOpenConversation: (Long, String) -> Unit) {
    var broadcast by remember { mutableStateOf<Broadcast?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val refresh = remember { Channel<Unit>(CONFLATED) }
    LaunchedEffect(broadcastId) {
        launch { api.client.events.collect { if (it.type() == "broadcasts.changed" || it.type() == "item.changed") refresh.trySend(Unit) } }
        refresh.trySend(Unit)
        refresh.receiveAsFlow().collect {
            try { broadcast = api.broadcast(broadcastId); error = null } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
            delay(500)
        }
    }
    fun act(block: suspend () -> Broadcast) {
        scope.launch { try { broadcast = block(); error = null } catch (e: Exception) { e.rethrowCancellation(); error = e.message } }
    }
    val b = broadcast
    Scaffold(topBar = {
        TopAppBar(title = { Text("Broadcast") }, navigationIcon = { BackIconButton(onBack) })
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize()) {
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(12.dp)) }
            if (b == null) { Text("Loading…", modifier = Modifier.padding(16.dp)); return@Column }
            Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                Text(b.bodyTemplate)
                Text(broadcastProgress(b), style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.padding(top = 4.dp))
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.padding(top = 8.dp)) {
                    if (b.failed > 0) Button(onClick = { act { api.retryBroadcast(b.id) } }) { Text("Retry failed (${b.failed})") }
                    if (b.queued > 0) OutlinedButton(onClick = { act { api.stopBroadcast(b.id) } }) { Text("Stop") }
                }
            }
            HorizontalDivider()
            LazyColumn(Modifier.fillMaxSize()) {
                items(b.recipients, key = { it.id }) { r ->
                    val (status, failed) = recipientStatus(r)
                    Row(Modifier.fillMaxWidth().clickable { onOpenConversation(r.conversationId, r.name) }
                        .padding(horizontal = 16.dp, vertical = 10.dp), verticalAlignment = Alignment.CenterVertically) {
                        NetworkIcon(r.network, 16)
                        Spacer(Modifier.width(10.dp))
                        Column(Modifier.weight(1f)) {
                            Text(r.name.ifBlank { "Unknown" }, fontWeight = FontWeight.Medium)
                            Text(status, style = MaterialTheme.typography.bodySmall,
                                color = if (failed) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                    }
                    HorizontalDivider(thickness = 0.5.dp)
                }
            }
        }
    }
}
