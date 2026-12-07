package io.most.shared

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.LocalTextStyle
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

// The mux assistant's replies (mux-ai.md "Replies"): one bubble from the first streamed token to the
// stored item, rendered as Markdown, with the running turn's live status in it, in the chat header
// and on the hub row.

/** A turn's live state, from Core's muxai.status (core-api.md). */
data class MuxAIStatus(
    val turnId: String = "",
    /** The history ID the next reply text is stored under. */
    val itemId: String = "",
    /** thinking, tool, typing, approval or working; idle ends the status. */
    val state: String = "",
    val label: String = "",
    /** A rule's background turn, shown on the hub row only. */
    val background: Boolean = false,
) {
    val text: String get() = muxAIStatusLabel(state, label)
}

/** The words a status shows: Core's label, else the state's own. */
fun muxAIStatusLabel(state: String, label: String = ""): String = label.ifBlank {
    when (state) {
        "thinking" -> "Thinking…"
        "typing" -> "Typing…"
        "approval" -> "Waiting for your approval"
        "tool", "working" -> "Working…"
        else -> ""
    }
}

private fun JsonObject.muxStr(key: String): String = (this[key] as? JsonPrimitive)?.content.orEmpty()

/** The status a muxai.status event carries, or null for any other event. */
fun parseMuxAIStatus(evt: JsonObject): MuxAIStatus? {
    if (evt.type() != "muxai.status") return null
    return MuxAIStatus(turnId = evt.muxStr("turn_id"), itemId = evt.muxStr("item_id"), state = evt.muxStr("state"),
        label = evt.muxStr("label"), background = evt.muxStr("background") == "true")
}

/** The list content type of a reply's row, streaming or stored. */
const val MuxAIReplyContentType = "muxai_reply"

/** The list key of a reply's row, the same while it streams and once it is stored. */
fun muxAIReplyKey(itemId: String): String = "muxai-reply:$itemId"

/** The history ID of a stored mux assistant reply, read without decoding the whole payload. */
fun Item.muxAIReplyId(): String? {
    if (kind != "message") return null
    val mi = (payload as? JsonObject)?.get("muxai") as? JsonObject ?: return null
    if ((mi["kind"] as? JsonPrimitive)?.content != "assistant") return null
    return (mi["id"] as? JsonPrimitive)?.content?.takeIf { it.isNotEmpty() }
}

/** A timeline row's key: a mux assistant reply's by its history ID, any other item's by its ID. */
fun Item.channelRowKey(): Any = muxAIReplyId()?.let(::muxAIReplyKey) ?: id

/** One reply as it streams: the history ID it is stored under and its text so far. */
data class MuxAILiveReply(val itemId: String, val text: String)

/** The replies streaming in, the live status and whether a turn runs (core-api.md "mux assistant"). */
data class MuxAIStream(
    val replies: List<MuxAILiveReply> = emptyList(),
    /** The interactive turn's live status; null when idle. */
    val status: MuxAIStatus? = null,
    val running: Boolean = false,
    /** The reply the turn is on now, so a failed turn drops only its unstored text. */
    val currentId: String = "",
) {
    /** The next state after [evt], for the mux assistant conversation [conversationId]. */
    fun after(evt: JsonObject, conversationId: Long): MuxAIStream {
        if (evt.long("conversation_id") != conversationId) return this
        return when (evt.type()) {
            "muxai.delta" -> {
                val id = evt.muxStr("item_id")
                val text = evt.muxStr("text")
                val i = replies.indexOfLast { it.itemId == id }
                val next = if (i >= 0) replies.toMutableList().also { it[i] = it[i].copy(text = it[i].text + text) }
                    else replies + MuxAILiveReply(id, text)
                copy(replies = next, running = true, currentId = id)
            }
            "muxai.status" -> {
                val s = parseMuxAIStatus(evt) ?: return this
                when {
                    s.background -> this
                    s.state == "idle" || s.state.isEmpty() -> copy(status = null)
                    else -> copy(status = s, running = true, currentId = s.itemId.ifEmpty { currentId })
                }
            }
            "muxai.turn" -> when (evt.muxStr("status")) {
                "awaiting_approval" -> copy(running = false,
                    status = (status ?: MuxAIStatus(itemId = currentId)).copy(state = "approval", label = muxAIStatusLabel("approval")))
                // A failed turn never stores the text it was streaming.
                "failed", "capped" -> copy(running = false, status = null, replies = replies.filterNot { it.itemId == currentId })
                else -> copy(running = false, status = null)
            }
            else -> this
        }
    }

    /** Without the replies the timeline already shows as stored items. */
    fun settled(stored: Set<String>): MuxAIStream =
        if (replies.none { it.itemId in stored }) this else copy(replies = replies.filterNot { it.itemId in stored })

    /**
     * The rows below the stored items, oldest first: each reply not stored yet, then the bubble of
     * the reply the status names while it has no text yet.
     */
    fun liveRows(stored: Set<String>): List<MuxAIReplyView> {
        val rows = replies.filter { it.itemId !in stored }
            .map { MuxAIReplyView(it.itemId, it.text, status?.takeIf { s -> s.itemId == it.itemId }) }
        val s = status ?: return rows
        if (s.itemId.isEmpty() || s.itemId in stored || replies.any { it.itemId == s.itemId }) return rows
        return rows + MuxAIReplyView(s.itemId, "", s)
    }
}

