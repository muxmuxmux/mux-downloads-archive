package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.itemsIndexed
import androidx.compose.foundation.lazy.grid.rememberLazyGridState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed as listItemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.FilterChip
import androidx.compose.material3.FilterChipDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TextField
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.launch

// Hub search's look (views.md "Search and filters", "Hub search"): the search bar, the type chips,
// and the results as their own kind of content: thumbnails, players, maps, files and link cards.

/** The rounded, filled search bar with an exit arrow in search mode and a clear action for text. */
@Composable
fun HubSearchBar(
    session: SearchSession, focus: FocusRequester, onExit: () -> Unit, modifier: Modifier = Modifier,
    hint: String = "Search people, chats and messages",
) {
    SharedSearchField(
        query = session.query, onQueryChange = session::edit, hint = hint,
        modifier = modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp),
        focus = focus, onFocus = session::focused,
        onExit = if (session.searching) onExit else null, onClear = session::clear,
    )
}

/**
 * The one chip row, the same before and while searching (views.md "Search and filters"): a chip per
 * content and tracking type, then Unread and Moments, all alike and single-select as one row.
 */
@Composable
fun SearchChipRow(row: ChipRow, trackingAvailable: List<String>, momentsOn: Boolean, onChange: (ChipRow) -> Unit) {
    SearchFilterRow(chipRow(trackingAvailable, momentsOn),
        selected = { if (it == ChipUnread) row.unread else if (it == ChipMoments) row.moments else row.type == it },
        onPick = { onChange(row.tap(it)) })
}

@Composable
internal fun SearchFilterRow(
    chips: List<Pair<String, String>>,
    selected: (String) -> Boolean,
    onPick: (String) -> Unit,
    icon: @Composable (String) -> Unit = {
        Icon(SearchGlyphs.of(it), contentDescription = null, modifier = Modifier.size(18.dp))
    },
) {
    Row(
        Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = 12.dp, vertical = 2.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        for ((chip, label) in chips) {
            FilterChip(
                selected = selected(chip),
                onClick = { onPick(chip) },
                label = { Text(label, style = MaterialTheme.typography.labelLarge) },
                leadingIcon = { icon(chip) },
                shape = RoundedCornerShape(16.dp),
                colors = FilterChipDefaults.filterChipColors(
                    selectedContainerColor = MaterialTheme.colorScheme.secondaryContainer,
                    selectedLabelColor = MaterialTheme.colorScheme.onSecondaryContainer,
                    selectedLeadingIconColor = MaterialTheme.colorScheme.onSecondaryContainer,
                ),
            )
        }
    }
}

/**
 * Hub search results use source sections, or lay out a selected content type on its own.
 */
