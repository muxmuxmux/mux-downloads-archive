package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Composable
internal fun DeletedMessageAction(api: Api, item: Item) {
    var open by remember(item.conversationId, item.id) { mutableStateOf(false) }
    TextButton(onClick = { open = true }) { Text("Show deleted message") }
    if (open) DeletedMessageDialog(api, item) { open = false }
}

@Composable
private fun DeletedMessageDialog(api: Api, item: Item, close: () -> Unit) {
    var loading by remember(item.conversationId, item.id) { mutableStateOf(true) }
    val content by produceState<JsonObject?>(null, item.conversationId, item.id) {
        try {
            value = api.client.call("channel.reveal_deleted", buildJsonObject {
                put("conversation_id", item.conversationId)
                put("item_id", item.id)
            }) as? JsonObject
            loading = false
        } catch (e: Exception) {
            e.rethrowCancellation()
            loading = false
        }
    }
    fun field(key: String) = (content?.get(key) as? JsonPrimitive)?.content.orEmpty()
    val body = field("body")
    val path = field("path")
    AlertDialog(
        onDismissRequest = close,
        title = { Text("Deleted message") },
        text = {
            Column(Modifier.heightIn(max = 400.dp).verticalScroll(rememberScrollState())) {
                when {
                    loading -> Text("Loading…")
                    body.isBlank() && path.isBlank() -> Text("Content is no longer available on this device.")
                }
                if (body.isNotBlank()) Text(body)
                if (path.isNotBlank()) DeletedMedia(path, field("mime"))
            }
        },
        confirmButton = { TextButton(onClick = close) { Text("Close") } },
    )
}

@Composable
private fun DeletedMedia(path: String, mime: String) {
    when {
        mime.startsWith("video/") -> {
            var failed by remember(path) { mutableStateOf(false) }
            if (failed) Text("Video is unavailable.")
            else VideoPlayer(path, Modifier.fillMaxWidth().height(220.dp), onPlayback = { failed = !it })
        }
        mime.startsWith("audio/") -> {
            val player = rememberAudioPlayer()
            TextButton(onClick = { player.toggle(path) }) { Text("Play or pause audio") }
        }
        else -> {
            var loaded by remember(path, mime) { mutableStateOf(false) }
            val preview by produceState<ImageBitmap?>(null, path, mime) {
                value = withContext(Dispatchers.Default) {
                    if (mime == "application/pdf") loadPdfFirstPage(path, 800)
                    else loadImageUpright(path, 800) ?: loadImageFile(path, 800)
                }
                loaded = true
            }
            val image = preview
            if (image != null) Image(image, contentDescription = "Deleted attachment", modifier = Modifier.fillMaxWidth().heightIn(max = 300.dp))
            else if (loaded) Text("Attachment preview is unavailable.")
        }
    }
}
