package io.most.shared

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.ui.Modifier
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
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

// Email actions (email.md, Actions): each one is sent only when the user taps it, takes effect in
// most at once and reaches Gmail over IMAP.

@Serializable
data class EmailLabels(val labels: List<String> = emptyList(), val actions: List<String> = emptyList())

suspend fun Api.emailAction(conversationId: Long, itemId: Long, action: String, label: String = ""): UnreadAction =
    client.request("email.action", buildJsonObject {
        put("conversation_id", conversationId); put("item_id", itemId); put("action", action)
        if (label.isNotBlank()) put("label", label)
    })

suspend fun Api.emailLabels(conversationId: Long): EmailLabels =
    client.request("email.labels", buildJsonObject { put("conversation_id", conversationId) })

/** The header menu of an email thread; nothing for other conversations. */
@Composable
fun EmailThreadMenu(api: Api, conv: Conversation?, onLeave: () -> Unit, onMarkedUnread: (UnreadAction) -> Unit = {}, extra: @Composable ((dismiss: () -> Unit) -> Unit)? = null) {
    if (conv == null || conv.kind != "email_thread") return
    EmailActionsMenu(api, conv.id, itemId = 0, starred = false, archived = conv.archived, labelsOfTarget = emptyList(), onLeave = onLeave, receiveOnly = conv.network in ReceiveOnlyEmailNetworks, onMarkedUnread = onMarkedUnread, extra = extra)
}

/**
 * The actions every email account offers (email.md): the menu shows these until the account's own
 * list arrives. Gmail adds Move to Inbox and its labels; Outlook has no more (email.md, Outlook).
 */
val CommonEmailActions = listOf("archive", "delete", "read", "unread", "star", "unstar", "spam")

/**
 * The entries of the email actions menu, in order, for an account that [offered] these actions
 * (empty while they load). A thread offers Unstar beside Star; Move to Inbox replaces Archive on an
 * archived thread where the account can do it.
 */
fun emailMenuEntries(offered: List<String>, thread: Boolean, starred: Boolean, archived: Boolean, hasUserLabels: Boolean): List<String> {
    val can = offered.ifEmpty { CommonEmailActions }.toSet()
    return buildList {
        if (archived) {
            if ("inbox" in can) add("inbox")
        } else if ("archive" in can) add("archive")
        if ("delete" in can) add("delete")
        if ("read" in can) add("read")
        if ("unread" in can) add("unread")
        if (starred) {
            if ("unstar" in can) add("unstar")
        } else if ("star" in can) add("star")
        if (thread && "unstar" in can && "unstar" !in this) add("unstar")
        if ("label" in can) add("label")
        if ("move" in can) add("move")
        if (hasUserLabels && "unlabel" in can) add("unlabel")
        if ("spam" in can) add("spam")
    }
}

/**
 * The email actions menu opened from a thread header ([itemId] 0) or a message long-press. Deleting or reporting a
 * whole thread leaves it. Marking unread stays in this opening and moves its divider.
 */
