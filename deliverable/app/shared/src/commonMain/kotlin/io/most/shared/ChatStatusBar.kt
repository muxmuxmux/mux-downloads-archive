package io.most.shared

import androidx.compose.animation.animateContentSize
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp

// The standard chat status bar (views.md "Chat status bar"): one framework for every chat that shows
// a status panel above its messages. A feature maps its data to a [StatusBarState]; the bar draws it
// collapsed to one line or expanded with rows, remembers which per [StatusBarState.key], caps its
// height and scrolls, and never covers the chat: it sits above the timeline and takes its own room.

/** What a bar's or a row's colour says; the same tones as Live Updates ([liveColor]). */
enum class StatusTone { Normal, Warning, Error, Success }

/** A progress: [fraction] 0..1, or null for one without an end. */
data class StatusProgress(val fraction: Float?)

/** An action: its label and what it does. */
data class StatusAction(val label: String, val onClick: () -> Unit)

/** One row of the expanded bar: what it is, its state, its own progress and an action. */
data class StatusRow(
    val key: String,
    val label: String,
    val state: String,
    val progress: StatusProgress? = null,
    val tone: StatusTone = StatusTone.Normal,
    /** A second line, such as "8 MB fetched". */
    val detail: String = "",
    val action: StatusAction? = null,
    /** A network's icon for the row, or "". */
    val icon: String = "",
)

/**
 * A chat's status bar. [key] names the kind of bar ("gphotos", "tracking", …): its expanded or
 * collapsed state is remembered per key. A [done] bar is one line that [dismissKey] lets the user
 * dismiss for good.
 */
data class StatusBarState(
    val key: String,
    val title: String,
    val summary: String = "",
    /** A network's icon at the start, or "". */
    val icon: String = "",
    val progress: StatusProgress? = null,
    val tone: StatusTone = StatusTone.Normal,
    val primary: StatusAction? = null,
    val rows: List<StatusRow> = emptyList(),
    val details: String = "",
    val actions: List<StatusAction> = emptyList(),
    val done: Boolean = false,
    /** Set on a done bar: the key under which its dismissal is remembered. */
    val dismissKey: String = "",
)

/**
 * Which bars are expanded, seen and dismissed. A kind of bar opens expanded the first time it is
 * seen and collapsed after that, unless the user left it expanded. [persist], when set by the
 * platform, keeps the choices across restarts; [load] restores them.
 */
object StatusBarMemory {
    private val expanded = mutableMapOf<String, Boolean>()
    private val seen = mutableSetOf<String>()
    private val dismissed = mutableSetOf<String>()
    var persist: ((expanded: Map<String, Boolean>, seen: Set<String>, dismissed: Set<String>) -> Unit)? = null

    fun load(expanded: Map<String, Boolean>, seen: Set<String>, dismissed: Set<String>) {
        this.expanded.putAll(expanded)
        this.seen += seen
        this.dismissed += dismissed
    }

    /** Whether a bar of [key] opens expanded, and marks the kind as seen. */
    fun open(key: String, done: Boolean): Boolean {
        val first = key !in seen
        seen += key
        if (first) save()
        return initialExpanded(expanded[key], first, done)
    }

    fun set(key: String, open: Boolean) {
        expanded[key] = open
        save()
    }

    fun isDismissed(dismissKey: String): Boolean = dismissKey.isNotBlank() && dismissKey in dismissed

    fun dismiss(dismissKey: String) {
        if (dismissKey.isBlank()) return
        dismissed += dismissKey
        save()
    }

    private fun save() {
        persist?.invoke(expanded.toMap(), seen.toSet(), dismissed.toSet())
    }

    /** For tests. */
    fun clear() {
        expanded.clear(); seen.clear(); dismissed.clear()
    }
}

/**
 * Whether a bar opens expanded: a done bar never does; otherwise as the user left this kind of bar
 * ([remembered]), else expanded the first time it is seen and collapsed after that.
 */
fun initialExpanded(remembered: Boolean?, firstView: Boolean, done: Boolean): Boolean = when {
    done -> false
    remembered != null -> remembered
    else -> firstView
}

/** The tone's colour. */
fun statusToneColor(tone: StatusTone): Color = Color(
    when (tone) {
        StatusTone.Normal -> liveColor(LiveTone.Normal)
        StatusTone.Warning -> liveColor(LiveTone.Delay)
        StatusTone.Error -> liveColor(LiveTone.Problem)
        StatusTone.Success -> 0xFF2E9E5B.toInt()
    }
)

/** The bar's share of the screen's height when expanded. */
const val StatusBarMaxShare = 0.4f

/**
 * The bar. It belongs above a chat's timeline in a Column, so it takes its own room instead of
 * covering messages. Tapping its line, or its chevron, expands and collapses it.
 */
