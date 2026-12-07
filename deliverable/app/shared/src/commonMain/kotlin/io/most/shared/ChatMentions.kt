package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.OffsetMapping
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.input.TransformedText
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
internal data class ChatMentionSpan(val id: String, val start: Int, val end: Int)

@Serializable
internal data class ChatMentionContext(
    @SerialName("conversation_id") val conversationId: Long,
    @SerialName("profile_id") val profileId: String,
    val mentions: List<ChatMentionSpan>,
) {
    fun shifted(by: Int) = copy(mentions = mentions.map { it.copy(start = it.start + by, end = it.end + by) })

    fun updated(before: String, after: String): ChatMentionContext? {
        if (before == after) return this
        val edit = mentionTextEdit(before, after)
        val shift = edit.newEnd - edit.oldEnd
        val remaining = mentions.mapNotNull { span ->
            val mapped = when {
                span.end <= edit.start -> span
                span.start >= edit.oldEnd -> span.copy(start = span.start + shift, end = span.end + shift)
                else -> null
            } ?: return@mapNotNull null
            mapped.takeIf {
                it.start in after.indices && it.end in (it.start + 1)..after.length &&
                    after.getOrNull(it.start - 1)?.mentionAdjacent() != true &&
                    after.getOrNull(it.end)?.mentionAdjacent() != true &&
                    after.substring(it.start, it.end) == before.substring(span.start, span.end)
            }
        }
        return copy(mentions = remaining).takeIf { remaining.isNotEmpty() }
    }

    fun forSending(draft: String): ChatMentionContext = shifted(draft.trimStart().length - draft.length)
}

internal data class ChatMentionScope(val conversationId: Long, val profileId: String) {
    fun contains(context: ChatMentionContext) = context.conversationId == conversationId && context.profileId == profileId
}

@Serializable
internal data class ChatMentionCandidate(
    val id: String,
    val name: String,
    val handle: String = "",
    val avatar: String = "",
)

internal data class MentionToken(val start: Int, val end: Int, val search: String)
private data class MentionTextEdit(val start: Int, val oldEnd: Int, val newEnd: Int)

private fun mentionTextEdit(before: String, after: String): MentionTextEdit {
    val start = before.commonPrefixWith(after).length
    val suffix = before.substring(start).commonSuffixWith(after.substring(start)).length
    return MentionTextEdit(start, before.length - suffix, after.length - suffix)
}

private fun Char.mentionAdjacent(): Boolean = isLetterOrDigit() || this in "_@" ||
    category == CharCategory.NON_SPACING_MARK || category == CharCategory.COMBINING_SPACING_MARK

private fun Char.mentionWord(): Boolean = this != '@' && (mentionAdjacent() || this in ".-")

internal fun mentionToken(editor: TextFieldValue, spans: List<ChatMentionSpan>): MentionToken? {
    if (!editor.selection.collapsed || editor.composition != null) return null
    val text = editor.text
    val caret = editor.selection.start
    var start = caret
    while (start > 0 && text[start - 1].mentionWord()) start--
    if (text.getOrNull(start - 1) != '@') return null
    start--
    val previous = text.getOrNull(start - 1)
    if (previous != null && !previous.isWhitespace() && previous !in "([{“‘") return null
    var end = caret
    while (end < text.length && text[end].mentionWord()) end++
    while (end > caret && text[end - 1] in ".-") end--
    if (spans.any { start < it.end && it.start < end }) return null
    return MentionToken(start, end, text.substring(start + 1, caret))
}

internal fun activateMention(before: String, after: TextFieldValue, activeStart: Int?, spans: List<ChatMentionSpan>): Int? {
    val candidate = after.copy(composition = null)
    val token = mentionToken(candidate, spans) ?: return activeStart?.takeIf {
        after.composition != null && after.text.getOrNull(it) == '@'
    }
    if (token.start == activeStart) return activeStart
    val edit = mentionTextEdit(before, after.text)
    return token.start.takeIf {
        it == edit.start && edit.newEnd > it && (edit.newEnd == it + 1 || after.composition != null)
    }
}

internal fun filterMentionCandidates(candidates: List<ChatMentionCandidate>, query: String): List<ChatMentionCandidate> {
    val match = LocalNameQuery(query)
    return candidates.mapNotNull { candidate ->
        val rank = maxOf(match.name(candidate.name), match.identifier(candidate.handle.removePrefix("@")))
        if (match.empty || rank != LocalNameMatch.None) candidate to rank else null
    }.sortedWith(compareByDescending<Pair<ChatMentionCandidate, LocalNameMatch>> { it.second }
        .thenBy { it.first.name.lowercase() }.thenBy { it.first.handle.lowercase() }.thenBy { it.first.id }).map { it.first }
}

internal fun insertMention(
    editor: TextFieldValue, token: MentionToken, candidate: ChatMentionCandidate,
    scope: ChatMentionScope, before: ChatMentionContext?,
): Pair<TextFieldValue, ChatMentionContext> {
    val name = candidate.name.lineSequence().joinToString(" ").trim().removePrefix("@").take(255)
        .trimEnd { it.isHighSurrogate() }
    val label = "@$name"
    val suffix = editor.text.getOrNull(token.end)
    val space = if (suffix == null) " " else ""
    val text = editor.text.replaceRange(token.start, token.end, label + space)
    val span = ChatMentionSpan(candidate.id, token.start, token.start + label.length)
    val remaining = before?.updated(editor.text, text)?.mentions.orEmpty()
    val caret = span.end + if (space.isNotEmpty() || suffix?.isWhitespace() == true) 1 else 0
    return TextFieldValue(text, TextRange(caret)) to
        ChatMentionContext(scope.conversationId, scope.profileId, (remaining + span).sortedBy { it.start })
}

