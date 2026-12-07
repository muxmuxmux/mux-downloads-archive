package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.height
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Checkbox
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray

// Unsubscribe (email.md "Unsubscribe", views.md "Channel view"): offered only for mail that passed
// the authentication gate, and run only after the user confirms. The core never hands the app an
// unsubscribe URI, except the web page the app opens in the in-app browser.

@Serializable
data class Unsubscribed(
    val address: String = "",
    @SerialName("account_id") val accountId: String = "",
    val method: String = "",
    val ts: Long = 0,
    val muted: Boolean = false,
)

@Serializable
data class UnsubSender(
    val address: String = "",
    val name: String = "",
    val domain: String = "",
    /** one_click, mailto or browser; empty when Unsubscribe is not offered. */
    val method: String = "",
    val reason: String = "",
    @SerialName("account_id") val accountId: String = "",
    val account: String = "",
    @SerialName("item_id") val itemId: Long = 0,
    val unsubscribed: Unsubscribed? = null,
    @SerialName("still_receiving") val stillReceiving: Boolean = false,
) {
    val label: String get() = name.ifBlank { address }
    val offered: Boolean get() = method.isNotBlank()
}

@Serializable
data class UnsubResult(
    val address: String = "",
    val name: String = "",
    val method: String = "",
    /** done, opened, skipped or failed. */
    val status: String = "",
    val error: String = "",
    @SerialName("open_url") val openUrl: String = "",
    val archived: Int = 0,
)

@Serializable
data class UnsubRun(val results: List<UnsubResult> = emptyList(), val done: Int = 0, val failed: Int = 0)

@Serializable
private data class UnsubSenders(val senders: List<UnsubSender> = emptyList())

suspend fun Api.unsubscribeInfo(conversationId: Long): UnsubSender? =
    client.request("email.unsubscribe.info", buildJsonObject { put("conversation_id", conversationId) })

suspend fun Api.unsubscribeSenders(conversationIds: List<Long>): List<UnsubSender> =
    client.request<UnsubSenders>("email.unsubscribe.senders", buildJsonObject {
        putJsonArray("conversation_ids") { conversationIds.forEach { add(kotlinx.serialization.json.JsonPrimitive(it)) } }
    }).senders

/** Runs only after the user confirmed (safety.md); the core refuses a call without confirmed. */
suspend fun Api.unsubscribe(conversationIds: List<Long>, archive: Boolean, mute: Boolean, bulk: Boolean = false): UnsubRun =
    client.request("email.unsubscribe", buildJsonObject {
        putJsonArray("conversation_ids") { conversationIds.forEach { add(kotlinx.serialization.json.JsonPrimitive(it)) } }
        put("archive", archive); put("mute", mute); put("bulk", bulk); put("confirmed", true)
    })

suspend fun Api.muteUnsubscribed(address: String, muted: Boolean) {
    client.call("email.unsubscribe.mute", buildJsonObject { put("address", address); put("muted", muted) })
}

/** The confirmation's text for one sender (email.md "Confirmation and after"). */
fun unsubscribeConfirmText(s: UnsubSender): String = buildString {
    append("mux will ask ${s.domain.ifBlank { s.address.substringAfter('@') }} to stop sending you these emails.")
    when (s.method) {
        "mailto" -> append(" This sends an email from ${s.account.ifBlank { "your account" }}.")
        "browser" -> append(" ${s.domain.ifBlank { "The sender" }}'s unsubscribe page opens in the browser.")
    }
}

/** The line at the top of the thread once the sender is unsubscribed, or null. */
fun unsubscribeStatusText(s: UnsubSender?, now: Long = nowMillis()): String? {
    val u = s?.unsubscribed ?: return null
    val day = calendarDate(u.ts, now)
    return when {
        s.stillReceiving -> "Still receiving after unsubscribing on $day"
        u.method == "browser" -> "Unsubscribe page opened on $day" + if (u.muted) " · muted" else ""
        else -> "Unsubscribed on $day" + if (u.muted) " · muted" else ""
    }
}

