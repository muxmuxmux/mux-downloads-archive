package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.rememberCoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp

/** The day an item falls on, for date headers (views.md "Times"). */
private fun dayLabel(ts: Long): String = friendlyDay(ts, MinuteClock.now)

/**
 * All activity (views.md): everything the person did or took part in, across 1:1s and groups. Only
 * the person's own group messages are listed, each with an "in <group>" chip.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ActivityScreen(api: Api, personId: Long, onBack: () -> Unit, onOpenConversation: (Long, String) -> Unit) {
    var name by remember { mutableStateOf("") }
    var entries by remember { mutableStateOf<List<TimelineEntry>>(emptyList()) }
    var hasOlder by remember { mutableStateOf(true) }
    var loading by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val listState = rememberLazyListState()
    // The rows' keys, so jumps find a row by key, never by counting positions.
    val rowKeys = remember { RowKeys() }

    var networks by remember { mutableStateOf<List<String>>(emptyList()) }
    val chatSearch = rememberChatSearch(personId)
    var highlight by remember { mutableStateOf<Long?>(null) }
    val nets = emptyList<String>()
    val netsNow by rememberUpdatedState(nets)
    val scope = rememberCoroutineScope()
    // All activity follows the active profile (views.md "What a profile scopes").
    val profileId = LocalProfiles.current?.scopeId
    val profileNow by rememberUpdatedState(profileId)

    LaunchedEffect(personId, profileId) {
        try {
            val p = api.person(personId, profileId ?: "")
            name = p.displayName
            entries = api.activity(personId, TimelineQuery(networks = nets), profileId)
            hasOlder = true
        } catch (e: Exception) { e.rethrowCancellation();
            error = e.message
        }
    }
    LaunchedEffect(personId, profileId, chatSearch.open) {
        if (chatSearch.open) {
            networks = try { api.activityNetworks(personId, profileId) }
            catch (e: Exception) { e.rethrowCancellation(); emptyList() }
        }
    }
    LaunchedEffect(listState) {
        snapshotFlow { listState.layoutInfo.visibleItemsInfo.lastOrNull()?.index ?: 0 }.collect { last ->
            if (hasOlder && !loading && entries.isNotEmpty() && last >= entries.size - 5) {
                loading = true
                try {
                    val asked = netsNow
                    val older = api.activity(personId, TimelineQuery(networks = asked, beforeTs = entries.first().ts), profileNow)
                    if (older.isEmpty()) hasOlder = false
                    // A page asked under another network filter never mixes into this one.
                    else prependOlder(entries, older, asked, netsNow)?.let { entries = it }
                } catch (e: Exception) { e.rethrowCancellation();
                    error = e.message
                }
                loading = false
            }
        }
    }

    Scaffold(topBar = {
        TopAppBar(
            title = {
                Column {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text("All activity", maxLines = 1)
                    }
                    if (name.isNotBlank()) Text(name, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            },
            navigationIcon = { IconButton(onClick = onBack) { Icon(Glyphs.Back, contentDescription = "Back", modifier = Modifier.size(22.dp)) } },
            actions = {
                ChatSearchButton(chatSearch)
            },
        )
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize()) {
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(12.dp)) }
            if (chatSearch.open && ChatSearchPanel(
                    api, chatSearch, "Search activity", networks, nets,
                    modifier = Modifier.weight(1f).fillMaxWidth(), fetch = { q -> api.activity(personId, q, profileId) },
                ) { result ->
                    val hit = result.item ?: return@ChatSearchPanel
                    val isCurrent = chatSearch.claimPick()
                    scope.launch {
                        try {
                            val since = rowKeys.version
                            val page = entries.takeIf { rows -> rows.any { it.item?.id == hit.id } } ?: jumpPage(hit, { q -> api.activity(personId, q, profileId) }, nets)
                            if (!isCurrent() || page.none { it.item?.let { item -> item.id == hit.id && !item.redacted } == true }) return@launch
                            entries = page
                            hasOlder = true
                            highlight = hit.id
                            chatSearch.close()
                            rowKeys.awaitIndex("a${hit.id}", since)?.let { listState.scrollToItem(it) }
                        } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
                    }
                }) return@Column
            val reversed = entries.asReversed()
            LazyColumn(
                state = listState, reverseLayout = true,
                modifier = Modifier.weight(1f).fillMaxWidth().padding(horizontal = 8.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) { keyedRows(rowKeys) {
                items(reversed.size, key = { "a${reversed[it].item?.id}" }) { i ->
                    val e = reversed[i]
                    val item = e.item ?: return@items
                    // reverseLayout: the item above this one on screen is the next index.
                    val olderDay = reversed.getOrNull(i + 1)?.let { dayLabel(it.ts) }
                    Column {
                        if (olderDay != dayLabel(e.ts)) {
                            Text(dayLabel(e.ts), style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                                textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth().padding(vertical = 8.dp))
                        }
                        Box(if (item.id == highlight) Modifier.clip(RoundedCornerShape(16.dp))
                            .background(MaterialTheme.colorScheme.tertiaryContainer.copy(alpha = 0.5f)).padding(4.dp) else Modifier) {
                            if (item.kind == "event") CalendarEventCard(item)
                            else ActivityBubble(item, e.network, e.group, onOpen = {
                                val g = e.group
                                if (g != null) onOpenConversation(g.id, g.title) else onOpenConversation(item.conversationId, "")
                            })
                        }
                    }
                }
                if (entries.isEmpty() && error == null) {
                    item { Text("Nothing yet.", modifier = Modifier.padding(16.dp)) }
                }
            } }
        }
    }
}

@Composable
private fun ActivityBubble(item: Item, network: String, group: Conversation?, onOpen: () -> Unit) {
    val mine = item.fromMe
    Column(Modifier.fillMaxWidth(), horizontalAlignment = if (mine) Alignment.End else Alignment.Start) {
        if (group != null) {
            Row(
                Modifier.padding(horizontal = 6.dp, vertical = 2.dp).clip(RoundedCornerShape(10.dp))
                    .background(MaterialTheme.colorScheme.secondaryContainer).clickable(onClick = onOpen)
                    .padding(horizontal = 8.dp, vertical = 3.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                NetworkIcon(group.network, 12)
                Text(" in ${group.title.ifBlank { "a group" }}", style = MaterialTheme.typography.labelSmall,
                    maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        Column(
            Modifier.sizeIn(maxWidth = 320.dp).clip(RoundedCornerShape(14.dp))
                .background(if (mine) MaterialTheme.colorScheme.primaryContainer else MaterialTheme.colorScheme.surfaceVariant)
                .padding(horizontal = 10.dp, vertical = 6.dp),
        ) {
            when {
                item.redacted -> Text("Message deleted", fontStyle = FontStyle.Italic)
                item.summary.isNotBlank() -> Text(item.summary)
                item.blobRef.isNotBlank() -> Text("(media)", fontStyle = FontStyle.Italic)
                else -> Text("(unsupported message)", fontStyle = FontStyle.Italic)
            }
            Row(Modifier.clickable(onClick = onOpen), verticalAlignment = Alignment.CenterVertically) {
                if (group == null) {
                    NetworkIcon(network, 12)
                    Text(" ", style = MaterialTheme.typography.labelSmall)
                }
                Text(friendlyTime(item.ts, MinuteClock.now), style = MaterialTheme.typography.labelSmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
    }
}