/** What one reply bubble shows; built the same way for a streaming reply and for its stored item. */
data class MuxAIReplyView(
    val itemId: String,
    /** The reply's raw Markdown. */
    val markdown: String,
    /** The live status shown with it, while the turn is on this reply. */
    val status: MuxAIStatus? = null,
) {
    val key: String get() = muxAIReplyKey(itemId)
}

/** A stored reply's view, or null for any other item. */
fun Item.muxAIReplyView(): MuxAIReplyView? {
    val id = muxAIReplyId() ?: return null
    return MuxAIReplyView(id, muxAI()?.text ?: summary)
}

/** A list's stored replies by item ID, and their history IDs. */
class MuxAIReplies(val byItem: Map<Long, MuxAIReplyView>) {
    val stored: Set<String> = byItem.values.mapTo(HashSet()) { it.itemId }
}

/** The stored replies of the last item list seen, so they are read once per list, not per frame. */
class MuxAIReplyCache {
    private var last: List<Item>? = null
    private var replies = None

    fun of(items: List<Item>): MuxAIReplies {
        if (items !== last) {
            last = items
            replies = MuxAIReplies(items.mapNotNull { it.muxAIReplyView()?.let { v -> it.id to v } }.toMap())
        }
        return replies
    }

    companion object {
        val None = MuxAIReplies(emptyMap())
    }
}

/** This reply with [status] when the status is on it. */
fun MuxAIReplyView.withStatus(status: MuxAIStatus?): MuxAIReplyView {
    val s = status?.takeIf { it.itemId == itemId }
    return if (s == this.status) this else copy(status = s)
}

/** The reply bubble's size and spacing: one object for every reply, streaming or stored. */
class MuxAIBubbleStyle internal constructor(
    val gutter: Dp, val minWidth: Dp, val maxWidth: Dp, val horizontalPadding: Dp, val verticalPadding: Dp, val corner: Dp,
) {
    companion object {
        /**
         * The mux chat is a 1:1 with no sender avatar beside replies, so a reply starts at the normal
         * left margin (views.md "Channel view"), with room for code and tables.
         */
        val Reply = MuxAIBubbleStyle(gutter = 0.dp, minWidth = 80.dp, maxWidth = 340.dp, horizontalPadding = 10.dp,
            verticalPadding = 6.dp, corner = 16.dp)
    }
}

/**
 * Everything that sizes a reply bubble: its style, its Markdown blocks, and the status text it
 * shows while it has no text. The status chip over a reply with text sits outside the layout, so
 * it is not part of this.
 */
data class MuxAIReplyLayout(
    val style: MuxAIBubbleStyle,
    val blocks: List<MdBlock>,
    val placeholder: String?,
    /** A stored reply that is only emoji shows them large, without a bubble (views.md "Jumbo emoji"). */
    val jumbo: List<JumboPart>? = null,
)

/**
 * [stored] is true once the reply is a stored item: only then can it turn into jumbo emoji, so a
 * reply never changes shape while it streams.
 */
