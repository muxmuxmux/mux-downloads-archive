package io.most.app

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.util.Log
import androidx.core.app.RemoteInput
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

/**
 * The actions on a message notification (apps.md). Reply sends the text the user typed, and only
 * when the user tapped send; nothing here is ever sent automatically. Mark read marks the
 * conversation read on its network.
 */
class ReplyReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val conversationId = intent.getLongExtra(Notifications.EXTRA_CONVERSATION, 0)
        if (conversationId == 0L) return
        when (intent.action) {
            Notifications.ACTION_MARK_READ -> markRead(context, conversationId)
            else -> reply(context, intent, conversationId)
        }
    }

    private fun markRead(context: Context, conversationId: Long) {
        val pending = goAsync()
        CoroutineScope(Dispatchers.IO).launch {
            try {
                AndroidCore.ensureStarted(context)
                AndroidCore.call("channel.mark_read", buildJsonObject { put("conversation_id", conversationId) })
            } catch (e: Exception) {
                Log.w("most", "Mark read failed", e)
            } finally {
                // The local unread count is cleared even when the network is down.
                Notifications.dismiss(context, conversationId)
                pending.finish()
            }
        }
    }

    private fun reply(context: Context, intent: Intent, conversationId: Long) {
        val text = RemoteInput.getResultsFromIntent(intent)?.getCharSequence(Notifications.KEY_REPLY)?.toString()?.trim()
        if (text.isNullOrEmpty()) return
        val pending = goAsync()
        CoroutineScope(Dispatchers.IO).launch {
            try {
                AndroidCore.ensureStarted(context)
                AndroidCore.call("channel.send", buildJsonObject { put("conversation_id", conversationId); put("text", text) })
                // Keep the sent line visible while clearing the local notification. A chat's
                // provider receipt is tied to its confirmed outgoing post by Core.
                Notifications.addOwnReply(context, conversationId, text)
                AndroidCore.call("channel.mark_read", buildJsonObject {
                    put("conversation_id", conversationId)
                    put("after_notification_reply", true)
                })
            } catch (e: Exception) {
                Log.w("most", "Reply failed", e)
                Notifications.replyFailed(context, conversationId, e.message ?: "send failed")
            } finally {
                pending.finish()
            }
        }
    }
}