private suspend fun Api.mentionCandidates(scope: ChatMentionScope): List<ChatMentionCandidate> =
    client.request("channel.mention_candidates", buildJsonObject {
        put("conversation_id", scope.conversationId)
        put("profile_id", scope.profileId)
    })

@Composable
internal fun MentionField(
    api: Api?,
    scope: ChatMentionScope?,
    draft: String,
    context: ChatMentionContext?,
    onDraft: (String, ChatMentionContext?) -> Unit,
    modifier: Modifier = Modifier,
    /** The caret, for the voice panel's insertion point (views.md "Voice"). */
    onCursor: ((Int) -> Unit)? = null,
) {
    var editor by remember { mutableStateOf(TextFieldValue(draft, TextRange(draft.length))) }
    var activeStart by remember(scope) { mutableStateOf<Int?>(null) }
    val current = if (editor.text == draft) editor else TextFieldValue(draft, TextRange(draft.length))
    SideEffect {
        if (editor != current) {
            editor = current
            activeStart = null
        }
        onCursor?.invoke(current.selection.max)
    }
    val spans = context?.mentions.orEmpty()
    val token = mentionToken(current, spans).takeIf { activeStart != null && it?.start == activeStart && spans.size < 32 }
    var candidates by remember(api, scope, token?.start) { mutableStateOf(emptyList<ChatMentionCandidate>()) }
    LaunchedEffect(api, scope, token?.start) {
        if (api == null || scope == null || token == null) return@LaunchedEffect
        suspend fun load() {
            candidates = try { api.mentionCandidates(scope) }
            catch (e: Exception) { e.rethrowCancellation(); emptyList() }
        }
        load()
        api.client.events.collect { event ->
            val conversation = event["conversation"] as? JsonObject
            if (event.type() == "core.ready" ||
                event.type() == "conversation.changed" && conversation?.long("id") == scope.conversationId) load()
        }
    }
    val choices = remember(candidates, token?.search) {
        token?.let { filterMentionCandidates(candidates, it.search) }.orEmpty()
    }
    var selected by remember(choices) { mutableIntStateOf(0) }
    val listState = rememberLazyListState()
    LaunchedEffect(selected, choices.size) {
        if (selected in choices.indices && listState.layoutInfo.visibleItemsInfo.none { it.index == selected }) {
            listState.scrollToItem(selected)
        }
    }

    fun pick(candidate: ChatMentionCandidate) {
        if (token == null || scope == null) return
        val (updated, picked) = insertMention(current, token, candidate, scope, context)
        editor = updated
        activeStart = null
        onDraft(updated.text, picked)
    }

    Column(modifier) {
        if (choices.isNotEmpty()) Surface(shape = RoundedCornerShape(12.dp),
            color = MaterialTheme.colorScheme.surfaceContainer, modifier = Modifier.fillMaxWidth().padding(bottom = 4.dp)) {
            LazyColumn(state = listState, modifier = Modifier.heightIn(max = 200.dp)) {
                itemsIndexed(choices, key = { _, candidate -> candidate.id }) { index, candidate ->
                    Row(Modifier.fillMaxWidth()
                        .then(if (index == selected) Modifier.background(MaterialTheme.colorScheme.secondaryContainer) else Modifier)
                        .clickable { pick(candidate) }.heightIn(min = 44.dp).padding(horizontal = 14.dp, vertical = 8.dp),
                        horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                        Avatar(candidate.name, "", candidate.avatar, api, size = 28)
                        Column(Modifier.weight(1f)) {
                            Text(candidate.name, style = MaterialTheme.typography.bodyMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            if (candidate.handle.isNotBlank() && candidate.handle.removePrefix("@") != candidate.name.removePrefix("@")) {
                                Text("@" + candidate.handle.removePrefix("@"), style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            }
                        }
                    }
                }
            }
        }
        val mark = MaterialTheme.colorScheme.primary
        RoundedMessageField(current, { next ->
            val updated = context?.updated(current.text, next.text)
            editor = next
            activeStart = if (scope != null) activateMention(current.text, next, activeStart, updated?.mentions.orEmpty()) else null
            if (next.text != current.text) onDraft(next.text, updated)
        }, Modifier.fillMaxWidth().onFocusChanged { if (!it.hasFocus) activeStart = null }
            .onPreviewKeyEvent { event ->
                if (event.type != KeyEventType.KeyDown || choices.isEmpty()) false else when (event.key) {
                    Key.DirectionDown -> { selected = (selected + 1).coerceAtMost(choices.lastIndex); true }
                    Key.DirectionUp -> { selected = (selected - 1).coerceAtLeast(0); true }
                    Key.Enter -> { pick(choices[selected]); true }
                    Key.Escape -> { activeStart = null; true }
                    else -> false
                }
            },
            VisualTransformation { text ->
                val annotated = AnnotatedString.Builder(text)
                for (span in spans) {
                    if (span.start >= 0 && span.end <= text.length && span.end > span.start) {
                        annotated.addStyle(SpanStyle(color = mark, fontWeight = FontWeight.SemiBold), span.start, span.end)
                    }
                }
                TransformedText(annotated.toAnnotatedString(), OffsetMapping.Identity)
            })
    }
}
