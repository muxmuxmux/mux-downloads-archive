package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch

// Message bubbles in timelines that mix conversations: the person view and merged groups
// (views.md "Person view" and "Merged groups"). Each message gets the actions of its own
// conversation's network; the screen adds a source badge and wires reply and edit to its composer.

/** The features of every conversation a timeline shows, loaded once per conversation. */
class TimelineActions internal constructor(
    private val api: Api, private val scope: CoroutineScope, private val onError: (String?) -> Unit,
    private val reading: ReadOpening,
    private val profileId: String?,
) {
    private val features = mutableStateMapOf<Long, ChatFeatures>()
    private val loading = HashSet<Long>()

    /** Reply and edit in progress, for the screen's composer. */
    var replyingTo by mutableStateOf<Item?>(null)
    var editing by mutableStateOf<Item?>(null)

    /** A conversation's features; [ChatFeatures.Unknown] while they load or when the core failed to answer. */
    fun featuresFor(conversationId: Long): ChatFeatures {
        features[conversationId]?.let { return it }
        if (loading.add(conversationId)) {
            scope.launch {
                features[conversationId] = try { api.features(conversationId) } catch (e: Exception) { e.rethrowCancellation(); ChatFeatures.Unknown }
            }
        }
        return ChatFeatures.Unknown
    }

    /** Forget loaded features (Incognito changed). */
    fun refresh() {
        features.clear()
        loading.clear()
    }

    /** Read the loaded features again, keeping each until its new one arrives (an account connected or disconnected). */
    fun reload(changedConversation: Long? = null) {
        for (conversationId in features.keys.filter { changedConversation == null || changedConversation == it }) {
            scope.launch {
                try { features[conversationId] = api.features(conversationId) } catch (e: Exception) { e.rethrowCancellation() }
            }
        }
    }

    /** The actions for one message; [onReply] and [onEdit] also point the composer at its chat. */
    fun actionsFor(
        item: Item, onReply: (Item) -> Unit, onEdit: (Item) -> Unit, onSender: (Long) -> Unit,
        /** Called after Mark unread with the message and the new unread count, to move the divider. */
        onMarkedUnread: (Item, Int) -> Unit = { _, _ -> },
    ): MessageActions {
        val conv = item.conversationId
        fun act(block: suspend () -> Unit) = scope.launch { onError(runAction(block)) }
        return MessageActions(
            features = featuresFor(conv),
            onReply = { editing = null; replyingTo = it; onReply(it) },
            onEdit = { replyingTo = null; editing = it; onEdit(it) },
            onReact = { it, key -> scope.launch { onError(toggleReaction(api, conv, it, key)) } },
            onDelete = { act { api.deleteForEveryone(conv, it.nativeId) } },
            onQuoteTap = {},
            onSender = onSender,
            onForward = { it, to -> act { api.forward(it.nativeId, to, profileId) } },
            onDeleteForMe = { act { api.deleteForMe(conv, it.nativeId, failedOnly = it.fromMe && it.sendStatus == "failed") } },
            retry = { api.retryChatSend(it, profileId) },
            onMarkUnread = { msg ->
                reading.markUnread(conv, scope, onError, { onMarkedUnread(msg, it.count) }) {
                    UnreadAction(msg.id, api.markUnreadFrom(conv, msg.nativeId))
                }
            },
        )
    }

    /** Sends the composer's text: the edit in progress (returning null), or a message to [conversationId], as a reply when one is set. */
    internal suspend fun send(conversationId: Long, text: String, mentions: ChatMentionContext? = null): Item? {
        val edit = editing
        check(edit == null || mentions == null)
        val reply = replyingTo?.takeIf { it.conversationId == conversationId }
        val sent = if (edit != null) {
            api.editMessage(edit.conversationId, edit.nativeId, text)
            null
        } else api.sendMessage(conversationId, text, reply?.nativeId, mentions, profileId)
        editing = null
        replyingTo = null
        return sent
    }

    /** The "Replying to" or "Editing" bar above the composer. */
    @Composable
    fun ContextBar(onCancelEdit: () -> Unit, receiptChats: List<Long> = emptyList()) {
        // The receipt action is limited to pending receipts in visible Incognito chats.
        if (receiptChats.isNotEmpty()) ReceiptBanner(api, receiptChats, { featuresFor(it) })
        replyingTo?.let { r -> ComposeContextBar("Replying to ${if (r.fromMe) "yourself" else r.senderName.ifBlank { "message" }}", r.summary) { replyingTo = null } }
        editing?.let { e -> ComposeContextBar("Editing", e.summary) { editing = null; onCancelEdit() } }
    }
}

@Composable
fun rememberTimelineActions(api: Api, onError: (String?) -> Unit): TimelineActions {
    val scope = rememberCoroutineScope()
    val reading = rememberReadOpening()
    val profileId = LocalProfiles.current?.scopeId
    val actions = remember(api, reading, profileId) { TimelineActions(api, scope, onError, reading, profileId) }
    LaunchedEffect(IncognitoState.revision) { actions.refresh() }
    LaunchedEffect(actions) {
        api.client.events.collect { event ->
            when (event.type()) {
                "account.changed", "core.ready" -> actions.reload()
                "conversation.changed" -> (event["conversation"] as? kotlinx.serialization.json.JsonObject)
                    ?.long("id")?.let(actions::reload)
            }
        }
    }
    return actions
}

