package io.most.shared

import androidx.compose.material3.Text
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch

/**
 * Pin or Unpin as an item of a header's "…" menu (views.md "Pinning"): for a conversation it pins the
 * thread the conversation belongs to; given a thread ID (a person thread), that thread.
 */
@Composable
fun ThreadPinMenuItem(api: Api, scope: CoroutineScope, conversationId: Long = 0, threadId: String? = null, dismiss: () -> Unit) {
    var info by remember(conversationId, threadId) { mutableStateOf<ThreadInfo?>(null) }
    LaunchedEffect(api, conversationId, threadId) {
        info = try {
            if (threadId != null) api.threadInfo(threadId) else api.threadOfConversation(conversationId)
        } catch (e: Exception) { e.rethrowCancellation(); null }
    }
    val i = info ?: return
    DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Pin), text = { Text(if (i.pinned) "Unpin" else "Pin") }, onClick = {
        dismiss()
        scope.launch { try { if (i.pinned) api.unpin(i.threadId) else api.pin(i.threadId) } catch (e: Exception) { e.rethrowCancellation() } }
    })
}
