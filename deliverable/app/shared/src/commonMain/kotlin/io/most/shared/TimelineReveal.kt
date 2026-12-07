package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import kotlin.math.roundToInt

// The source icon and swipe-left details (views.md "Message bubbles").

/** The list's reveal offset after a horizontal drag by [dx]: from 0 (closed) to -[maxPx] (open). */
fun revealOffset(current: Float, dx: Float, maxPx: Float): Float = (current + dx).coerceIn(-maxPx, 0f)

/** How far the gutter has faded in, 0 closed to 1 fully open. */
fun revealProgress(offset: Float, maxPx: Float): Float = if (maxPx <= 0f || offset >= 0f) 0f else (-offset / maxPx).coerceIn(0f, 1f)

/** The reveal's time: the clock time, with the date above it when it isn't today. */
data class RevealTime(val date: String?, val time: String)

private val RevealWeekdays = listOf("Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun")
private val RevealMonths = listOf("Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec")

/** "14:05" today; "Mon 23 Nov" over "14:05" on another day, with the year when it differs from [now]'s. */
fun revealTime(ts: Long, now: Long, zone: String): RevealTime {
    val t = zoneParts(ts, zone)
    val n = zoneParts(now, zone)
    val time = "${t.hour}:${t.minute.toString().padStart(2, '0')}"
    if (t.epochDay == n.epochDay) return RevealTime(null, time)
    val date = "${RevealWeekdays[t.weekday - 1]} ${t.day} ${RevealMonths[t.month - 1]}" + if (t.year != n.year) " ${t.year}" else ""
    return RevealTime(date, time)
}

/** A merged timeline can already know about routes whose messages have not arrived on the page. */
internal fun showTimelineSources(available: List<Long>, entries: List<TimelineEntry>): Boolean =
    (available + entries.mapNotNull { it.item?.conversationId }).filter { it > 0 }.distinct().size > 1

internal fun inlineMessageNetworkLabel(network: String, account: String?): String =
    listOfNotNull(networkLabel(network), account?.takeIf { it.isNotBlank() }).joinToString(" · ")

@Composable
internal fun MessageSourceIcon(
    network: String, account: String?, onSelect: (() -> Unit)? = null, badge: Boolean = false,
) {
    if (network.isBlank()) return
    val label = inlineMessageNetworkLabel(network, account)
    val click = if (onSelect != null) Modifier.clickable(onClickLabel = "Select send route", onClick = onSelect) else Modifier
    val shape = if (badge) Modifier.clip(CircleShape).background(MaterialTheme.colorScheme.surface) else Modifier
    Box(shape.then(click).padding(if (badge) 2.dp else 1.dp)) {
        Box(Modifier.clearAndSetSemantics { contentDescription = label }) {
            NetworkIcon(network, 12)
        }
    }
}

/** A timeline row that moves with a swipe to reveal its timestamp on the right. */
@Composable
fun RevealRow(reveal: TimeReveal, ts: Long, content: @Composable () -> Unit) {
    val shift = reveal.offset.value
    Box(Modifier.fillMaxWidth()) {
        Box(Modifier.fillMaxWidth().offset { IntOffset(shift.roundToInt(), 0) }) { content() }
        if (shift < 0f) {
            val maxPx = with(LocalDensity.current) { TimeRevealWidth.toPx() }
            val zone = remember { localZoneId() }
            val t = revealTime(ts, MinuteClock.now, zone)
            val muted = MaterialTheme.colorScheme.onSurfaceVariant
            Column(Modifier.align(Alignment.CenterEnd).width(TimeRevealWidth).graphicsLayer { alpha = revealProgress(shift, maxPx) }
                .padding(start = 8.dp), horizontalAlignment = Alignment.End, verticalArrangement = Arrangement.Center) {
                t.date?.let { Text(it, style = MaterialTheme.typography.labelSmall, color = muted, maxLines = 1) }
                Text(t.time, style = MaterialTheme.typography.labelSmall, color = muted, maxLines = 1)
            }
        }
    }
}