@Composable
internal fun UnifiedSearchResults(
    api: Api,
    query: String,
    /** The active profile, or null to search everywhere (views.md "Search and filters"). */
    profileId: String? = null,
    type: String? = null,
    /** The channel rail's filter, which search follows. */
    rail: HubFilter? = null,
    railScopeRevision: Int,
    destinations: List<HubSearchDestination>,
    dismissSwipe: SearchDismissSwipe,
    onSwipeDismiss: () -> Unit,
    onOpenDestination: (SettingsTarget) -> Unit,
    onOpenThread: (Thread) -> Unit,
    onOpenPerson: (Long) -> Unit,
    onOpenContactChat: (Long) -> Unit,
    onOpenProfile: (Long) -> Unit,
    savedContactMenu: @Composable (PeopleRow, Thread?, () -> Unit) -> Unit,
    onOpenConversation: (Conversation) -> Unit,
    onOpenChannel: (Long, String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val (res, live) = rememberPeopleSearch(api, query, "hub", profileId, listOfNotNull(type), rail)
    val scope = rememberCoroutineScope()
    val openItem: (Item) -> Unit = { item -> scope.launch {
        api.conversation(item.conversationId)?.let(onOpenConversation)
    } }
    if (res == null && destinations.isEmpty()) {
        Box(modifier.fillMaxSize().dismissSearchOnSwipe(dismissSwipe, onSwipeDismiss).moveWithSearchSwipe(dismissSwipe)) {
            SearchNote("Searching…")
        }
        return
    }
    val liveHits = if (res != null) live.results.values.flatMap { it.results } else emptyList()
    val browsingContacts = query.isBlank() && type == null && rail.canBrowseContacts()
    var moreContacts by remember(res?.searchId) { mutableStateOf<List<RankedResult>>(emptyList()) }
    var nextOffset by remember(res?.searchId) { mutableIntStateOf(res?.nextOffset ?: 0) }
    var pageError by remember(res?.searchId) { mutableStateOf(false) }
    var retryPage by remember(res?.searchId) { mutableIntStateOf(0) }
    val results = if (moreContacts.isEmpty()) res?.results.orEmpty()
        else (res?.results.orEmpty() + moreContacts).distinctBy { it.person?.id }
    val rows = blendSearchRows(results, liveHits, type)
    val networkStatuses = if (res != null && type == null) live.results.values.filter { it.state != "done" }.sortedBy { it.accountId }
        else emptyList()
    val networkPending = res != null && type == null && live.pending.isNotEmpty()
    if (destinations.isEmpty() && rows.isEmpty() && !networkPending && networkStatuses.isEmpty()) {
        SearchEmpty(query, type, modifier.dismissSearchOnSwipe(dismissSwipe, onSwipeDismiss).moveWithSearchSwipe(dismissSwipe), browsingContacts)
        return
    }
    if (isVisualSearchType(type)) {
        val media = res?.results.orEmpty().mapNotNull { it.message?.item }
        val gridState = key(railScopeRevision) { rememberLazyGridState() }
        LazyVerticalGrid(GridCells.Adaptive(108.dp), modifier.fillMaxSize().moveWithSearchSwipe(dismissSwipe), state = gridState, contentPadding = PaddingValues(8.dp),
            horizontalArrangement = Arrangement.spacedBy(4.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            itemsIndexed(media, key = { _, it -> it.id }) { i, item ->
                SearchThumb(api, item, Modifier.fillMaxWidth().aspectRatio(1f)) { openMediaList(media, i) }
            }
        }
        return
    }
    val sections = if (type == null) searchSections(rows) else mapOf(SearchSection.Local to rows)
    val listState = key(railScopeRevision) { rememberLazyListState() }
    LazyColumn(modifier.fillMaxSize().moveWithSearchSwipe(dismissSwipe), state = listState, contentPadding = PaddingValues(bottom = 88.dp)) {
        items(destinations, key = { "destination-${it.key}" }) { destination ->
            HubSearchDestinationRow(destination) { onOpenDestination(destination.target) }
        }
        if (res == null) item(key = "search-loading") { SearchNote("Searching…") }
        for (section in SearchSection.entries) {
            val entries = sections[section].orEmpty()
            val hasNetworkStatus = section == SearchSection.Network && (networkPending || networkStatuses.isNotEmpty())
            if (entries.isEmpty() && !hasNetworkStatus) continue
            if (type == null) item(key = "source-section-${section.name}") { SectionLabel(section.label) }
            items(entries, key = { it.key }) { row ->
                when (row) {
                    is SearchRow.MediaStrip -> MediaStrip(api, row.results.mapNotNull { it.message?.item })
                    is SearchRow.Live -> LiveHitRow(api, row.hit, onOpenPerson)
                    is SearchRow.Local -> LocalRow(api, row.result, onOpenThread,
                        onOpenContactChat, onOpenProfile, onOpenChannel, openItem, savedContactMenu)
                }
            }
            if (section == SearchSection.Network) {
                if (networkPending) item(key = "live-pending") {
                    SearchNote("Searching " + live.pending.values.map { networkLabel(it.network) }.distinct().joinToString(", ") + "…")
                }
                listItemsIndexed(networkStatuses, key = { _, r -> "live-limit-${r.accountId}" }) { _, r ->
                    LiveLimitRow(api, live, r, onDone = { done -> live.results[r.accountId] = done })
                }
            }
        }
        if (browsingContacts && nextOffset > 0) item(key = "search-contact-page") {
            LaunchedEffect(res?.searchId, nextOffset, retryPage) {
                try {
                    val page = api.searchQuery("", "hub", live = false, limit = SearchContactPageSize,
                        profileId = profileId, rail = rail, offset = nextOffset)
                    moreContacts += page.results
                    nextOffset = page.nextOffset
                    pageError = false
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    pageError = true
                }
            }
            if (pageError) TextButton(onClick = { pageError = false; retryPage++ }) { Text("Retry loading contacts") }
            else SearchNote("Loading contacts…")
        }
    }
}

@Composable
private fun HubSearchDestinationRow(destination: HubSearchDestination, onOpen: () -> Unit) {
    Row(Modifier.fillMaxWidth().clickable(onClick = onOpen).padding(horizontal = 16.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically) {
        if (destination.accountNetwork != null) {
            NetworkIcon(destination.accountNetwork, 20)
        } else {
            Icon(destination.section?.let(::settingsIcon) ?: MenuGlyphs.Settings, contentDescription = null,
                modifier = Modifier.size(20.dp), tint = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Spacer(Modifier.width(16.dp))
        Column(Modifier.weight(1f)) {
            Text(destination.label, style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (destination.subtitle.isNotBlank()) {
                Text(destination.subtitle, style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
    }
}

@Composable
private fun LocalRow(
    api: Api, r: RankedResult, onOpenThread: (Thread) -> Unit,
    onOpenContactChat: (Long) -> Unit, onOpenProfile: (Long) -> Unit, onOpenChannel: (Long, String) -> Unit,
    openItem: (Item) -> Unit,
    savedContactMenu: @Composable (PeopleRow, Thread?, () -> Unit) -> Unit,
) {
    val person = r.person
    val chat = r.chat
    val item = r.message?.item
    val tracking = r.tracking
    when {
        tracking != null -> TrackingResult(tracking, onOpen = { openItem(Item(id = 0, conversationId = tracking.conversationId)) })
        person != null -> {
            val thread = r.mergedPersonChat
            val saved = person.isSavedSearchContact
            val photosOnly = person.identities.isNotEmpty() && person.identities.all { it.network == GPhotosNetwork }
            val open = when {
                person.isSelf || photosOnly -> onOpenProfile
                thread != null -> { _: Long -> onOpenThread(thread) }
                else -> onOpenContactChat
            }
            // Every person result's long-press has Hide and Forget…; a saved contact's also opens or edits it.
            val menu: (@Composable (() -> Unit) -> Unit)? = if (saved || !person.isSelf) {
                { dismiss -> savedContactMenu(person, if (saved) r.contactActionThread else null, dismiss) }
            } else null
            PeopleResultRow(api, person.copy(known = r.reason.ifBlank { person.known }), open, onOpenChannel,
                openDirectly = true, menuItems = menu)
        }
        chat != null -> Row(Modifier.fillMaxWidth().clickable { onOpenThread(chat) }.padding(horizontal = 16.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically) {
            val networks = badgeNetworks(chat)
            ThreadPicture(chat, chat.title, api, size = 40, networks = networks)
            Spacer(Modifier.width(12.dp))
            Column(Modifier.weight(1f)) {
                Text(chat.title.ifBlank { "Unnamed" }, style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                NetworkBadges(chat.networks)
            }
        }
        item != null && r.type == "audio" -> ContentCard(r, item, openItem) {
            VoiceNotePlayer(api, item)
            Snippet(r)
        }
        item != null && r.type == "location" -> ContentCard(r, item, openItem) {
            Box(Modifier.padding(top = 6.dp).clip(RoundedCornerShape(12.dp))) { LocationPreview(item) }
        }
        item != null && r.type == "file" -> ContentCard(r, item, openItem) { FileResult(api, item) }
        item != null && r.type == "link" -> ContentCard(r, item, openItem) {
            Snippet(r)
            val features by produceState(ChatFeatures(), item.conversationId) {
                value = runCatching { api.features(item.conversationId) }.getOrDefault(ChatFeatures())
            }
            LinkPreviewCard(api, item, features)
        }
        item != null && isVisualSearchType(r.type) -> MediaStrip(api, listOf(item))
        else -> ContentCard(r, item, openItem) { Snippet(r) }
    }
}

/** A delivery, flight, booking or trip: the status card's one line, its status in the card's tone. */
@Composable
private fun TrackingResult(t: TrackingHit, onOpen: () -> Unit) {
    Column(Modifier.fillMaxWidth().clickable(onClick = onOpen).padding(horizontal = 16.dp, vertical = 10.dp)) {
        Text(t.summary, style = MaterialTheme.typography.titleMedium, maxLines = 2, overflow = TextOverflow.Ellipsis)
        val color = when (t.tone) {
            "good" -> MaterialTheme.colorScheme.primary
            "bad" -> MaterialTheme.colorScheme.error
            "warn" -> MaterialTheme.colorScheme.tertiary
            else -> MaterialTheme.colorScheme.onSurfaceVariant
        }
        val line = listOfNotNull(if (t.active) null else "Past", t.matched.ifBlank { null }).joinToString(" · ")
        if (line.isNotBlank()) Text(line, style = MaterialTheme.typography.labelMedium, color = color)
    }
}

/** A message-like result: who and where, a small type label, then its content. */
@Composable
private fun ContentCard(r: RankedResult, item: Item?, openItem: (Item) -> Unit, content: @Composable () -> Unit) {
    Column(Modifier.fillMaxWidth().clickable(enabled = item != null) { item?.let(openItem) }.padding(horizontal = 16.dp, vertical = 10.dp)) {
        val sender = item?.senderName?.ifBlank { null } ?: if (item?.fromMe == true) "You" else ""
        val head = listOf(sender, r.conversationTitle).filter { it.isNotBlank() }.distinct().joinToString(" · ")
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(head, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f, fill = false))
            typeLabel(r.type)?.let {
                Spacer(Modifier.width(8.dp))
                Text(it, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.primary,
                    modifier = Modifier.clip(RoundedCornerShape(6.dp)).background(MaterialTheme.colorScheme.primaryContainer.copy(alpha = 0.5f))
                        .padding(horizontal = 6.dp, vertical = 1.dp))
            }
            item?.let {
                Spacer(Modifier.weight(1f))
                Text(friendlyTime(it.ts), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
        content()
    }
}

@Composable
private fun Snippet(r: RankedResult) {
    val hit = r.message ?: return
    Text(hit.snippet.ifBlank { hit.text }, style = MaterialTheme.typography.bodyMedium, maxLines = 2, overflow = TextOverflow.Ellipsis,
        color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 2.dp))
}

/** The label of a result's content type, or null for plain text. */
fun typeLabel(type: String): String? = when (type) {
    "photo" -> "Photo"
    "video" -> "Video"
    "media" -> "Photo or video"
    "file" -> "File"
    "audio" -> "Audio"
    "location" -> "Location"
    "link" -> "Link"
    "event" -> "Event"
    "call" -> "Call"
    else -> null
}

/** A file: its type's icon, its name and size; tapping opens it. */
@Composable
private fun FileResult(api: Api, item: Item) {
    val path by produceState<String?>(null, item.blobRef) {
        value = if (item.blobRef.isBlank()) null else runCatching { api.mediaPath("mxc://most.local/${item.blobRef}") }.getOrNull()
    }
    val open = rememberFileOpener {}
    val name = item.fileName().ifBlank { item.summary.removePrefix("File:").trim() }.ifBlank { "File" }
    Row(Modifier.padding(top = 6.dp).fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(MaterialTheme.colorScheme.surfaceContainer)
        .clickable(enabled = path != null) { path?.let { open(it, item.mime().ifBlank { "application/octet-stream" }) } }
        .padding(horizontal = 12.dp, vertical = 10.dp), verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.size(40.dp).clip(RoundedCornerShape(8.dp)).background(MaterialTheme.colorScheme.secondaryContainer), contentAlignment = Alignment.Center) {
            Text(fileTypeLabel(name, item.mime()), style = MaterialTheme.typography.labelSmall, fontWeight = FontWeight.Bold,
                color = MaterialTheme.colorScheme.onSecondaryContainer)
        }
        Column(Modifier.padding(start = 12.dp).weight(1f)) {
            Text(name, maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodyLarge)
            val size = item.fileSize()
            Text(listOfNotNull(if (size > 0) humanSize(size) else null, if (path == null && item.blobRef.isNotBlank()) "Not on this device" else null)
                .joinToString(" · ").ifBlank { " " }, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

/** Photos and videos in a compact horizontal strip; tapping one opens the viewer over all of them. */
@Composable
private fun MediaStrip(api: Api, items: List<Item>) {
    LazyRow(Modifier.fillMaxWidth().padding(vertical = 6.dp), contentPadding = PaddingValues(horizontal = 16.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        listItemsIndexed(items, key = { _, it -> it.id }) { i, item ->
            SearchThumb(api, item, Modifier.size(84.dp)) { openMediaList(items, i) }
        }
    }
}

/** Opens the media viewer on the search's photos and videos, swipeable between them. */
private fun openMediaList(items: List<Item>, index: Int) {
    val media = items.filter { it.blobRef.isNotBlank() }.map { it.toViewerMedia().let { m ->
        if (it.isVideo() && !m.mime.startsWith("video/")) m.copy(mime = "video/mp4") else m } }
    val at = media.indexOfFirst { it.key == "i${items.getOrNull(index)?.id}" }.coerceAtLeast(0)
    MediaViewerState.openList(media, at)
}

/** A photo or video's thumbnail, cropped square, with a play mark on videos. */
@Composable
internal fun SearchThumb(api: Api, item: Item, modifier: Modifier, onClick: () -> Unit) {
    val frame by produceState<ImageBitmap?>(null, item.blobRef) {
        val path = if (item.blobRef.isBlank()) null else runCatching { api.mediaPath("mxc://most.local/${item.blobRef}") }.getOrNull()
        value = path?.let { if (item.isVideo()) decodeVideoFrame(it, 320) else decodeImageFile(it, 320) }
    }
    Box(modifier.clip(RoundedCornerShape(10.dp)).background(MaterialTheme.colorScheme.surfaceContainerHighest).clickable(onClick = onClick),
        contentAlignment = Alignment.Center) {
        frame?.let { Image(it, contentDescription = item.caption().ifBlank { item.summary }, contentScale = ContentScale.Crop, modifier = Modifier.fillMaxSize()) }
        if (item.isVideo()) Box(Modifier.size(28.dp).clip(CircleShape).background(Color.Black.copy(alpha = 0.55f)), contentAlignment = Alignment.Center) {
            Text("▶", color = Color.White, fontSize = 12.sp)
        }
    }
}

@Composable
private fun SearchNote(text: String, modifier: Modifier = Modifier) {
    Text(text, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp))
}

/** Before anything is typed: what search finds. */
@Composable
fun SearchStart(modifier: Modifier = Modifier) {
    Column(modifier.fillMaxSize().padding(32.dp), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.Top) {
        Spacer(Modifier.height(32.dp))
        Box(Modifier.size(56.dp).clip(CircleShape).background(MaterialTheme.colorScheme.surfaceContainerHigh), contentAlignment = Alignment.Center) {
            Icon(Glyphs.Search, contentDescription = null, tint = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.size(26.dp))
        }
        Spacer(Modifier.height(16.dp))
        Text("Search people, chats and messages", style = MaterialTheme.typography.titleMedium, textAlign = TextAlign.Center)
        Spacer(Modifier.height(6.dp))
        Text("Names, handles, cities and employers, words in messages and voice notes. Pick a type to browse photos, files, links and more.",
            style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant, textAlign = TextAlign.Center)
    }
}

/** A search that found nothing. */
@Composable
private fun SearchEmpty(query: String, type: String?, modifier: Modifier = Modifier, browsingContacts: Boolean = false) {
    Column(modifier.fillMaxSize().padding(32.dp), horizontalAlignment = Alignment.CenterHorizontally) {
        Spacer(Modifier.height(32.dp))
        Text(if (browsingContacts) "No contacts here yet" else if (query.isBlank()) "Nothing here yet" else "No results for “${query.trim()}”",
            style = MaterialTheme.typography.titleMedium, textAlign = TextAlign.Center)
        Spacer(Modifier.height(6.dp))
        if (!browsingContacts) Text(if (type != null) "Try another type, or none." else "Check the spelling, or try another type.",
            style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant, textAlign = TextAlign.Center)
    }
}
