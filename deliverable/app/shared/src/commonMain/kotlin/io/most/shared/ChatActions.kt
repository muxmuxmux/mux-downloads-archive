package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Chat actions (chat-networks.md "Chat actions", views.md "Long-press menu" and "Chat menu"), and
// the message actions that stay on this device.

suspend fun Api.muteChats(conversationIds: List<Long>, muted: Boolean) {
    client.call("chat.mute", buildJsonObject {
        put("conversation_ids", JsonArray(conversationIds.map { JsonPrimitive(it) })); put("muted", muted)
    })
}

suspend fun Api.markChatUnread(conversationId: Long): UnreadAction =
    client.request<UnreadAction?>("chat.mark_unread", buildJsonObject { put("conversation_id", conversationId) }) ?: UnreadAction()

suspend fun Api.deleteChat(conversationId: Long) {
    client.call("chat.delete", buildJsonObject { put("conversation_id", conversationId) })
}

suspend fun Api.deleteForMe(conversationId: Long, nativeId: String, failedOnly: Boolean = false) {
    client.call("channel.delete_for_me", buildJsonObject {
        put("conversation_id", conversationId)
        put("native_id", nativeId)
        if (failedOnly) put("failed_only", true)
    })
}

suspend fun Api.forward(nativeId: String, toConversationId: Long, profileId: String? = null) {
    client.call("channel.forward", buildJsonObject {
        put("native_id", nativeId)
        put("to_conversation_id", toConversationId)
        profileId?.let { put("profile_id", it) }
    })
}

/** The chat actions of hub rows and chat headers, with the delete confirmation they share. */
class ChatActions internal constructor(private val api: Api, private val scope: CoroutineScope, private val onDeleted: (Long) -> Unit) {
    var error by mutableStateOf<String?>(null)
        internal set
    private val blocking = ChatBlockingActions(api, scope)
    private var deleting by mutableStateOf<Pair<Long, String>?>(null)
    private var incognitoChoice by mutableStateOf<IncognitoChatChoice?>(null)
    private var chatInfo by mutableStateOf<ChatState?>(null)
    // The inbox and search keep their existing results when the user changes this preference.
    private val updatedIncognito = mutableStateMapOf<Long, Boolean>()

    internal fun observeIncognito(id: Long, show: Boolean) {
        updatedIncognito[id] = show
    }

    private fun chooseIncognitoChat(ids: List<Long>, title: String, profileId: String?, onPick: (Long) -> Unit) {
        val choices = ids.distinct()
        when (choices.size) {
            0 -> Unit
            1 -> onPick(choices.single())
            else -> incognitoChoice = IncognitoChatChoice(choices, title, profileId, onPick)
        }
    }

    private fun setIncognito(id: Long, show: Boolean, profileId: String?) {
        act {
            api.setChatIncognito(id, show, profileId)
            observeIncognito(id, show)
            IncognitoState.revision++
        }
    }

    private fun act(block: suspend () -> Unit) {
        scope.launch { error = runAction(block) }
    }

    /** Asks to delete chat [conversationId] with the menus' Delete chat… confirmation (the mux profile uses it). */
    fun confirmDelete(conversationId: Long, title: String) {
        deleting = conversationId to title
    }