fun muxAIReplyLayout(view: MuxAIReplyView, stored: Boolean = false): MuxAIReplyLayout = MuxAIReplyLayout(
    style = MuxAIBubbleStyle.Reply,
    blocks = parseMarkdown(view.markdown, MdFlavor.Assistant),
    placeholder = if (view.markdown.isEmpty()) view.status?.text?.ifEmpty { null } else null,
    jumbo = if (stored && view.status == null) jumboEmoji(view.markdown) else null,
)

/** The chip over a reply with text: its status, as "Typing…". */
fun muxAIReplyChip(view: MuxAIReplyView): String? =
    view.status?.text?.takeIf { view.markdown.isNotEmpty() && it.isNotEmpty() }

/** Copy: the raw Markdown. Copy text: the text without Markdown marks (mux-ai.md "Replies"). */
fun muxAICopyRaw(view: MuxAIReplyView): String = view.markdown
fun muxAICopyText(view: MuxAIReplyView): String = markdownPlainText(view.markdown, MdFlavor.Assistant)

/**
 * A mux assistant reply: the same composable while it streams ([item] null) and once stored, so
 * its width, padding, text style and renderer never change (mux-ai.md "Replies").
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun MuxAIReplyRow(view: MuxAIReplyView, item: Item?, actions: MessageActions?, onLocalLink: (String) -> Unit = {}) {
    val layout = remember(view.markdown, view.status, item != null) { muxAIReplyLayout(view, stored = item != null) }
    val style = layout.style
    val chip = muxAIReplyChip(view)
    val chipContent: (@Composable () -> Unit)? = if (chip != null) { { StatusChip(chip) } } else null
    var menu by remember { mutableStateOf(false) }
    var info by remember { mutableStateOf(false) }
    var raw by remember { mutableStateOf(false) }
    val clipboard = LocalClipboardManager.current
    Row(Modifier.fillMaxWidth().padding(vertical = 2.dp)) {
        Spacer(Modifier.width(style.gutter))
        Box {
            val jumbo = layout.jumbo
            if (jumbo != null) {
                // Only emoji, once stored: large and without a bubble, like other chats' messages.
                JumboEmojiRow(null, jumbo, Modifier.messageContextClick { menu = true }.combinedClickable(onClick = {}, onLongClickLabel = "Message actions",
                    onLongClick = { menu = true }))
            } else OverhangingChip(chip = chipContent) {
                Column(
                    Modifier.sizeIn(minWidth = style.minWidth, maxWidth = style.maxWidth).clip(RoundedCornerShape(style.corner))
                        .background(MaterialTheme.colorScheme.surfaceVariant)
                        .messageContextClick { menu = true }
                        .combinedClickable(onClick = {}, onLongClickLabel = "Message actions", onLongClick = { menu = true })
                        .padding(horizontal = style.horizontalPadding, vertical = style.verticalPadding),
                ) {
                    if (layout.placeholder != null) {
                        Text(layout.placeholder, fontStyle = FontStyle.Italic, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    } else {
                        MarkdownView(view.markdown, "", flavor = MdFlavor.Assistant, textStyle = LocalTextStyle.current,
                            onMuxLocalLink = onLocalLink)
                    }
                }
            }
            DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                if (view.markdown.isNotEmpty()) {
                    MenuItem("Copy", MenuGlyphs.Copy, onClick = { menu = false; clipboard.setText(AnnotatedString(muxAICopyRaw(view))) })
                    MenuItem("Copy text", MenuGlyphs.Copy, onClick = { menu = false; clipboard.setText(AnnotatedString(muxAICopyText(view))) })
                }
                SpeakMessageMenuItem(remember(view.markdown) { muxMessageSpeech(view.markdown) }) { menu = false }
                if (item != null) {
                    val deleteForMe = actions?.onDeleteForMe
                    if (deleteForMe != null) {
                        MenuItem("Delete for me", MenuGlyphs.Delete, onClick = { menu = false; deleteForMe(item) }, destructive = true)
                    }
                    MenuItem("Info", MenuGlyphs.Info, onClick = { menu = false; info = true })
                    MenuItem("View raw data", MenuGlyphs.Code, onClick = { menu = false; raw = true })
                }
            }
        }
    }
    if (item != null && info) MessageInfoDialog(item, onDismiss = { info = false }, extra = { MuxAIInfoLines(item) })
    if (item != null && raw) RawDataDialog(item) { raw = false }
}

/**
 * [content] with [chip] over its bottom edge, near the end. The chip takes no room: the size is
 * [content]'s alone, so it comes and goes without moving anything.
 */
