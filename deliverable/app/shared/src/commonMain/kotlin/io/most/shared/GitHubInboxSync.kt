package io.most.shared

import androidx.compose.foundation.layout.Column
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
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
private data class GitHubInboxSyncState(val mode: String = "", val effective: String = "provider_default")

private fun inboxSyncLabel(mode: String): String = when (mode) {
    "provider_default" -> "Provider default"
    "weekly" -> "Weekly"
    "on_demand" -> "On demand"
    "off" -> "Off"
    else -> "Inherit GitHub default"
}

@Composable
internal fun GitHubInboxSyncControls(api: Api, accountId: String? = null) {
    val scope = rememberCoroutineScope()
    var state by remember(accountId) { mutableStateOf<GitHubInboxSyncState?>(null) }
    var open by remember(accountId) { mutableStateOf(false) }
    var busy by remember(accountId) { mutableStateOf(false) }
    var error by remember(accountId) { mutableStateOf("") }
    var requested by remember(accountId) { mutableStateOf(false) }

    suspend fun load() {
        try {
            state = api.client.request("github.inbox_sync", buildJsonObject {
                if (accountId != null) put("account_id", accountId)
            })
        } catch (e: Exception) {
            e.rethrowCancellation()
            error = e.message.orEmpty()
        }
    }

    LaunchedEffect(api, accountId) {
        load()
        api.client.events.collect { if (it.type() == "github.inbox_sync.changed") load() }
    }

    fun call(method: String, mode: String? = null) {
        busy = true
        requested = false
        error = ""
        scope.launch {
            try {
                api.client.call(method, buildJsonObject {
                    if (accountId != null) put("account_id", accountId)
                    if (mode != null) put("mode", mode)
                })
                if (mode != null) load() else requested = true
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message.orEmpty()
            } finally {
                busy = false
            }
        }
    }

    val label = if (accountId == null) "GitHub inbox sync default" else "GitHub inbox sync"
    state?.let { current ->
        val value = if (current.mode.isBlank()) "Inherit · ${inboxSyncLabel(current.effective)}" else inboxSyncLabel(current.mode)
        SettingsRow(label, value = value, enabled = !busy, onClick = { open = true })
        if (accountId != null && current.effective != "off") {
            TextButton(onClick = { call("github.inbox_sync.now") }, enabled = !busy) { Text("Sync now") }
        }
    }
    if (requested) Text("Inbox sync requested.", style = MaterialTheme.typography.bodySmall)
    if (error.isNotBlank()) Text(error, color = MaterialTheme.colorScheme.error)

    if (open) {
        val modes = listOf("provider_default", "weekly", "on_demand", "off")
        AlertDialog(
            onDismissRequest = { open = false },
            title = { Text(label) },
            text = {
                Column {
                    Text("Choose when Mux checks GitHub notifications. Thread Refresh and People from GitHub have separate controls.")
                    for (mode in if (accountId == null) modes else listOf("") + modes) {
                        TextButton(onClick = {
                            open = false
                            call("github.inbox_sync.set", mode)
                        }) { Text(inboxSyncLabel(mode)) }
                    }
                }
            },
            confirmButton = { TextButton(onClick = { open = false }) { Text("Close") } },
        )
    }
}