@Composable
fun ChatStatusBar(state: StatusBarState, modifier: Modifier = Modifier) {
    var dismissed by remember(state.dismissKey) { mutableStateOf(StatusBarMemory.isDismissed(state.dismissKey)) }
    if (state.done && dismissed) return
    var expanded by remember(state.key) { mutableStateOf(StatusBarMemory.open(state.key, state.done)) }
    LaunchedEffect(state.done) { if (state.done) expanded = false }
    val density = LocalDensity.current
    val maxHeight = with(density) { LocalWindowInfo.current.containerSize.height.toDp() } * StatusBarMaxShare
    val c = MaterialTheme.colorScheme
    Surface(modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 4.dp), shape = RoundedCornerShape(14.dp),
        color = c.surfaceContainerHigh, tonalElevation = 2.dp) {
        Column(Modifier.animateContentSize()) {
            Row(Modifier.fillMaxWidth().clickable(enabled = !state.done || state.rows.isNotEmpty()) {
                expanded = !expanded
                StatusBarMemory.set(state.key, expanded)
            }.padding(horizontal = 12.dp, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                if (state.icon.isNotBlank()) {
                    NetworkIcon(state.icon, 20)
                    Spacer(Modifier.width(8.dp))
                }
                Column(Modifier.weight(1f)) {
                    Text(listOf(state.title, state.summary).filter { it.isNotBlank() }.joinToString(" · "),
                        style = MaterialTheme.typography.bodyMedium, fontWeight = FontWeight.Medium, maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        color = if (state.tone == StatusTone.Error) c.error else c.onSurface)
                    state.progress?.let { ProgressLine(it, state.tone, Modifier.padding(top = 4.dp)) }
                }
                state.primary?.let { TextButton(onClick = it.onClick) { Text(it.label) } }
                if (state.done && state.dismissKey.isNotBlank()) {
                    TextButton(onClick = { StatusBarMemory.dismiss(state.dismissKey); dismissed = true }) { Text("Dismiss") }
                } else if (state.rows.isNotEmpty() || state.details.isNotBlank() || state.actions.isNotEmpty()) {
                    Text(if (expanded) "⌃" else "⌄", style = MaterialTheme.typography.titleMedium, color = c.onSurfaceVariant,
                        modifier = Modifier.padding(start = 6.dp))
                }
            }
            if (expanded) {
                Column(Modifier.heightIn(max = maxHeight).verticalScroll(rememberScrollState())
                    .padding(start = 12.dp, end = 12.dp, bottom = 8.dp)) {
                    StatusRows(state.rows)
                    if (state.details.isNotBlank()) Text(state.details, style = MaterialTheme.typography.bodySmall,
                        color = c.onSurfaceVariant, modifier = Modifier.padding(top = 6.dp))
                    if (state.actions.isNotEmpty()) Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                        for (a in state.actions) TextButton(onClick = a.onClick) { Text(a.label) }
                    }
                }
            }
        }
    }
}

/** The rows of a status bar, also used on its own (Settings → Google Photos). */
@Composable
fun StatusRows(rows: List<StatusRow>, modifier: Modifier = Modifier) {
    val c = MaterialTheme.colorScheme
    Column(modifier) {
        for (r in rows) {
            Row(Modifier.fillMaxWidth().padding(vertical = 3.dp), verticalAlignment = Alignment.CenterVertically) {
                if (r.icon.isNotBlank()) {
                    NetworkIcon(r.icon, 16)
                    Spacer(Modifier.width(6.dp))
                }
                Column(Modifier.weight(1f)) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(r.label, style = MaterialTheme.typography.bodySmall, fontWeight = FontWeight.Medium,
                            modifier = Modifier.width(64.dp), maxLines = 1)
                        Text(r.state, style = MaterialTheme.typography.bodySmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
                            color = if (r.tone == StatusTone.Error) c.error else c.onSurfaceVariant, modifier = Modifier.weight(1f))
                        if (r.detail.isNotBlank()) Text(r.detail, style = MaterialTheme.typography.labelSmall, color = c.onSurfaceVariant)
                    }
                    r.progress?.let { ProgressLine(it, r.tone, Modifier.padding(top = 2.dp)) }
                }
                r.action?.let { TextButton(onClick = it.onClick) { Text(it.label, style = MaterialTheme.typography.labelMedium) } }
            }
        }
    }
}

@Composable
private fun ProgressLine(p: StatusProgress, tone: StatusTone, modifier: Modifier) {
    val color = statusToneColor(tone)
    val f = p.fraction
    if (f != null) LinearProgressIndicator(progress = { f.coerceIn(0f, 1f) }, modifier.fillMaxWidth(), color = color)
    else LinearProgressIndicator(modifier.fillMaxWidth(), color = color)
}