    /** Mute, Mark unread and Delete chat on a hub row; none for email-only threads. */
    @Composable
    fun RowItems(thread: Thread, dismiss: () -> Unit) {
        val profileId = LocalProfiles.current?.scopeId
        for (show in listOf(true, false)) {
            val choices = incognitoTargets(thread, show, updatedIncognito)
            if (choices.isNotEmpty()) IncognitoConversationMenuItem(show) {
                dismiss()
                chooseIncognitoChat(choices, incognitoChatAction(show), profileId) { id ->
                    setIncognito(id, show, profileId)
                }
            }
        }
        if (thread.isEmailOnly()) return
        DropdownMenuItem(leadingIcon = menuIcon(if (thread.muted) MenuGlyphs.Bell else Glyphs.BellOff), text = { Text(if (thread.muted) "Unmute" else "Mute") },
            onClick = { dismiss(); act { api.muteChats(thread.conversationIds.ifEmpty { listOf(thread.conversationId) }, !thread.muted) } })
        if (thread.unreadCount == 0 && thread.conversationId != 0L) {
            DropdownMenuItem(leadingIcon = menuIcon(Glyphs.MarkUnread), text = { Text("Mark unread") }, onClick = { dismiss(); act { api.markChatUnread(thread.conversationId) } })
        }
        if (thread.conversationIds.size <= 1 && thread.conversationId != 0L) {
            DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Delete), colors = destructiveMenuColors(), text = { Text("Delete chat…", color = MaterialTheme.colorScheme.error) },
                onClick = { dismiss(); deleting = thread.conversationId to thread.title })
        }
    }

    /** The same actions in a chat's header "…" menu, saying which stay on this device. */
    @Composable
    fun HeaderItems(conv: Conversation?, features: ChatFeatures, dismiss: () -> Unit, onMarkedUnread: (UnreadAction) -> Unit = {}) {
        if (conv == null || !features.chat) return
        val reading = rememberReadOpening()
        val local = " (this device)"
        DropdownMenuItem(leadingIcon = menuIcon(if (conv.muted) MenuGlyphs.Bell else Glyphs.BellOff), text = { Text((if (conv.muted) "Unmute" else "Mute") + if (features.networkMute) "" else local) },
            onClick = { dismiss(); act { api.muteChats(listOf(conv.id), !conv.muted) } })
        if (conv.unreadCount == 0) {
            DropdownMenuItem(leadingIcon = menuIcon(Glyphs.MarkUnread), text = { Text("Mark unread" + if (features.networkMarkUnread) "" else local) },
                onClick = {
                    dismiss()
                    reading.markUnread(conv.id, scope, { error = it }, onMarkedUnread) { api.markChatUnread(conv.id) }
                })
        }
        if (features.readReceipts || features.typing || features.showInIncognito) {
            val profileId = LocalProfiles.current?.scopeId
            val show = !(updatedIncognito[conv.id] ?: features.showInIncognito)
            IncognitoConversationMenuItem(show) {
                dismiss()
                setIncognito(conv.id, show, profileId)
            }
        }
        val profileScope = LocalProfiles.current?.scopeId
        val state by produceState<ChatState?>(null, conv.id) {
            value = try { api.chatState(conv.id, profileScope) } catch (e: Exception) { e.rethrowCancellation(); null }
        }
        state?.takeUnless { it.isEmpty }?.let { info ->
            DropdownMenuItem(text = { Text("Chat info") }, onClick = { dismiss(); chatInfo = info })
        }
        DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Delete), colors = destructiveMenuColors(), text = { Text("Delete chat…", color = MaterialTheme.colorScheme.error) },
            onClick = { dismiss(); deleting = conv.id to conv.title })
        blocking.ChannelItem(conv, features, dismiss)
    }

    @Composable
    fun Dialogs() {
        blocking.Dialog()
        chatInfo?.let { ChatInfoDialog(it) { chatInfo = null } }
        val profileId = LocalProfiles.current?.scopeId
        incognitoChoice?.let { choice ->
            if (choice.profileId == profileId) {
                IncognitoConversationPicker(api, choice, onDismiss = { incognitoChoice = null }, onPick = { id ->
                    incognitoChoice = null
                    choice.onPick(id)
                })
            } else LaunchedEffect(choice) { incognitoChoice = null }
        }
        val (convId, title) = deleting ?: return
        val info by produceState<Pair<Conversation?, ChatFeatures>?>(null, convId) {
            value = try { api.conversation(convId) to api.features(convId) } catch (e: Exception) { e.rethrowCancellation(); null to ChatFeatures() }
        }
        val (conv, f) = info ?: return
        val network = networkLabel(conv?.network.orEmpty())
        val group = conv?.kind == "group"
        AlertDialog(
            onDismissRequest = { deleting = null },
            title = { Text("Delete chat?") },
            text = {
                Text(buildString {
                    append(if (f.networkDeleteChat) "Delete \"${title.ifBlank { "this chat" }}\" on $network and on this device?"
                    else "Remove \"${title.ifBlank { "this chat" }}\" from this device? It stays on $network.")
                    if (f.networkDeleteChat && group) append(" You will leave the group.")
                    append(" Its history on this device is removed.")
                })
            },
            confirmButton = {
                TextButton(onClick = {
                    deleting = null
                    scope.launch {
                        error = runAction { api.deleteChat(convId) }
                        if (error == null) onDeleted(convId)
                    }
                }) { Text("Delete", color = MaterialTheme.colorScheme.error) }
            },
            dismissButton = { TextButton(onClick = { deleting = null }) { Text("Cancel") } },
        )
    }
}

internal fun incognitoTargets(thread: Thread, show: Boolean, updated: Map<Long, Boolean> = emptyMap()): List<Long> {
    val visible = thread.conversationIds.ifEmpty { listOf(thread.conversationId) }
    return thread.incognitoOptionIds.distinct().filter { id ->
        id > 0 && id in visible && (updated[id] ?: (id in thread.incognitoConversationIds)) != show
    }
}

private data class IncognitoChatChoice(
    val ids: List<Long>, val title: String, val profileId: String?, val onPick: (Long) -> Unit,
)

@Composable
private fun IncognitoConversationMenuItem(show: Boolean, onClick: () -> Unit) {
    DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Incognito),
        text = { Text(incognitoChatAction(show)) }, onClick = onClick)
}

