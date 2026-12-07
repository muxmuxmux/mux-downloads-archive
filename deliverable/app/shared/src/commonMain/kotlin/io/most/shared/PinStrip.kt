package io.most.shared

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlin.math.roundToInt

// The pin strip (views.md "Pinning"): the pinned chats as one row of avatars at the top of the hub.

/** A pin's width: its avatar with room for the name under it. */
private val PinItemWidth = 72.dp

/** A pin's avatar size. */
private const val PinAvatar = 52
private val PinUnreadOffset = 2.dp
private val PinUnreadMinWidth = 19.dp

/**
 * The strip's padding at its start edge, so the first pin's avatar lines up with the hub rows'
 * avatars, which sit 12 dp in (views.md "Pinning").
 */
val PinStripPadding = 12.dp - (PinItemWidth - PinAvatar.dp) / 2

/** The name under a pin: a person's first name, otherwise the chat's title. */
fun pinName(t: Thread): String {
    val title = t.title.trim().ifBlank { if (t.kind == "person") "Unknown" else "Unnamed chat" }
    return if (t.kind == "person") title.substringBefore(' ') else title
}

internal data class VisiblePin(val key: String, val offset: Int, val width: Int)

internal data class PinUnreadEdges(val start: Boolean = false, val end: Boolean = false)

private fun storyPinKey(id: Long): String = "story:$id"

internal fun pinStripPositions(pins: List<String>, stories: List<Long>, endpoints: List<String> = emptyList()): Map<String, Int> = buildMap {
    pins.forEachIndexed { index, id -> put(id, index) }
    stories.forEachIndexed { index, id -> put(storyPinKey(id), pins.size + index) }
    endpoints.forEachIndexed { index, key -> put(key, pins.size + stories.size + index) }
}

/** Unread pins outside the list, or unread pills clipped on a partially visible tile. */
internal fun pinUnreadEdges(
    tilePositions: Map<String, Int>,
    unread: Set<String>,
    visible: List<VisiblePin>,
    viewportStart: Int,
    viewportEnd: Int,
    avatarWidth: Int,
    badgeOffset: Int,
    badgeWidths: Map<String, Int>,
    minBadgeWidth: Int,
    canScrollBack: Boolean,
    canScrollForward: Boolean,
): PinUnreadEdges {
    val onScreen = visible.mapNotNull { item -> tilePositions[item.key]?.let { it to item } }
    if (unread.isEmpty() || onScreen.isEmpty() || (!canScrollBack && !canScrollForward)) return PinUnreadEdges()
    val first = onScreen.minOf { it.first }
    val last = onScreen.maxOf { it.first }
    var start = unread.any { (tilePositions[it] ?: first) < first }
    var end = unread.any { (tilePositions[it] ?: last) > last }
    for ((_, tile) in onScreen) {
        if (tile.key !in unread) continue
        val badgeWidth = badgeWidths[tile.key] ?: minBadgeWidth
        val avatarBoxWidth = maxOf(avatarWidth, badgeWidth)
        val badgeEnd = tile.offset + ((tile.width - avatarBoxWidth) / 2f).roundToInt() + avatarBoxWidth + badgeOffset
        start = start || badgeEnd - badgeWidth < viewportStart
        end = end || badgeEnd > viewportEnd
    }
    return PinUnreadEdges(canScrollBack && start, canScrollForward && end)
}

