package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Chat info (views.md "Chat info"): the chat's topic, disappearing timer, admins-only mode and
// pinned messages, read from the core's conversation.chat_state.

@Serializable
data class ChatDisappearing(val type: String = "", @SerialName("timer_ms") val timerMs: Long = 0)

@Serializable
data class ChatPinnedMessage(
    @SerialName("event_id") val eventId: String = "",
    @SerialName("item_id") val itemId: Long = 0,
    @SerialName("sender_name") val senderName: String = "",
    @SerialName("from_me") val fromMe: Boolean = false,
    val summary: String = "",
)

@Serializable
data class ChatState(
    val topic: String = "",
    val disappearing: ChatDisappearing? = null,
    @SerialName("admins_only") val adminsOnly: Boolean = false,
    val pinned: List<ChatPinnedMessage> = emptyList(),
) {
    val isEmpty: Boolean get() = topic.isBlank() && disappearing == null && !adminsOnly && pinned.isEmpty()
}

suspend fun Api.chatState(conversationId: Long, profileId: String? = null): ChatState =
    client.request<ChatState?>("conversation.chat_state", buildJsonObject {
        put("conversation_id", conversationId)
        if (profileId != null) put("profile_id", profileId)
    }) ?: ChatState()

/** "1 week", "8 hours", "30 seconds": the largest whole unit of a disappearing timer. */
fun disappearingTimerLabel(ms: Long): String {
    val s = ms / 1000
    val units = listOf(7 * 86400L to "week", 86400L to "day", 3600L to "hour", 60L to "minute", 1L to "second")
    for ((size, name) in units) {
        if (s >= size && s % size == 0L) {
            val n = s / size
            return "$n $name" + if (n == 1L) "" else "s"
        }
    }
    return "$s seconds"
}

fun disappearingLabel(d: ChatDisappearing?): String = when {
    d == null || d.timerMs <= 0 -> "Off"
    d.type == "after_send" -> disappearingTimerLabel(d.timerMs) + " after sending"
    else -> disappearingTimerLabel(d.timerMs) + " after reading"
}

@Composable
fun ChatInfoDialog(state: ChatState, onDismiss: () -> Unit) {
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Chat info") },
        text = {
            Column(Modifier.heightIn(max = 480.dp).verticalScroll(rememberScrollState())) {
                if (state.topic.isNotBlank()) {
                    Text("Topic", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    SelectionContainer(Modifier.padding(bottom = 12.dp)) { Text(state.topic, style = MaterialTheme.typography.bodyMedium) }
                }
                Text("Disappearing messages", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                Text(disappearingLabel(state.disappearing), style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(bottom = 12.dp))
                if (state.adminsOnly) {
                    Text("Only admins can send", style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(bottom = 12.dp))
                }
                if (state.pinned.isNotEmpty()) {
                    Text("Pinned messages", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    for (pin in state.pinned) {
                        val line = if (pin.itemId == 0L) "Message not loaded"
                        else (if (pin.fromMe) "You" else pin.senderName).let { if (it.isBlank()) pin.summary else "$it: ${pin.summary}" }
                        Text(line, style = MaterialTheme.typography.bodyMedium, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(vertical = 4.dp))
                    }
                }
            }
        },
        confirmButton = { TextButton(onClick = onDismiss) { Text("Close") } },
    )
}