@Composable
private fun IncognitoConversationPicker(api: Api, choice: IncognitoChatChoice, onDismiss: () -> Unit, onPick: (Long) -> Unit) {
    val accounts = LocalAccounts.current
    val chats by produceState<List<Conversation>?>(null, api, choice) {
        value = choice.ids.mapNotNull { id ->
            try { api.conversation(id, choice.profileId) } catch (e: Exception) { e.rethrowCancellation(); null }
        }
    }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(choice.title) },
        text = {
            val available = chats
            if (available == null) Text("Loading chats…")
            else if (available.isEmpty()) Text("These chats are unavailable.")
            else LazyColumn(Modifier.heightIn(max = 360.dp)) {
                items(available, key = { it.id }) { chat ->
                    Row(Modifier.fillMaxWidth().clickable { onPick(chat.id) }.padding(vertical = 8.dp),
                        verticalAlignment = Alignment.CenterVertically) {
                        NetworkIcon(chat.network, 24)
                        Column(Modifier.padding(start = 10.dp)) {
                            Text(chat.title.ifBlank { "Chat" }, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Text(inlineMessageNetworkLabel(chat.network, accountLabel(accounts, chat.accountId)),
                                style = MaterialTheme.typography.labelMedium)
                        }
                    }
                }
            }
        },
        confirmButton = {},
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}

@Composable
fun rememberChatActions(api: Api, onDeleted: (Long) -> Unit = {}): ChatActions {
    val scope = rememberCoroutineScope()
    val actions = remember(api) { ChatActions(api, scope, onDeleted) }
    LaunchedEffect(api, actions) {
        api.client.events.collect { event ->
            if (event.type() == "chat.incognito_changed") {
                val id = event.long("conversation_id")
                val show = (event["show"] as? JsonPrimitive)?.booleanOrNull
                if (id != null && show != null) actions.observeIncognito(id, show)
            }
        }
    }
    return actions
}

/** Picks the conversation a message is forwarded to: recent chat threads, newest first. */
@Composable
fun ForwardDialog(api: Api, onPick: (Thread) -> Unit, onDismiss: () -> Unit) {
    val threads by produceState<List<Thread>?>(null) {
        value = try {
            api.threads(limit = 60).filter { t -> t.conversationId != 0L && !t.isEmailOnly() }
        } catch (e: Exception) { e.rethrowCancellation(); emptyList() }
    }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Forward to") },
        text = {
            val list = threads
            if (list == null) Text("Loading…")
            else if (list.isEmpty()) Text("No chats to forward to.")
            else LazyColumn(Modifier.heightIn(max = 420.dp)) {
                items(list, key = { it.id }) { t ->
                    Row(Modifier.fillMaxWidth().clickable { onPick(t) }.padding(vertical = 10.dp), verticalAlignment = Alignment.CenterVertically) {
                        NetworkIcon(t.previewNetwork.ifBlank { t.networks.firstOrNull().orEmpty() }, 16)
                        Text("  " + t.title.ifBlank { "Unnamed chat" }, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                }
            }
        },
        confirmButton = {},
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}

/** What the store knows about one message (views.md "Message actions"). */
@Composable
fun MessageInfoDialog(item: Item, onDismiss: () -> Unit, extra: @Composable () -> Unit = {}) {
    val status = when (item.sendStatus) {
        "pending" -> "Sending"
        "retrying" -> "Retrying"
        "failed" -> "Not sent: ${item.sendError.ifBlank { "unknown error" }}"
        "delivered" -> "Delivered"
        "read" -> "Read"
        "sent" -> "Sent"
        else -> if (item.fromMe) "Sent" else "Received"
    }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Message info") },
        text = {
            Column {
                Text("${if (item.fromMe) "Sent" else "Received"} ${exactTime(item.ts)}")
                Text("Status: $status")
                if (!item.fromMe && item.senderName.isNotBlank()) Text("From: ${item.senderName}")
                val network = item.accountId.substringBefore(':')
                val account = if (network in ReceiveOnlyEmailNetworks) {
                    LocalAccounts.current.firstOrNull { it.id == item.accountId }?.remoteName.orEmpty()
                } else item.accountId.substringAfter(':')
                Text("On: ${networkLabel(network)}" + if (account.isBlank()) "" else " · $account")
                if (item.edited) Text("Edited")
                extra()
            }
        },
        confirmButton = { TextButton(onClick = onDismiss) { Text("Close") } },
    )
}

private val prettyJson = kotlinx.serialization.json.Json { prettyPrint = true }

/** The message as stored: its event type, ids and the event's JSON, selectable and copyable. */
@Composable
fun RawDataDialog(item: Item, onDismiss: () -> Unit) {
    val clipboard = androidx.compose.ui.platform.LocalClipboardManager.current
    val text = remember(item.id) {
        val head = "event_type: ${item.eventType}\nnative_id: ${item.nativeId}\naccount: ${item.accountId}\n\n"
        head + (item.payload?.let { prettyJson.encodeToString(kotlinx.serialization.json.JsonElement.serializer(), it) } ?: "(no stored event)")
    }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Raw data") },
        text = {
            androidx.compose.foundation.text.selection.SelectionContainer {
                Text(text, fontFamily = androidx.compose.ui.text.font.FontFamily.Monospace, style = MaterialTheme.typography.bodySmall,
                    modifier = Modifier.heightIn(max = 440.dp).verticalScroll(androidx.compose.foundation.rememberScrollState()))
            }
        },
        confirmButton = { TextButton(onClick = { clipboard.setText(androidx.compose.ui.text.AnnotatedString(text)) }) { Text("Copy") } },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Close") } },
    )
}
