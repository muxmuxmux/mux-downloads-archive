package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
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
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull

/** The read-only timeline inside the ordinary conversation route. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun ArchivedChannelContent(api: Api, conversation: Conversation, onBack: () -> Unit) {
    val scope = rememberCoroutineScope()
    var rows by remember(conversation.id) { mutableStateOf(emptyList<Item>()) }
    var hasOlder by remember(conversation.id) { mutableStateOf(false) }
    var busy by remember { mutableStateOf(true) }
    var error by remember { mutableStateOf(false) }
    LaunchedEffect(api, conversation.id) {
        suspend fun refresh() {
            try {
                val latest = api.items(conversation.id)
                if (rows.isEmpty()) hasOlder = latest.size >= 50
                rows = (rows + latest).associateBy { it.id }.values.sortedBy { it.ts }
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = true
            } finally {
                busy = false
            }
        }
        refresh()
        api.client.events.collect { event ->
            if (event.type() == "archive.current.changed") refresh()
        }
    }
    Scaffold(topBar = {
        TopAppBar(title = {
            Column {
                Text(conversation.title)
                Text("Imported history", style = MaterialTheme.typography.labelMedium)
            }
        }, navigationIcon = { if (LocalConversationBackVisible.current) BackIconButton(onBack) })
    }) { padding ->
        LazyColumn(Modifier.padding(padding).fillMaxSize(), reverseLayout = true) {
            items(rows.asReversed(), key = { it.id }) { row -> ArchivedChannelRow(api, row) }
            if (hasOlder || error) item {
                TextButton(enabled = !busy, onClick = {
                    busy = true
                    error = false
                    scope.launch {
                        try {
                            val older = api.items(conversation.id, rows.firstOrNull()?.ts ?: 0)
                            rows = (older + rows).distinctBy { it.id }
                            hasOlder = older.size >= 50
                        } catch (e: Exception) {
                            e.rethrowCancellation()
                            error = true
                        } finally {
                            busy = false
                        }
                    }
                }) { Text(if (error) "Could not load history. Retry" else "Load older messages") }
            }
        }
    }
}

@Composable
private fun ArchivedChannelRow(api: Api, item: Item) {
    val scope = rememberCoroutineScope()
    var notice by remember(item.id) { mutableStateOf("") }
    val attachments = rememberAttachmentActions({ notice = "Could not save the attachment." }, { notice = it })
    val payload = item.payload as? JsonObject
    val participants = (payload?.get("archive_participants") as? JsonArray).orEmpty()
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 10.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        val sender = if (item.fromMe) "You" else item.senderName.ifBlank { "Unknown sender" }
        Text("$sender · ${exactTime(item.ts)}", style = MaterialTheme.typography.labelLarge)
        if (item.kind == "email") {
            val headers = listOf("to" to "To", "cc" to "Cc", "bcc" to "Bcc")
            for ((role, label) in headers) {
                if (role == "bcc" && !item.fromMe) continue
                val values = participants.mapNotNull { value ->
                    val participant = value as? JsonObject
                    if ((participant?.get("role") as? JsonPrimitive)?.content == role)
                        (participant?.get("label") as? JsonPrimitive)?.content else null
                }
                if (values.isNotEmpty()) Text("$label · ${values.joinToString(", ")}", style = MaterialTheme.typography.bodySmall)
            }
        }
        if (item.summary.isNotBlank()) SelectionContainer { Text(item.summary) }
        if (item.blobRef.isNotBlank()) TextButton(onClick = {
            scope.launch {
                try {
                    val path = api.mediaPath(item.blobRef)
                    if (path == null) notice = "The saved attachment is unavailable."
                    else attachments.saveToDownloads(path, "application/octet-stream", "mux-attachment-${item.id}")
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    notice = "The saved attachment is unavailable."
                }
            }
        }) { Text("Save attachment") }
        if ((payload?.get("archive_attachment_unavailable") as? JsonPrimitive)?.booleanOrNull == true) {
            Text("Attachment unavailable in backup", style = MaterialTheme.typography.bodySmall)
        }
        if (notice.isNotBlank()) Text(notice, style = MaterialTheme.typography.bodySmall)
        HorizontalDivider()
    }
}
