package io.most.shared

import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.State
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

/** One person typing in one conversation, until [until] (epoch ms) unless refreshed. */
data class Typer(val name: String, val recording: Boolean, val until: Long)

/**
 * Who is typing, per conversation, from the core's "typing" events (views.md "Channel view").
 * One store serves the chat, the person view and the hub rows. Readers wrap their lookup in
 * derivedStateOf, so a refresh that changes only an expiry recomposes nothing. Nothing is stored.
 */
class TypingStore {
    private val byConversation = mutableStateMapOf<Long, Map<Long, Typer>>()

    /** Everyone typing in [conversationIds], the earliest starter first. */
    fun typers(conversationIds: Collection<Long>): List<Typer> =
        if (byConversation.isEmpty()) emptyList()
        else conversationIds.flatMap { byConversation[it]?.values.orEmpty() }

    /** Applies one core event; ignores everything but "typing". */
    fun onEvent(evt: JsonObject, now: Long) {
        if (evt.type() != "typing") return
        val conv = evt.long("conversation_id") ?: return
        val who = evt.long("identity_id") ?: return
        val typing = (evt["typing"] as? JsonPrimitive)?.content == "true"
        val current = byConversation[conv].orEmpty()
        if (!typing) {
            if (who !in current) return
            val rest = current - who
            if (rest.isEmpty()) byConversation.remove(conv) else byConversation[conv] = rest
            return
        }
        val timeout = (evt.long("timeout_ms") ?: 0L).coerceIn(MIN_TIMEOUT_MS, MAX_TIMEOUT_MS)
        val name = (evt["sender_name"] as? JsonPrimitive)?.content.orEmpty()
        val recording = (evt["recording"] as? JsonPrimitive)?.content == "true"
        // A refresh keeps the typer's place: LinkedHashMap keeps the first insertion's order.
        byConversation[conv] = LinkedHashMap(current).apply { put(who, Typer(name, recording, now + timeout)) }
    }

    /** Drops typers whose time ran out; returns the next expiry, or null when nobody types. */
    fun expire(now: Long): Long? {
        var next: Long? = null
        for ((conv, typers) in byConversation.toMap()) {
            val live = typers.filterValues { it.until > now }
            if (live.size != typers.size) {
                if (live.isEmpty()) byConversation.remove(conv) else byConversation[conv] = live
            }
            live.values.minOfOrNull { it.until }?.let { next = minOf(next ?: it, it) }
        }
        return next
    }

    /** Follows the core's events until cancelled, sleeping until the next expiry. */
    suspend fun run(events: Flow<JsonObject>) = coroutineScope {
        launch { events.collect { onEvent(it, nowMillis()) } }
        snapshotFlow { byConversation.values.minOfOrNull { t -> t.values.minOf { it.until } } }.collectLatest { next ->
            var due = next ?: return@collectLatest
            while (true) {
                delay((due - nowMillis()).coerceAtLeast(0L) + 1)
                due = expire(nowMillis()) ?: break
            }
        }
    }

    companion object {
        const val MIN_TIMEOUT_MS = 1_000L
        const val MAX_TIMEOUT_MS = 30_000L
    }
}

/**
 * The typing line's text: "typing…" in a 1:1, "Alice is typing…", "Alice and Bob are typing…",
 * "Alice, Bob and Carol are typing…" or "Alice, Bob and 2 others are typing…" in a group, and
 * "recording…" when everyone typing is recording a voice note. Null when nobody is typing.
 */
fun typingLabel(typers: List<Typer>, isGroup: Boolean): String? {
    if (typers.isEmpty()) return null
    val recording = typers.all { it.recording }
    val verb = if (recording) "recording…" else "typing…"
    if (!isGroup) return verb
    val names = typers.map { it.name.ifBlank { "Someone" } }.distinct()
    val who = when (names.size) {
        1 -> names[0]
        2 -> "${names[0]} and ${names[1]}"
        3 -> "${names[0]}, ${names[1]} and ${names[2]}"
        else -> "${names[0]}, ${names[1]} and ${names.size - 2} others"
    }
    return if (names.size == 1) "$who is $verb" else "$who are $verb"
}

/** The typing label for [conversationIds], recomputed only when the label itself changes. */
@Composable
fun rememberTypingLabel(store: TypingStore, conversationIds: List<Long>, isGroup: Boolean): State<String?> =
    remember(store, conversationIds, isGroup) { derivedStateOf { typingLabel(store.typers(conversationIds), isGroup) } }

/** A bubble with three animated dots and the typing label, under the newest message. */
@Composable
fun TypingBubble(label: String?) {
    if (label == null) return
    Row(verticalAlignment = Alignment.CenterVertically,
        modifier = Modifier.padding(horizontal = 4.dp, vertical = 2.dp).semantics { contentDescription = label }) {
        Row(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier.clip(RoundedCornerShape(16.dp)).background(MaterialTheme.colorScheme.surfaceVariant)
                .padding(horizontal = 12.dp, vertical = 10.dp)) {
            TypingDots()
        }
        Spacer(Modifier.width(8.dp))
        Text(label, style = MaterialTheme.typography.labelMedium, fontStyle = FontStyle.Italic, maxLines = 1,
            overflow = TextOverflow.Ellipsis, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

/** Three dots pulsing in turn; only this small node redraws each frame. */
@Composable
private fun TypingDots() {
    val transition = rememberInfiniteTransition(label = "typing")
    val phase by transition.animateFloat(0f, 3f, infiniteRepeatable(tween(1_200, easing = LinearEasing), RepeatMode.Restart), label = "phase")
    val color = MaterialTheme.colorScheme.onSurfaceVariant
    repeat(3) { i ->
        // Read in the layer block, so the animation redraws without recomposing.
        Box(Modifier.size(6.dp).graphicsLayer { alpha = dotAlpha(phase, i) }.clip(CircleShape).background(color))
    }
}

/** A dot is brightest while the phase passes it. */
internal fun dotAlpha(phase: Float, index: Int): Float {
    val d = ((phase - index) % 3f + 3f) % 3f
    return if (d < 1f) 1f - 0.6f * d else 0.4f
}