@Composable
fun EmailActionsMenu(
    api: Api, conversationId: Long, itemId: Long, starred: Boolean, archived: Boolean,
    labelsOfTarget: List<String>, onLeave: () -> Unit,
    /** Reply (false) or Reply all (true) to this one message; only for a message menu. */
    onReply: ((Boolean) -> Unit)? = null,
    /** Lets the caller open the menu, for example on long-press. */
    openState: androidx.compose.runtime.MutableState<Boolean>? = null,
    modifier: Modifier = Modifier,
    receiveOnly: Boolean = false,
    canReply: Boolean = !receiveOnly,
    onMarkedUnread: (UnreadAction) -> Unit = {},
    /** More items for the message or thread (views.md "Message actions" and "Open in app"). */
    extra: @Composable ((dismiss: () -> Unit) -> Unit)? = null,
) {
    val ownOpen = remember { mutableStateOf(false) }
    var open by (openState ?: ownOpen)
    var picking by remember { mutableStateOf<String?>(null) } // "label", "unlabel" or "move"
    var labels by remember(conversationId) { mutableStateOf<List<String>>(emptyList()) }
    var offered by remember(conversationId) { mutableStateOf<List<String>>(emptyList()) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val thread = itemId == 0L
    val reading = rememberReadOpening()

    fun run(action: String, label: String = "") {
        open = false
        picking = null
        if (action == "unread") {
            reading.markUnread(conversationId, scope, { error = it }, onMarkedUnread) {
                api.emailAction(conversationId, itemId, action, label)
            }
            return
        }
        scope.launch {
            try {
                if (action == "read") {
                    reading.state.markRead(conversationId, clearHold = thread) { api.emailAction(conversationId, itemId, action, label) }
                } else {
                    api.emailAction(conversationId, itemId, action, label)
                }
                if (thread && action in setOf("delete", "spam")) onLeave()
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message
            }
        }
    }

    LaunchedEffect(open, conversationId) {
        if (open) {
            val got = try { api.emailLabels(conversationId) } catch (e: Exception) { e.rethrowCancellation(); null }
            labels = got?.labels.orEmpty()
            offered = got?.actions.orEmpty()
        }
    }
    Box(modifier) {
        if (thread) MoreIconButton({ open = true })
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            val what = if (thread) "thread" else "message"
            if (onReply != null && canReply) {
                DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Reply), text = { Text("Reply") }, onClick = { open = false; onReply(false) })
                DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.ReplyAll), text = { Text("Reply all") }, onClick = { open = false; onReply(true) })
            }
            if (!thread) extra?.invoke { open = false }
            val hasUserLabels = labelsOfTarget.any { !it.startsWith("\\") }
            val actions = if (receiveOnly) CommonEmailActions.filter { it in setOf("read", "unread", "star", "unstar") } else offered
            for (entry in emailMenuEntries(actions, thread, starred, archived, hasUserLabels)) {
                when (entry) {
                    "inbox" -> DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Inbox), text = { Text("Move to Inbox") }, onClick = { run("inbox") })
                    "archive" -> DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Archive), text = { Text("Archive") }, onClick = { run("archive") })
                    "delete" -> DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Delete), colors = destructiveMenuColors(), text = { Text("Delete $what") }, onClick = { run("delete") })
                    "read" -> DropdownMenuItem(leadingIcon = menuIcon(Glyphs.MarkRead), text = { Text("Mark read") }, onClick = { run("read") })
                    "unread" -> DropdownMenuItem(leadingIcon = menuIcon(Glyphs.MarkUnread), text = { Text("Mark unread") }, onClick = { run("unread") })
                    "star" -> DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Star), text = { Text("Star") }, onClick = { run("star") })
                    "unstar" -> DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Star), text = { Text("Unstar") }, onClick = { run("unstar") })
                    "label" -> DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Tag), text = { Text("Label…") }, onClick = { open = false; picking = "label" })
                    "move" -> DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Folder), text = { Text("Move to…") }, onClick = { open = false; picking = "move" })
                    "unlabel" -> DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Tag), text = { Text("Remove label…") }, onClick = { open = false; picking = "unlabel" })
                    "spam" -> if (thread) DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Flag), text = { Text("Report spam") }, onClick = { run("spam") })
                }
            }
            if (thread) extra?.invoke { open = false }
        }
    }
    picking?.let { mode ->
        val choices = if (mode == "unlabel") labelsOfTarget.filterNot { it.startsWith("\\") } else labels
        AlertDialog(
            onDismissRequest = { picking = null },
            title = { Text(when (mode) { "move" -> "Move to label"; "unlabel" -> "Remove label"; else -> "Add label" }) },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState())) {
                    if (choices.isEmpty()) Text("This account has no labels of its own.")
                    for (l in choices) TextButton(onClick = { run(mode, l) }) { Text(l) }
                }
            },
            confirmButton = {},
            dismissButton = { TextButton(onClick = { picking = null }) { Text("Cancel") } },
        )
    }
    error?.let {
        AlertDialog(onDismissRequest = { error = null }, title = { Text("Email action failed") },
            text = { Text(it, style = MaterialTheme.typography.bodyMedium) },
            confirmButton = { TextButton(onClick = { error = null }) { Text("OK") } })
    }
}
