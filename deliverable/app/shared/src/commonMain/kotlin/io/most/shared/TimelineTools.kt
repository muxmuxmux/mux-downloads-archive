package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp

/** The chip label of a network: "Email" for mail, "SMS/RCS" for Google Messages. */
fun chipLabel(network: String): String = when (network) {
    "gmail", "outlook", "imap", "email" -> "Email"
    "gmessages" -> "SMS/RCS"
    else -> networkLabel(network)
}

/**
 * After a send, keeps the newest message in view (views.md "Composer"): call the returned function on
 * send; it scrolls to the newest row now and again whenever the newest message changes during the next
 * few seconds, so the sent message, which arrives a moment later, is shown too.
 */
@Composable
fun rememberScrollToNewest(listState: androidx.compose.foundation.lazy.LazyListState, newestId: Long?): () -> Unit {
    var armedUntil by androidx.compose.runtime.remember { androidx.compose.runtime.mutableLongStateOf(0L) }
    androidx.compose.runtime.LaunchedEffect(newestId, armedUntil) {
        if (nowMillis() < armedUntil) listState.scrollToItem(0)
    }
    return { armedUntil = nowMillis() + 8_000 }
}

/**
 * Prepends an older page to a filtered timeline. Returns null when the network filter changed while
 * the page loaded: that page belongs to the old filter and must not mix into the new list.
 */
fun prependOlder(entries: List<TimelineEntry>, older: List<TimelineEntry>, requested: List<String>, current: List<String>): List<TimelineEntry>? {
    if (requested != current) return null
    val existing = entries.mapTo(HashSet(), ::personTimelineKey)
    return older.filter { personTimelineKey(it) !in existing } + entries
}

/** Search results as snippets, newest first; tapping one jumps to it in the timeline. */
@Composable
internal fun TimelineSearchResults(api: Api, visual: Boolean, results: List<TimelineEntry>, searching: Boolean, modifier: Modifier, error: Boolean = false, onPick: (TimelineEntry) -> Unit) {
    LazyColumn(modifier) {
        if (results.isEmpty()) {
            item { Text(if (searching) "Searching…" else if (error) "Search unavailable" else "No messages found.", modifier = Modifier.padding(16.dp)) }
        }
        items(results.asReversed(), key = { it.item?.id?.let { id -> "item:$id" } ?: "send:${it.broadcast?.id}" }) { e ->
            val item = e.item
            val broadcast = e.broadcast
            Row(
                Modifier.fillMaxWidth().clickable { onPick(e) }.padding(horizontal = 12.dp, vertical = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (visual && item != null) SearchThumb(api, item, Modifier.size(64.dp)) { onPick(e) }
                Column(Modifier.weight(1f)) {
                    Row {
                        if (e.network.isNotBlank()) NetworkIcon(e.network, 12)
                        Text(
                            (if (item == null || item.fromMe) "You" else item.senderName.ifBlank { chipLabel(e.network) }) +
                                (e.group?.let { " · in ${it.title}" } ?: "") + " · " + friendlyTime(e.ts, MinuteClock.now),
                            modifier = Modifier.padding(start = if (e.network.isNotBlank()) 4.dp else 0.dp),
                            style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                            fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis,
                        )
                    }
                    Text(item?.summary ?: broadcast?.bodyTemplate.orEmpty(), maxLines = 2, overflow = TextOverflow.Ellipsis)
                }
            }
            HorizontalDivider(thickness = 0.5.dp)
        }
    }
}

/**
 * The page a search result jumps to: a few items before it, then everything from it to now, so the
 * view's usual "refresh the newest page" keeps working after the jump.
 */
suspend fun jumpPage(item: Item, fetch: suspend (TimelineQuery) -> List<TimelineEntry>, networks: List<String>, accountIds: List<String> = emptyList()): List<TimelineEntry> {
    val page = mutableListOf<TimelineEntry>()
    page += fetch(TimelineQuery(networks = networks, beforeTs = item.ts, limit = 20, accountIds = accountIds))
    var ts = item.ts
    var id = item.id
    do {
        val newer = fetch(TimelineQuery(networks = networks, afterTs = ts, afterId = id, limit = 200, accountIds = accountIds))
        page += newer
        val last = newer.lastOrNull()?.item ?: break
        ts = last.ts
        id = last.id + 1
    } while (newer.size == 200)
    return page
}