/** The bulk confirmation's summary of several senders (email.md "Several senders at once"). */
fun bulkUnsubscribeText(senders: List<UnsubSender>): String = buildString {
    val names = senders.map { it.label }
    append(if (names.size <= 3) names.joinToString(", ") else names.take(3).joinToString(", ") + " and ${names.size - 3} more")
    append(".")
    val oneClick = senders.count { it.method == "one_click" }
    if (oneClick > 0) append(" $oneClick by one-click request.")
    senders.filter { it.method == "mailto" }.groupBy { it.account.ifBlank { "your account" } }.forEach { (account, list) ->
        append(" ${list.size} by sending an email from $account.")
    }
    val pages = senders.count { it.method == "browser" }
    if (pages > 0) append(" $pages need their web page, which is not opened here; open it from their thread.")
}

/** The snackbar after a bulk run. */
fun unsubscribeRunMessage(run: UnsubRun): String = buildString {
    val skipped = run.results.count { it.status == "skipped" }
    append(if (run.done == 1) "Unsubscribed from 1 sender" else "Unsubscribed from ${run.done} senders")
    if (run.failed > 0) append(", ${run.failed} failed")
    if (skipped > 0) append(", $skipped need their web page")
}

/** The unsubscribe state of one email thread, its sheet and its status line. */
class UnsubscribeState internal constructor(
    val api: Api, val conversationId: Long,
    internal val info: MutableState<UnsubSender?>, internal val asking: MutableState<Boolean>, internal val error: MutableState<String?>,
    internal val reloads: MutableState<Int>,
) {
    val sender: UnsubSender? get() = info.value
    fun ask() { asking.value = true }
    fun reload() { reloads.value++ }
}

@Composable
fun rememberUnsubscribe(api: Api, conv: Conversation?): UnsubscribeState? {
    if (conv == null || conv.kind != "email_thread") return null
    val info = remember(conv.id) { mutableStateOf<UnsubSender?>(null) }
    val asking = remember(conv.id) { mutableStateOf(false) }
    val error = remember(conv.id) { mutableStateOf<String?>(null) }
    val reloads = remember(conv.id) { mutableStateOf(0) }
    // Read again when the thread's latest email changes, so "still receiving" shows as mail arrives.
    LaunchedEffect(conv.id, conv.lastActivityTs, reloads.value) {
        info.value = runCatching { api.unsubscribeInfo(conv.id) }.getOrNull()
    }
    return remember(conv.id) { UnsubscribeState(api, conv.id, info, asking, error, reloads) }
}

/** The thread's "⋯" entries: Unsubscribe…, and Mute or Unmute sender once unsubscribed. */
@Composable
fun UnsubscribeMenuItems(state: UnsubscribeState?, dismiss: () -> Unit) {
    val s = state?.sender ?: return
    val scope = rememberCoroutineScope()
    if (s.offered) DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Leave),
        text = { Text(if (s.unsubscribed != null) "Unsubscribe again…" else "Unsubscribe…") },
        onClick = { dismiss(); state.ask() })
    val u = s.unsubscribed ?: return
    DropdownMenuItem(leadingIcon = menuIcon(if (u.muted) MenuGlyphs.Bell else Glyphs.BellOff),
        text = { Text(if (u.muted) "Unmute sender" else "Mute sender") },
        onClick = {
            dismiss()
            scope.launch {
                try { state.api.muteUnsubscribed(s.address, !u.muted); state.reload() } catch (e: Exception) { e.rethrowCancellation(); state.error.value = e.message }
            }
        })
}

/**
 * The line at the top of an unsubscribed sender's thread, with Mute and Report spam while mail still
 * arrives, plus the confirmation sheet and its errors.
 */