/**
 * The pin strip: [pins] as one row of avatars that fills the width beside the rail and scrolls
 * sideways when they do not fit, with a subtle fade at the end while more are hidden there. [menu] is
 * the pin's long-press menu, the same as its row's.
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun PinStrip(
    pins: List<Thread>,
    api: Api,
    onOpen: (Thread) -> Unit,
    selecting: Boolean,
    isSelected: (Thread) -> Boolean,
    onToggle: (Thread) -> Unit,
    stories: List<GraphStoryPerson> = emptyList(),
    onOpenStory: (GraphStoryPerson, String?) -> Unit = { _, _ -> },
    endpoints: List<NearbyEndpoint> = emptyList(),
    onOpenEndpoint: (NearbyEndpoint) -> Unit = {},
    steamPlaying: List<SteamPlayingContact> = emptyList(),
    onOpenSteamContact: (Long) -> Unit = {},
    online: List<OnlineContact> = emptyList(),
    onOpenPerson: (Long) -> Unit = onOpenSteamContact,
    menu: @Composable (thread: Thread, dismiss: () -> Unit) -> Unit,
    scrollRevision: Int = 0,
) {
    val state = rememberScopedListState(scrollRevision)
    val more by remember { derivedStateOf { state.canScrollForward } }
    val density = LocalDensity.current
    val storyByScope = remember(stories) { stories.associateBy { it.stripId } }
    val tiles = remember(pins, stories, steamPlaying, online, endpoints) { stripTiles(pins, stories, steamPlaying, online, endpoints) }
    val showStoryLine = steamPlaying.isNotEmpty() || online.isNotEmpty() || stories.any { it.preview.hasPreview }
    val positions = remember(pins, tiles) { pinStripPositions(pins.map { it.id }, emptyList(), tiles.map { it.key }) }
    val unread = remember(pins) { pins.filter { it.unreadCount > 0 }.map { it.id }.toSet() }
    val badgeWidths = remember { mutableStateMapOf<String, Int>() }
    val edges by remember(positions, unread, density) {
        derivedStateOf {
            if (unread.isEmpty()) return@derivedStateOf PinUnreadEdges()
            val info = state.layoutInfo
            val visible = info.visibleItemsInfo.mapNotNull { item ->
                (item.key as? String)?.let { VisiblePin(it, item.offset, item.size) }
            }
            with(density) {
                pinUnreadEdges(positions, unread, visible, info.viewportStartOffset, info.viewportEndOffset,
                    PinAvatar.dp.roundToPx(), PinUnreadOffset.roundToPx(), badgeWidths, PinUnreadMinWidth.roundToPx(),
                    state.canScrollBackward, state.canScrollForward)
            }
        }
    }
    Box(Modifier.fillMaxWidth()) {
        LazyRow(Modifier.fillMaxWidth(), state = state,
            contentPadding = PaddingValues(start = PinStripPadding, top = 6.dp, bottom = 2.dp)) {
            items(pins, key = { it.id }) { t ->
                val story = storyByScope[t.personId ?: -t.conversationId]
                PinItem(t, api, onOpen, selecting, isSelected(t), onToggle, story, showStoryLine,
                    { badgeWidths[t.id] = it }, menu)
            }
            items(tiles, key = { it.key }) { tile ->
                when (tile) {
                    is StripTile.Story -> StoryPin(api, tile.entry, showStoryLine) { onOpenStory(tile.entry, null) }
                    is StripTile.Status -> StoryPin(api, tile.entry, showStoryLine) { onOpenStory(tile.entry, null) }
                    is StripTile.Playing -> SteamPlayingPin(api, tile.friend) { onOpenSteamContact(tile.friend.personId) }
                    is StripTile.Online -> OnlinePin(api, tile.contact, showStoryLine) { onOpenPerson(tile.contact.personId) }
                    is StripTile.Nearby -> NearbyEndpointPin(tile.endpoint, api, showStoryLine) { onOpenEndpoint(tile.endpoint) }
                }
            }
        }
        if (more) Box(Modifier.align(Alignment.CenterEnd).width(24.dp).fillMaxHeight()
            .background(Brush.horizontalGradient(listOf(Color.Transparent, MaterialTheme.colorScheme.surface))))
        if (edges.start) PinUnreadHint(towardStart = true, Modifier.align(Alignment.CenterStart))
        if (edges.end) PinUnreadHint(towardStart = false, Modifier.align(Alignment.CenterEnd))
    }
}

@Composable
private fun SteamPlayingPin(api: Api, friend: SteamPlayingContact, onOpen: () -> Unit) {
    val name = friend.name.ifBlank { "Unknown" }
    Column(Modifier.width(128.dp).clip(MaterialTheme.shapes.medium)
        .clickable(onClickLabel = "Open $name’s profile", onClick = onOpen)
        .padding(vertical = 4.dp), horizontalAlignment = Alignment.CenterHorizontally) {
        Box {
            Avatar(name, "steam", friend.avatar, api, size = PinAvatar)
            Box(Modifier.align(Alignment.BottomEnd).clip(MaterialTheme.shapes.small)
                .background(MaterialTheme.colorScheme.surface).padding(2.dp)) {
                NetworkIcon("steam", 13)
            }
        }
        Text(name, style = MaterialTheme.typography.labelSmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
            modifier = Modifier.padding(horizontal = 4.dp, vertical = 2.dp))
        Text(friend.label, style = MaterialTheme.typography.labelSmall, maxLines = 2, textAlign = TextAlign.Center,
            overflow = TextOverflow.Ellipsis, color = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.padding(horizontal = 4.dp))
    }
}

@Composable
private fun OnlinePin(api: Api, contact: OnlineContact, showStoryLine: Boolean, onOpen: () -> Unit) {
    val name = contact.name.ifBlank { "Unknown" }
    val networks = contact.networks.joinToString(", ") { networkLabel(it) }
    Column(Modifier.width(PinItemWidth).clip(MaterialTheme.shapes.medium)
        .clickable(onClickLabel = "Open $name’s profile, online on $networks", onClick = onOpen)
        .padding(vertical = 4.dp), horizontalAlignment = Alignment.CenterHorizontally) {
        Box {
            Avatar(name, "", contact.avatar, api, size = PinAvatar)
            Box(Modifier.align(Alignment.BottomEnd).size(14.dp).clip(CircleShape)
                .background(MaterialTheme.colorScheme.surface).padding(2.dp).clip(CircleShape)
                .background(OnlineGreen))
        }
        Text(name.substringBefore(' '), style = MaterialTheme.typography.labelSmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
            textAlign = TextAlign.Center, modifier = Modifier.padding(horizontal = 4.dp, vertical = 2.dp))
        if (showStoryLine) Text("Online", style = MaterialTheme.typography.labelSmall, maxLines = 1,
            overflow = TextOverflow.Ellipsis, color = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.padding(horizontal = 4.dp))
    }
}

/** The online dot's colour. */
private val OnlineGreen = Color(0xFF31A24C)

