package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
private data class LinkedInArchiveEntry(
    val timestamp: Long,
    val title: String = "",
    val from: String = "",
    val to: String = "",
    val subject: String = "",
    val text: String = "",
    val direction: String = "",
)

private suspend fun Api.linkedInArchive(accountId: String, kind: String, conversation: String, offset: Int): List<LinkedInArchiveEntry> =
    client.request("directory.linkedin_archive", buildJsonObject {
        put("account_id", accountId)
        put("kind", kind)
        put("conversation", conversation)
        put("offset", offset)
    })

@Serializable
internal data class LinkedInChatArchive(val accountId: String, val conversation: String, val messages: Int)

@Composable
internal fun rememberLinkedInChatArchive(api: Api, conversationId: Long?): LinkedInChatArchive? {
    val archive by produceState<LinkedInChatArchive?>(null, api, conversationId) {
        val id = conversationId ?: return@produceState
        suspend fun load() {
            try {
                value = api.client.request("directory.linkedin_chat_archive", buildJsonObject { put("conversation_id", id) })
            } catch (e: Exception) {
                e.rethrowCancellation()
                value = null
            }
        }
        load()
        api.client.events.collect { if (it.type() == "directory.import_changed") load() }
    }
    return archive
}

@Composable
internal fun LinkedInArchivePanel(
    api: Api, accountId: String, status: FileImportStatus, onBack: () -> Unit, conversation: String = "",
) {
    var kind by remember(accountId) { mutableStateOf(if (status.messages > 0) "message" else "invitation") }
    var entries by remember(accountId, kind) { mutableStateOf<List<LinkedInArchiveEntry>>(emptyList()) }
    var loading by remember(accountId, kind) { mutableStateOf(true) }
    var failed by remember(accountId, kind) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    suspend fun load(offset: Int) {
        failed = false
        loading = true
        try {
            val page = api.linkedInArchive(accountId, kind, conversation, offset)
            entries = if (offset == 0) page else entries + page
        } catch (e: Exception) {
            e.rethrowCancellation()
            failed = true
        } finally {
            loading = false
        }
    }
    LaunchedEffect(accountId, kind, status.at) { load(0) }
    val total = if (kind == "message") status.messages else status.invitations
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(if (conversation.isEmpty()) "LinkedIn archive" else "Archived LinkedIn messages",
                style = MaterialTheme.typography.titleMedium, modifier = Modifier.weight(1f))
            TextButton(onClick = onBack) { Text("Back") }
        }
        if (conversation.isEmpty()) Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            FilterChip(selected = kind == "message", onClick = { kind = "message" }, label = { Text("Messages") },
                enabled = !loading && status.messages > 0)
            FilterChip(selected = kind == "invitation", onClick = { kind = "invitation" }, label = { Text("Invitations") },
                enabled = !loading && status.invitations > 0)
        }
        LazyColumn(Modifier.fillMaxWidth().heightIn(max = 540.dp)) {
            items(entries) { row ->
                Column(Modifier.padding(vertical = 10.dp)) {
                    val participants = listOf(row.from, row.to).filter { it.isNotBlank() }.joinToString(" → ")
                    Text(participants.ifBlank { row.title.ifBlank { if (kind == "message") "Message" else "Invitation" } },
                        style = MaterialTheme.typography.titleSmall)
                    val date = friendlyTime(row.timestamp)
                    val details = listOf(date, row.direction.replaceFirstChar { it.uppercaseChar() })
                        .filter { it.isNotBlank() }.joinToString(" · ")
                    Text(details, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    if (row.subject.isNotBlank()) Text(row.subject, style = MaterialTheme.typography.titleSmall)
                    if (row.text.isNotBlank()) SelectionContainer { Text(row.text, style = MaterialTheme.typography.bodyMedium) }
                }
                HorizontalDivider()
            }
            item {
                when {
                    loading -> Text("Loading…", modifier = Modifier.padding(vertical = 12.dp))
                    failed -> TextButton(onClick = { scope.launch { load(entries.size) } }) { Text("Retry") }
                    entries.isEmpty() -> Text("No entries", modifier = Modifier.padding(vertical = 12.dp))
                    entries.size < total -> TextButton(onClick = { scope.launch { load(entries.size) } }) { Text("Load more") }
                }
            }
        }
    }
}