@Composable
fun UnsubscribeBar(state: UnsubscribeState?, onLeave: () -> Unit) {
    state ?: return
    val s = state.sender
    val scope = rememberCoroutineScope()
    val links = rememberLinkPlatform()
    unsubscribeStatusText(s, MinuteClock.now)?.let { line ->
        Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            Text(line, style = MaterialTheme.typography.labelMedium, modifier = Modifier.weight(1f),
                color = if (s?.stillReceiving == true) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
            if (s?.stillReceiving == true) {
                if (s.unsubscribed?.muted == false) TextButton(onClick = {
                    scope.launch {
                        try { state.api.muteUnsubscribed(s.address, true); state.reload() } catch (e: Exception) { e.rethrowCancellation(); state.error.value = e.message }
                    }
                }) { Text("Mute") }
                TextButton(onClick = {
                    scope.launch {
                        try { state.api.emailAction(state.conversationId, 0, "spam"); onLeave() } catch (e: Exception) { e.rethrowCancellation(); state.error.value = e.message }
                    }
                }) { Text("Report spam") }
            }
        }
    }
    if (state.asking.value && s != null && s.offered) {
        UnsubscribeDialog(listOf(s), onDismiss = { state.asking.value = false }) { archive, mute ->
            state.asking.value = false
            scope.launch {
                try {
                    val run = state.api.unsubscribe(listOf(state.conversationId), archive, mute)
                    run.results.firstOrNull { it.status == "failed" }?.let { state.error.value = it.error.ifBlank { "Unsubscribing failed" } }
                    run.results.firstOrNull { it.openUrl.isNotBlank() }?.let { r ->
                        // The web page way: opened in the in-app browser, never fetched by the core.
                        links.open(r.openUrl, LinkOpenHow.InAppBrowser, inAppBrowser = true)?.let { state.error.value = it }
                    }
                    state.reload()
                } catch (e: Exception) { e.rethrowCancellation(); state.error.value = e.message }
            }
        }
    }
    state.error.value?.let {
        AlertDialog(onDismissRequest = { state.error.value = null }, title = { Text("Unsubscribe failed") },
            text = { Text(it, style = MaterialTheme.typography.bodyMedium) },
            confirmButton = { TextButton(onClick = { state.error.value = null }) { Text("OK") } })
    }
}

/** The confirmation for one sender or several; nothing happens before Unsubscribe is tapped. */
@Composable
fun UnsubscribeDialog(senders: List<UnsubSender>, bulk: Boolean = false, onDismiss: () -> Unit, onConfirm: (archive: Boolean, mute: Boolean) -> Unit) {
    var archive by remember { mutableStateOf(false) }
    var mute by remember { mutableStateOf(false) }
    val one = senders.singleOrNull()?.takeIf { !bulk }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(if (one != null) "Unsubscribe from ${one.label}?" else if (senders.size == 1) "Unsubscribe from 1 sender?" else "Unsubscribe from ${senders.size} senders?") },
        text = {
            Column {
                Text(if (one != null) unsubscribeConfirmText(one) else bulkUnsubscribeText(senders), style = MaterialTheme.typography.bodyMedium)
                Spacer(Modifier.height(8.dp))
                Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.clickable { archive = !archive }) {
                    Checkbox(checked = archive, onCheckedChange = { archive = it })
                    Text("Also archive their emails")
                }
                Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.clickable { mute = !mute }) {
                    Checkbox(checked = mute, onCheckedChange = { mute = it })
                    Text("Mute their future emails")
                }
            }
        },
        confirmButton = { TextButton(enabled = senders.isNotEmpty(), onClick = { onConfirm(archive, mute) }) { Text("Unsubscribe") } },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}

/** Unsubscribe… for several hub rows: the distinct senders that offer it, one confirmation. */
@Composable
fun BulkUnsubscribeDialog(api: Api, rows: List<Thread>, onConfirm: (conversationIds: List<Long>, archive: Boolean, mute: Boolean) -> Unit, onDismiss: () -> Unit) {
    val ids = remember(rows) { rows.filter { it.isEmailOnly() }.flatMap { it.allConversationIds() } }
    var senders by remember { mutableStateOf<List<UnsubSender>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(ids) {
        try { senders = api.unsubscribeSenders(ids) } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
    }
    val list = senders
    when {
        error != null -> AlertDialog(onDismissRequest = onDismiss, title = { Text("Unsubscribe") },
            text = { Text(error.orEmpty()) }, confirmButton = { TextButton(onClick = onDismiss) { Text("OK") } })
        list == null -> AlertDialog(onDismissRequest = onDismiss, title = { Text("Unsubscribe") },
            text = { Text("Checking the senders…") }, confirmButton = {}, dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } })
        list.isEmpty() -> AlertDialog(onDismissRequest = onDismiss, title = { Text("Unsubscribe") },
            text = { Text("None of these emails offers a way to unsubscribe.") },
            confirmButton = { TextButton(onClick = onDismiss) { Text("OK") } })
        else -> UnsubscribeDialog(list, bulk = true, onDismiss = onDismiss) { archive, mute -> onConfirm(ids, archive, mute) }
    }
}