@Composable
private fun NearbyEndpointPin(endpoint: NearbyEndpoint, api: Api, showStoryLine: Boolean, onOpen: () -> Unit) {
    val network = networkLabel(endpoint.network)
    val label = endpoint.label.ifBlank { network }
    Column(Modifier.width(PinItemWidth).clip(MaterialTheme.shapes.medium)
        .clickable(onClickLabel = "Open $label on $network", onClick = onOpen)
        .padding(vertical = 4.dp), horizontalAlignment = Alignment.CenterHorizontally) {
        Box {
            Avatar(label, "", "", api, size = PinAvatar)
            Box(Modifier.align(Alignment.BottomEnd).clip(MaterialTheme.shapes.small)
                .background(MaterialTheme.colorScheme.surface).padding(2.dp)) {
                NetworkIcon(endpoint.network, 13)
            }
        }
        Text(label, style = MaterialTheme.typography.labelSmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
            textAlign = TextAlign.Center, modifier = Modifier.padding(horizontal = 4.dp, vertical = 2.dp))
        if (showStoryLine) PinStoryLabel(null, Modifier)
    }
}

@Composable
private fun PinUnreadHint(towardStart: Boolean, modifier: Modifier) {
    val left = towardStart != (LocalLayoutDirection.current == LayoutDirection.Rtl)
    val description = if (left) "Unread pinned chats to the left" else "Unread pinned chats to the right"
    Row(
        modifier.semantics { contentDescription = description }
            .background(MaterialTheme.colorScheme.surface, CircleShape).padding(horizontal = 3.dp, vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(2.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (!towardStart) Box(Modifier.size(6.dp).background(MaterialTheme.colorScheme.primary, CircleShape))
        Icon(Glyphs.Back, contentDescription = null, tint = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.size(13.dp).rotate(if (left) 0f else 180f))
        if (towardStart) Box(Modifier.size(6.dp).background(MaterialTheme.colorScheme.primary, CircleShape))
    }
}

@Composable
private fun StoryPin(api: Api, entry: GraphStoryPerson, showStoryLine: Boolean, onOpen: () -> Unit) {
    val person = entry.person
    val name = person.name.ifBlank { "Unknown" }
    val sources = entry.networks.joinToString(", ") { networkLabel(it) }
    Column(Modifier.width(PinItemWidth).clip(MaterialTheme.shapes.medium)
        .clickable(onClickLabel = if (entry.preview.key.isBlank()) "Open contact profile for $name" else "View stories from $name on $sources", onClick = onOpen)
        .padding(vertical = 4.dp), horizontalAlignment = Alignment.CenterHorizontally) {
        Box {
            Box(Modifier.storyRing(entry.preview.key.isNotBlank(), entry.unseenTs > 0)) { Avatar(name, "", person.avatar, api, size = PinAvatar - 6) }
            Row(Modifier.align(Alignment.BottomEnd).clip(MaterialTheme.shapes.small)
                .background(MaterialTheme.colorScheme.surface).padding(2.dp), horizontalArrangement = Arrangement.spacedBy(1.dp)) {
                entry.networks.forEach { NetworkIcon(it, 11) }
            }
        }
        Text(if (entry.groupId > 0) name else name.substringBefore(' '), style = MaterialTheme.typography.labelSmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
            textAlign = TextAlign.Center, modifier = Modifier.padding(horizontal = 4.dp, vertical = 2.dp))
        if (showStoryLine) PinStoryLabel(entry.preview.takeIf { it.hasPreview }, Modifier)
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun PinItem(
    t: Thread,
    api: Api,
    onOpen: (Thread) -> Unit,
    selecting: Boolean,
    selected: Boolean,
    onToggle: (Thread) -> Unit,
    story: GraphStoryPerson?,
    showStoryLine: Boolean,
    onBadgeWidth: (Int) -> Unit,
    menu: @Composable (thread: Thread, dismiss: () -> Unit) -> Unit,
) {
    var open by remember { mutableStateOf(false) }
    Box {
        Column(
            Modifier.width(PinItemWidth).clip(MaterialTheme.shapes.medium)
                .background(if (selected) MaterialTheme.colorScheme.primary.copy(alpha = 0.10f) else Color.Transparent)
                .combinedClickable(onClick = { if (selecting) onToggle(t) else onOpen(t) },
                    onLongClick = { if (selecting) onToggle(t) else open = true })
                .alpha(if (t.muted) 0.58f else 1f)
                .padding(vertical = 4.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Box {
                val networks = badgeNetworks(t)
                // The ring shows the story, but the whole pin opens the chat (views.md "Pinning").
                val ring = if (story == null) Modifier else Modifier.storyRing(story.preview.key.isNotBlank(), story.unseenTs > 0)
                Box(ring) {
                    ThreadPicture(t, t.title.ifBlank { pinName(t) }, api, size = PinAvatar - if (story == null) 0 else 6,
                        networks = networks)
                }
                if (t.unreadCount > 0) {
                    Box(Modifier.align(Alignment.TopEnd).offset(x = PinUnreadOffset, y = (-2).dp)
                        .onSizeChanged { onBadgeWidth(it.width) }.clip(CircleShape)
                        .background(MaterialTheme.colorScheme.surface).padding(1.5.dp).clip(CircleShape)
                        .background(if (t.muted) MaterialTheme.colorScheme.outline else MaterialTheme.colorScheme.primary)
                        .defaultMinSize(minWidth = 16.dp).padding(horizontal = 4.dp, vertical = 1.dp),
                        contentAlignment = Alignment.Center) {
                        Text(railCountText(t.unreadCount), color = MaterialTheme.colorScheme.onPrimary, fontSize = 10.sp, lineHeight = 12.sp)
                    }
                }
            }
            Text(pinName(t), style = MaterialTheme.typography.labelSmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
                textAlign = TextAlign.Center, fontWeight = if (t.unreadCount > 0) FontWeight.Bold else FontWeight.Normal,
                modifier = Modifier.padding(horizontal = 4.dp, vertical = 2.dp))
            if (showStoryLine) PinStoryLabel(story?.preview?.takeIf { it.hasPreview }, Modifier)
        }
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) { menu(t) { open = false } }
    }
}

@Composable
private fun PinStoryLabel(preview: GraphStoryPreview?, modifier: Modifier) {
    Text(preview?.label().orEmpty(), style = MaterialTheme.typography.labelSmall, maxLines = 1,
        overflow = TextOverflow.Ellipsis, color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = modifier.padding(horizontal = 4.dp))
}