@Composable
private fun OverhangingChip(chip: (@Composable () -> Unit)?, content: @Composable () -> Unit) {
    Layout(content = {
        content()
        chip?.invoke()
    }) { measurables, constraints ->
        val main = measurables[0].measure(constraints)
        val tag = measurables.getOrNull(1)?.measure(Constraints())
        layout(main.width, main.height) {
            main.place(0, 0)
            if (tag != null) tag.place(maxOf(0, main.width - tag.width - 8.dp.roundToPx()), main.height - tag.height / 2)
        }
    }
}

@Composable
private fun StatusChip(label: String) {
    Text(label, style = MaterialTheme.typography.labelSmall, fontStyle = FontStyle.Italic,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.clip(RoundedCornerShape(10.dp)).background(MaterialTheme.colorScheme.surface)
            .padding(horizontal = 6.dp, vertical = 1.dp))
}

/** The chat header's subtitle while a turn runs (views.md "Channel view"). */
@Composable
fun MuxAIHeaderStatus(stream: MuxAIStream) {
    val label = stream.status?.text?.takeIf { it.isNotEmpty() } ?: return
    Text(label, style = MaterialTheme.typography.labelSmall, fontStyle = FontStyle.Italic,
        color = MaterialTheme.colorScheme.primary, maxLines = 1)
}

/** The live statuses of mux assistant turns, by conversation, for the hub rows (views.md "Hub list"). */
object MuxAIStatusState {
    val statuses = MutableStateFlow<Map<Long, List<MuxAIStatus>>>(emptyMap())
}

/** The statuses after [evt]: one per running turn; idle or a stopped turn removes its own. */
fun muxAIHubStatuses(current: Map<Long, List<MuxAIStatus>>, evt: JsonObject): Map<Long, List<MuxAIStatus>> {
    if (evt.type() == "core.ready") return emptyMap()
    val conv = evt.long("conversation_id") ?: return current
    val turn = evt.muxStr("turn_id")
    val list = current[conv].orEmpty()
    val next = when (evt.type()) {
        "muxai.status" -> {
            val s = parseMuxAIStatus(evt) ?: return current
            val others = list.filterNot { it.turnId == s.turnId }
            if (s.state == "idle" || s.state.isEmpty()) others else others + s
        }
        "muxai.turn" -> {
            val others = list.filterNot { it.turnId == turn }
            if (evt.muxStr("status") == "awaiting_approval") {
                others + MuxAIStatus(turnId = turn, state = "approval", label = muxAIStatusLabel("approval"))
            } else others
        }
        else -> return current
    }
    return if (next.isEmpty()) current - conv else current + (conv to next)
}

/** The hub row's status line: an interactive turn's, else a background turn's "Working…". */
fun muxAIHubLabel(statuses: List<MuxAIStatus>): String? =
    (statuses.lastOrNull { !it.background } ?: statuses.lastOrNull())?.text?.takeIf { it.isNotEmpty() }

/** Keeps [MuxAIStatusState] current from Core's events. */
@Composable
fun MuxAIStatusSync(api: Api) {
    LaunchedEffect(api) {
        api.client.events.collect { evt ->
            val next = muxAIHubStatuses(MuxAIStatusState.statuses.value, evt)
            if (next !== MuxAIStatusState.statuses.value) MuxAIStatusState.statuses.value = next
        }
    }
}

/** A hub row's live mux assistant status, or null (views.md "Hub list"). */
@Composable
fun muxAIHubStatus(conversationIds: Collection<Long>): String? {
    val all by MuxAIStatusState.statuses.collectAsState()
    if (all.isEmpty()) return null
    return conversationIds.firstNotNullOfOrNull { id -> all[id]?.let(::muxAIHubLabel) }
}
