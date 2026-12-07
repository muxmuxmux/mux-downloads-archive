package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
private data class AccountHistorySettings(
    val supported: Boolean = false,
    val mode: String = "on_demand",
    val effective: String = "on_demand",
    val status: String = "",
    val pending: Boolean = false,
)

private fun historyLabel(mode: String): String = when (mode) {
    "off" -> "Off"
    "weekly" -> "Weekly"
    "on_demand" -> "On demand"
    else -> "Inherit account default"
}

@Composable
internal fun AccountHistoryControls(api: Api, account: Account? = null) {
    if (account != null && account.network !in setOf("matrix", "reddit")) return
    val accountId = account?.id
    var state by remember(accountId) { mutableStateOf<AccountHistorySettings?>(null) }
    var error by remember(accountId) { mutableStateOf("") }
    var chooseMode by remember(accountId) { mutableStateOf(false) }
    var chooseChat by remember(accountId) { mutableStateOf(false) }
    var busy by remember(accountId) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()

    fun params() = buildJsonObject { if (accountId != null) put("account_id", accountId) }
    suspend fun refresh() {
        try {
            state = api.client.request("account_history.get", params())
        } catch (e: Exception) {
            e.rethrowCancellation()
            error = e.message.orEmpty()
        }
    }

    LaunchedEffect(api, accountId) {
        refresh()
        api.client.events.collect { if (it.type() == "account_history.changed") refresh() }
    }
    val current = state ?: return
    if (accountId != null && !current.supported) return
    val value = if (accountId != null && current.mode.isEmpty()) "Inherit · ${historyLabel(current.effective)}" else historyLabel(current.mode)
    SettingsRow(
        if (accountId == null) "Account history default" else "Older chat history",
        value = value,
        onClick = { if (!busy) chooseMode = true },
    )
    if (accountId != null) {
        TextButton(enabled = current.effective != "off" && !current.pending && !busy, onClick = { chooseChat = true }) {
            Text("Pull older history")
        }
        if (current.status.isNotBlank()) Text(current.status, style = MaterialTheme.typography.bodySmall)
    }
    if (error.isNotBlank()) Text(error, color = MaterialTheme.colorScheme.error)
    if (chooseMode) {
        val modes = if (accountId == null) listOf("on_demand", "weekly", "off") else listOf("", "on_demand", "weekly", "off")
        AlertDialog(
            onDismissRequest = { chooseMode = false },
            title = { Text(if (accountId == null) "Account history default" else "Older chat history") },
            text = {
                Column {
                    Text("Controls extra older-history requests on supported Matrix and Reddit accounts. Incoming sync and saved history stay available.")
                    for (mode in modes) {
                        TextButton(enabled = !busy, onClick = {
                            chooseMode = false
                            busy = true
                            scope.launch {
                                try {
                                    api.client.call("account_history.set", buildJsonObject {
                                        if (accountId != null) put("account_id", accountId)
                                        put("mode", mode)
                                    })
                                    error = ""
                                    refresh()
                                } catch (e: Exception) {
                                    e.rethrowCancellation()
                                    error = e.message.orEmpty()
                                } finally {
                                    busy = false
                                }
                            }
                        }) { Text(historyLabel(mode)) }
                    }
                }
            },
            confirmButton = { TextButton(onClick = { chooseMode = false }) { Text("Close") } },
        )
    }
    if (chooseChat && accountId != null) {
        HistoryChatPicker(api, accountId, onDismiss = { chooseChat = false }) { chat ->
            chooseChat = false
            busy = true
            scope.launch {
                try {
                    api.client.call("account_history.pull", buildJsonObject {
                        put("account_id", accountId)
                        put("conversation_id", chat)
                    })
                    error = ""
                    refresh()
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    error = e.message.orEmpty()
                } finally {
                    busy = false
                }
            }
        }
    }
}

@Composable
private fun HistoryChatPicker(api: Api, accountId: String, onDismiss: () -> Unit, onPick: (Long) -> Unit) {
    var after by remember { mutableStateOf(0L) }
    var page by remember { mutableStateOf<List<Conversation>?>(null) }
    var error by remember { mutableStateOf("") }
    LaunchedEffect(api, accountId, after) {
        try {
            page = api.client.request("account_history.chats", buildJsonObject {
                put("account_id", accountId)
                put("after", after)
            })
        } catch (e: Exception) {
            e.rethrowCancellation()
            error = e.message.orEmpty()
        }
    }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Pull older history") },
        text = {
            LazyColumn(Modifier.heightIn(max = 360.dp)) {
                when {
                    error.isNotBlank() -> item { Text(error) }
                    page == null -> item { Text("Loading chats…") }
                    page.orEmpty().isEmpty() -> item { Text("No eligible chats on this page.") }
                    else -> items(page.orEmpty(), key = { it.id }) { chat ->
                        TextButton(onClick = { onPick(chat.id) }) { Text(chat.title.ifBlank { "Chat ${chat.id}" }) }
                    }
                }
                if (page.orEmpty().size == 30) item {
                    TextButton(onClick = { after = page.orEmpty().last().id; page = null }) { Text("Next page") }
                }
                if (after != 0L) item {
                    TextButton(onClick = { after = 0; page = null }) { Text("First page") }
                }
            }
        },
        confirmButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}
