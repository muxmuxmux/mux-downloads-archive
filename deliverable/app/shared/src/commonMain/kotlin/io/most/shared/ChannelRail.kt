package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.border
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.selection.toggleable
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.IconButton
import androidx.compose.runtime.getValue
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.ui.unit.Dp
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.zIndex
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/**
 * One entry of the channel rail (views.md "Channel rail"): a network, an account, a group of them, a
 * tracking type, a label or a top-section filter.
 */
data class RailChannel(val key: String, val label: String, val network: String, val accountId: String? = null, val kind: String? = null,
    val labelId: Long? = null, val color: String? = null, val tag: String? = null,
    /** A GitHub repository's filter key, repo:<account>/<owner>/<name> (github.md "Repositories"). */
    val repo: String? = null,
    /** A Discord guild's filter key, space:<account>/<guild> (views.md "Channel rail"). */
    val space: String? = null,
    /** A filter of the rail's top section, such as Drafts or Archived (views.md "Channel rail"). */
    val filter: RailFilter? = null,
    /** A group's own entry: it filters to everything in the group (views.md "Channel rail"). */
    val group: RailGroup? = null,
    /** The networks a group spans; a group filters to all of them. */
    val networks: List<String> = emptyList(),
    /** Tracking types, for the Deliveries and Travel entries (tracking.md "What the user sees"). */
    val trackingTypes: List<String> = emptyList()) {
    /** The Drafts entry: the threads with a draft (views.md "Drafts"). */
    val drafts: Boolean get() = filter == RailFilter.Drafts

    /** The Requests entry: pending requests in place of the threads (requests.md "Requests view"). */
    val requests: Boolean get() = filter == RailFilter.Requests

    /** The Photos browser takes the hub's content area while the rail remains available. */
    val photos: Boolean get() = key == PhotosChannel.key
    val calendar: Boolean get() = key == CalendarChannel.key
    val scheduled: Boolean get() = key == ScheduledChannel.key

    /** The hub filter this channel applies on top of the user's other filters. */
    fun apply(f: HubFilter): HubFilter =
        if (photos || calendar || scheduled) f
        else if (filter != null) filter.apply(f)
        else if (trackingTypes.isNotEmpty()) f.copy(trackingTypes = trackingTypes, networks = emptyList(), accountIds = emptyList())
        else if (kind != null && group != null) f.copy(kinds = listOf(kind), networks = emptyList(), accountIds = emptyList())
        else if (group != null) f.copy(networks = networks, accountIds = emptyList())
        else if (repo != null) f.copy(repos = listOf(repo), networks = emptyList(), accountIds = emptyList())
        else if (space != null) f.copy(spaces = listOf(space), networks = emptyList(), accountIds = emptyList())
        else if (labelId != null) f.copy(labelIds = listOf(labelId))
        else if (kind != null) f.copy(kinds = listOf(kind), networks = emptyList(), accountIds = emptyList())
        else if (accountId != null) f.copy(accountIds = listOf(accountId), networks = emptyList())
        else f.copy(networks = listOf(network), accountIds = emptyList())

    fun matches(t: Thread): Boolean = when {
        photos || scheduled -> false
        filter != null -> filter.matches(t)
        trackingTypes.isNotEmpty() -> t.trackingType in trackingTypes || t.kind == "marketplace" && MarketplaceType in trackingTypes
        kind != null && group != null -> t.kind == kind
        group != null -> t.networks.any { it in networks }
        repo != null -> repoMatches(repo, t)
        space != null -> t.spaces.any { spaceKey(it.accountId, it.id) == space }
        labelId != null -> labelId in t.labels
        kind != null -> t.kind == kind
        accountId != null -> accountId in t.accountIds
        else -> network in t.networks
    }
}

/**
 * A filter of the rail's top section (views.md "Channel rail"). Selecting one narrows the hub list in
 * place, like a network: the rail stays open, the top bar shows [label], and the list shows [emptyText]
 * when nothing matches. [key] is what the selected channel is remembered by (data-model.md
 * "Preferences"), so it never changes. Search under a filter is the full search, scoped to it
 * (views.md "Search and filters"). A new filter (such as Requests) adds an entry here and its [RailView].
 */
enum class RailFilter(val key: String, val label: String, val emptyText: String) {
    Drafts("drafts", "Drafts", "No drafts"),
    Snoozed("snoozed", "Snoozed", "Nothing snoozed"),
    Archived("archived", "Archived", "Nothing archived"),
    Muted("muted", "Muted", "No muted chats"),
    /** Threads with an unread mention of the user, muted or not (views.md "Hub list"). */
    Mentions("mentions", "Mentions", "No unread mentions"),
    /** Pending requests, shown in place of the threads (requests.md "Requests view"). */
    Requests("requests", "Requests", "No requests");

    /** The hub filter it applies on top of the user's other filters. */
    fun apply(f: HubFilter): HubFilter = when (this) {
        Drafts -> f.copy(hasDraft = true)
        Snoozed -> f.copy(snoozedOnly = true)
        Archived -> f.copy(archivedOnly = true)
        Muted -> f.copy(mutedOnly = true)
        Mentions -> f.copy(mentionsOnly = true)
        Requests -> f // its rows are the requests, not threads
    }

    /** Whether a thread the core listed belongs to it. */
    fun matches(t: Thread): Boolean = when (this) {
        Drafts -> t.draft.isNotBlank()
        Snoozed -> snoozePending(t)
        Archived -> t.archived
        Muted -> t.muted
        Mentions -> t.unreadMention
        Requests -> false
    }

    /** Its rail channel. */
    val channel: RailChannel get() = RailChannel(key, label, network = "", filter = this)
}

/** The rail's Drafts entry (views.md "Drafts"). */
val DraftsChannel = RailFilter.Drafts.channel

/** The rail's Requests entry: a filter whose rows are the pending requests (requests.md). */
val RequestsChannel = RailFilter.Requests.channel

/** The rail's Muted entry: a filter, like Drafts (views.md "Channel rail"). */
val MutedChannel = RailFilter.Muted.channel

/** The rail's Archived entry (views.md "Archive"). */
val ArchivedChannel = RailFilter.Archived.channel

/** The rail's Snoozed entry (views.md "Reminders and snooze"). */
val SnoozedChannel = RailFilter.Snoozed.channel

/** The rail's filters as channels, for restoring the remembered one. */
val railFilterChannels: List<RailChannel> get() = RailFilter.entries.map { it.channel }

/** The phone's call history as a network (phone.md "In the hub"). */
const val PhoneNetwork = "androidcalllog"

/** The rail's Phone entry: the threads with phone calls (phone.md "In the hub"). */
val PhoneChannel = RailChannel("net:$PhoneNetwork", "Phone", PhoneNetwork)

/** Whether a thread has phone calls: what the Phone filter keeps (phone.md "In the hub"). */
fun hasPhoneCalls(t: Thread): Boolean = PhoneNetwork in t.networks

/**
 * The entries of the rail's top section, in their order (views.md "Channel rail"). Those with a
 * [filter] narrow the hub in place. Photos fills the same content area with its own rows.
 */
enum class RailView(val label: String, val filter: RailFilter? = null) {
    Inbox("Inbox"), Drafts("Drafts", RailFilter.Drafts), Map("Map"), Network("Graph"),
    /** The photo browser (google-photos.md "Photos with a person"), while there are people. */
    Photos("Photos"), Calendar("Calendar"), SendLater("Send later"),
    Snoozed("Snoozed", RailFilter.Snoozed), Archived("Archived", RailFilter.Archived), Muted("Muted", RailFilter.Muted),
    /** Mentions: shown while a thread has an unread mention of the user. */
    Mentions("Mentions", RailFilter.Mentions),
    /** Requests (requests.md): shown while there is something in it. */
    Requests("Requests", RailFilter.Requests),
}

/** What decides which of the rail's top entries show. */
data class RailViewState(
    val drafts: Int = 0,
    val graphOn: Boolean = false,
    /** Messages scheduled to send later and still pending. */
    val scheduled: Int = 0,
    /** Snoozes still pending. */
    val snoozed: Int = 0,
    /** Whether Requests has anything to show (requests.md "In the hub and the rail"). */
    val requests: Boolean = false,
    /** Pending requests, the Requests entry's badge. */
    val requestCount: Int = 0,
    /** Threads with an unread mention of the user: the Mentions entry shows while any exist, with this badge. */
    val mentions: Int = 0,
    /** Whether any Google Photos person exists. */
    val photos: Boolean = false,
    val calendar: Boolean = false,
    /** How many people share a live location with the user now: the Map entry's live dot. */
    val live: Int = 0,
)

/** Whether the Map entry carries the green live dot (views.md "Channel rail"). */
fun railMapLive(s: RailViewState): Boolean = s.graphOn && s.live > 0

/** The rail's top entries that show now, in order (views.md "Channel rail"). */
fun railViews(s: RailViewState): List<RailView> = RailView.entries.filter {
    when (it) {
        RailView.Inbox, RailView.SendLater, RailView.Snoozed, RailView.Archived, RailView.Muted -> true
        RailView.Drafts -> s.drafts > 0
        RailView.Map, RailView.Network -> s.graphOn
        RailView.Photos -> s.photos
        RailView.Calendar -> s.calendar
        RailView.Requests -> s.requests
        RailView.Mentions -> s.mentions > 0
    }
}

val PhotosChannel = RailChannel(RailView.Photos.layoutKey, RailView.Photos.label, network = "")
val CalendarChannel = RailChannel(RailView.Calendar.layoutKey, RailView.Calendar.label, network = "")

val ScheduledChannel = RailChannel(RailView.SendLater.layoutKey, RailView.SendLater.label, network = "")

/** The hub selection for a top entry, where it switches the content in place. */
fun RailView.channel(): RailChannel? = when (this) {
    RailView.Photos -> PhotosChannel
    RailView.Calendar -> CalendarChannel
    RailView.SendLater -> ScheduledChannel
    else -> filter?.channel
}

/** A snooze that has not come due yet (views.md "Reminders and snooze"). */
fun snoozePending(t: Thread): Boolean = t.reminder?.let { it.dueTs > 0 && it.firedTs == 0L } == true

/**
 * What the hub says when its list is empty (views.md "Hub list"): each filter its own words, "No
 * results" for a search, and the first-sync wait only while the whole hub is empty and an account is
 * still on its first sync. Null when there are no accounts, where the hub offers to add one instead.
 */
fun hubEmptyText(channel: RailChannel?, filter: HubFilter, query: String, hubEmpty: Boolean, accounts: List<Account>): String? = when {
    query.isNotBlank() -> "No results"
    channel?.filter != null -> channel.filter.emptyText
    channel != null -> "No chats on ${channel.label}"
    filter != HubFilter() -> "Nothing matches these filters."
    accounts.isEmpty() -> null
    hubEmpty && accounts.any(::firstSyncing) -> "Waiting for chats to sync…"
    else -> "No chats yet"
}

/** What system Back does on the hub (views.md "Channel rail"). It never opens or closes the rail. */
enum class HubBack { ExitEdit, CloseDrawer, ExitSearch, ToGroup, ToInbox, Exit }

/**
 * The hub's Back order (views.md "Channel rail", "Search and filters"): the rail's edit mode, then
 * one Back dismisses search entirely, focused or not (the query, the type, the keyboard and the
 * area); then a group's member goes back to its group ([parent]), any other rail selection to Inbox,
 * and on Inbox Back leaves the app.
 */
fun hubBack(searching: Boolean, searchClosable: Boolean, channel: RailChannel?,
    parent: RailChannel? = null, editing: Boolean = false, drawer: Boolean = false): HubBack = when {
    editing -> HubBack.ExitEdit
    // At labels the drawer covers part of the hub: Back closes it fully, like a tap on the scrim.
    drawer -> HubBack.CloseDrawer
    searching || searchClosable -> HubBack.ExitSearch
    channel != null && parent != null -> HubBack.ToGroup
    channel != null -> HubBack.ToInbox
    else -> HubBack.Exit
}

/** An account still connecting or syncing its history, so its chats may not have arrived yet. */
fun firstSyncing(a: Account): Boolean =
    a.kind in setOf("chat", "email") && a.state in setOf("", "STARTING", "CONNECTING", "BACKFILLING")

/** The longest tag under a rail tile. */
internal const val RailTagLength = 8

/**
 * The short tag that tells apart several accounts on one network (views.md "Channel rail"): an
 * email's local part, a phone number's last four digits, or the start of the account's name.
 */
fun railTag(a: Account): String {
    val name = a.remoteName.ifBlank { a.id.substringAfter(':') }.trim()
    val digits = name.filter { it.isDigit() }
    return when {
        '@' in name -> name.substringBefore('@').take(RailTagLength)
        digits.length >= 7 && name.all { it.isDigit() || it in "+-() " } -> "…" + digits.takeLast(4)
        else -> name.take(RailTagLength).trimEnd()
    }
}

/** The one gap of the rail (views.md "Channel rail"): its side margins, its top and bottom, and between tiles. */
val RailGap = 8.dp

/** A rail tile's size. */
private val RailTile = 48.dp

/** Artwork inside the full hit targets and selection tiles. */
internal fun railGlyphSize(small: Boolean = false): Int = if (small) 20 else 25

/** The channel rail's width: a tile with [RailGap] on each side (views.md "Channel rail"). */
val RailWidth = RailTile + RailGap * 2

/** Preferred width of the drawer with names, before the layout reserves room for the hub. */
internal fun railLabelsWidth(windowWidth: Dp): Dp = (windowWidth / 2).coerceIn(168.dp, 208.dp)

/** The compact rail's column: tightly packed tiles on the surface container colour. */
@Composable
fun RailColumn(content: @Composable ColumnScope.() -> Unit) {
    Column(
        Modifier.fillMaxHeight().width(RailWidth).background(MaterialTheme.colorScheme.surfaceContainer)
            .statusBarsPadding().navigationBarsPadding().verticalScroll(rememberScrollState()).padding(vertical = RailGap),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(RailGap),
        content = content,
    )
}

@Composable
private fun RailDivider() {
    // No padding of its own: the column's gap sits on each side, like between two tiles.
    Box(Modifier.fillMaxWidth().padding(horizontal = 12.dp).height(1.dp).background(MaterialTheme.colorScheme.outlineVariant))
}

/**
 * The channel rail (views.md "Channel rail"): a compact left column of the hub with its top section
 * (Inbox, Drafts, Map, Graph, Photos, Send later, Snoozed, Archived, Muted, Requests), then the groups of
 * channels, each a tile that expands to its members, then each label, then the Edit button; the
 * profile switcher stays fixed at the very bottom. In edit mode the tiles wiggle and can be dragged
 * and hidden, hidden ones gather in a Hidden section, and a + adds an account or a label.
 * [HubRailLayout] slides it in and out.
 */
@Composable
fun ChannelRail(
    channels: List<RailChannel>,
    selected: RailChannel?,
    unread: (RailChannel?) -> Int,
    onPick: (RailChannel?) -> Unit,
    onAddAccount: () -> Unit,
    labels: List<RailChannel> = emptyList(),
    /** The rail's very bottom, below the Edit button (the profile switcher). */
    bottomContent: @Composable ColumnScope.() -> Unit = {},
    /** What decides the top section's entries and their badges. */
    views: RailViewState = RailViewState(),
    /** Opens a top entry that is a destination (Map, Graph, Send later); the others are filters. */
    onOpenView: (RailView) -> Unit = {},
    /** The user's order and hidden entries. */
    layout: RailLayout = RailLayout(),
    onLayout: (RailLayout) -> Unit = {},
    edit: RailEdit = RailEdit(),
    onEdit: (RailEdit) -> Unit = {},
    /** The + in edit mode: New label. */
    onNewLabel: () -> Unit = {},
    /** The keys of the groups the user expanded (`hub.rail_expanded`). */
    expanded: Set<String> = emptySet(),
    onExpanded: (Set<String>) -> Unit = {},
    /** How far the rail is into its labels stage: 0 icons only … 1 names beside every icon. */
    labelFraction: Float = 0f,
    headerContent: @Composable ColumnScope.() -> Unit = {},
) = CompositionLocalProvider(LocalRailLabels provides labelFraction) {
    val editing = edit.editing
    val sections = railSections(railViews(views), channels, labels, layout, editing)
    val reduced = rememberReducedMotion()
    val wiggle = rememberWiggle(editing && !reduced)
    val enterEdit: (() -> Unit)? = if (editing) null else ({ onEdit(edit.longPress()) })
    fun eye(key: String): RailEye? {
        if (!editing || key == RailLayout.InboxKey) return null
        val hidden = layout.isHidden(key)
        return RailEye(hidden) { onLayout(if (hidden) layout.show(key) else layout.hide(key)) }
    }
    fun grouping(g: RailGroupEntry): RailGroupControl? = if (!editing) null
    else RailGroupControl(g.grouped) { onLayout(layout.toggleGrouping(g)) }

    @Composable
    fun ChannelTile(
        c: RailChannel, modifier: Modifier = Modifier, eyeKey: String? = c.key, member: Boolean = false,
        drag: RailDrag? = null, hiddenByParent: Boolean = false,
    ) {
        RailEntry(c.label, c.network.ifBlank { null }, selected?.key == c.key, unread(c), color = c.color,
            icon = railChannelIcon(c), tag = c.tag ?: c.labelId?.let { c.label.take(RailTagLength).trimEnd() },
            modifier = modifier, onLongClick = enterEdit, eye = eyeKey?.let(::eye), rotation = wiggle,
            enabled = !editing, editing = editing, small = member, slot = if (member) RailGroupSlot else RailWidth,
            dim = editing && (layout.isHidden(c.key) || hiddenByParent), drag = drag) { onPick(c) }
    }
    Column(
        // As wide as its stage: the icon rail, or the drawer with names.
        Modifier.fillMaxHeight().fillMaxWidth().background(MaterialTheme.colorScheme.surfaceContainer)
            .statusBarsPadding().navigationBarsPadding().padding(vertical = RailGap),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(RailGap),
    ) {
        headerContent()
        // The entries and the Edit button scroll; the profile switcher stays in place.
        Column(
            Modifier.weight(1f).fillMaxWidth().verticalScroll(rememberScrollState()),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(RailGap),
        ) {
            val viewKeys = sections.views.map { it.layoutKey }
            ReorderColumn(viewKeys, editing, onMove = { from, to -> onLayout(layout.moved(viewKeys, from, to)) }) { key, mod, drag ->
                val v = sections.views.first { it.layoutKey == key }
                val c = v.channel()
                val isSelected = if (v == RailView.Inbox) selected == null else c != null && selected?.key == c.key
                val badge = when (v) {
                    RailView.Inbox -> unread(null)
                    RailView.Drafts -> views.drafts
                    RailView.SendLater -> views.scheduled
                    RailView.Snoozed -> views.snoozed
                    RailView.Requests -> views.requestCount
                    RailView.Mentions -> views.mentions
                    else -> 0 // Archived and Muted never badge the rail
                }
                // The Map entry: a green live dot and "Map · 2 live" while anyone shares a live location.
                val live = v == RailView.Map && railMapLive(views)
                RailEntry(if (v == RailView.Map) railMapLabel(views.live) else v.label, null, isSelected, badge, icon = railViewIcon(v),
                    modifier = mod, onLongClick = enterEdit, eye = eye(key), rotation = wiggle, enabled = !editing, live = live,
                    editing = editing, dim = editing && layout.isHidden(key) && v != RailView.Inbox, drag = drag) {
                    when {
                        v == RailView.Inbox -> onPick(null)
                        c != null -> onPick(c)
                        else -> onOpenView(v)
                    }
                }
            }
            if (sections.groups.isNotEmpty()) RailDivider()
            // Expanding is the user's own toggle, apart from the selection (views.md "Channel rail").
            val openKeys = railExpandedKeys(expanded, selected, sections.groups, editing)
            val networkRows = sections.networkRows
            val networkKeys = networkRows.map { it.key }
            ReorderColumn(networkKeys, editing, onMove = { from, to -> onLayout(layout.movedNetworks(networkRows, from, to)) }) { key, mod, drag ->
                val row = networkRows.first { it.key == key }
                val g = row.group
                val flatMember = row.member
                val groupHidden = layout.isHidden(g.entry.key)
                if (flatMember != null) {
                    Column(mod, horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(RailGap)) {
                        ChannelTile(flatMember, drag = drag, hiddenByParent = groupHidden)
                        val parentHidden = groupHidden || layout.isHidden(flatMember.key)
                        for (child in g.childrenOf(flatMember)) ChannelTile(child, eyeKey = null, hiddenByParent = parentHidden)
                    }
                } else {
                    val shown = key in openKeys
                    RailGroupBox(shown, reduced, mod.padding(vertical = RailGroupSpace)) {
                        RailEntry(g.entry.label, null, selected?.key == g.entry.key, if (g.grouped) unread(g.entry) else 0,
                            icon = railGroupIcon(g.group), tag = g.entry.label, onLongClick = enterEdit,
                            eye = eye(key), rotation = wiggle, header = shown.takeIf { g.grouped }, enabled = g.grouped,
                            slot = RailGroupSlot, editing = editing, dim = editing && (groupHidden || !g.grouped),
                            drag = drag, grouping = grouping(g)) {
                            val tap = tapRailGroup(g, expanded, selected, sections.groups, editing)
                            onExpanded(tap.expanded)
                            tap.pick?.let(onPick)
                        }
                        if (g.grouped) {
                            val panel: @Composable () -> Unit = {
                                val memberKeys = g.primary.map { it.key }
                                RailGroupMembers {
                                    ReorderColumn(memberKeys, editing, onMove = { from, to -> onLayout(layout.movedMember(key, memberKeys, from, to)) }) { mk, mmod, memberDrag ->
                                        val m = g.primary.first { it.key == mk }
                                        Column(mmod, horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(RailGap)) {
                                            ChannelTile(m, member = true, drag = memberDrag, hiddenByParent = groupHidden)
                                            val parentHidden = groupHidden || layout.isHidden(m.key)
                                            for (child in g.childrenOf(m)) {
                                                ChannelTile(child, eyeKey = null, member = true, hiddenByParent = parentHidden)
                                            }
                                        }
                                    }
                                }
                            }
                            if (reduced) { if (shown) panel() }
                            else AnimatedVisibility(shown, enter = expandVertically() + fadeIn(), exit = shrinkVertically() + fadeOut()) { panel() }
                        }
                    }
                }
            }
            if (sections.labels.isNotEmpty()) {
                // Each label is its own entry (views.md "Labels"): a dot alone does not say which, so the name's start is the tag.
                RailDivider()
                val labelKeys = sections.labels.map { it.key }
                ReorderColumn(labelKeys, editing, onMove = { from, to -> onLayout(layout.moved(labelKeys, from, to)) }) { key, mod, drag ->
                    ChannelTile(sections.labels.first { it.key == key }, mod, drag = drag)
                }
            }
            if (edit.showsAdd) RailAdd(onAddAccount, onNewLabel)
            // Edit, or Done while editing: a plain icon on the rail's background, without a tile.
            Box(Modifier.fillMaxWidth().height(RailTile).clickable { onEdit(edit.toggle()) }, contentAlignment = Alignment.Center) {
                Icon(if (editing) Glyphs.Check else MenuGlyphs.Edit, contentDescription = if (editing) "Done" else "Edit rail",
                    tint = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.size(railGlyphSize().dp))
            }
        }
        RailDivider()
        bottomContent()
    }
}

/** The extra space above and below a group, in addition to the rail's gap. */
private val RailGroupSpace = 4.dp

/** A member's tile inside an expanded group: smaller than a header's (views.md "Channel rail"). */
private val RailMemberTile = 40.dp

/** The shared icon column for a group's header and its members. */
private val RailGroupInset = RailGap / 2
private val RailGroupSlot = RailWidth - RailGroupInset * 2

/**
 * A group on the rail (views.md "Channel rail"): while [open], its header and members share a softly
 * tinted container with a thin outline, so they read as one unit; folded, it is just the header.
 */
@Composable
private fun RailGroupBox(open: Boolean, reduced: Boolean, modifier: Modifier, content: @Composable ColumnScope.() -> Unit) {
    val target = if (open) 1f else 0f
    val t = if (reduced) target else animateFloatAsState(target, tween(180), label = "group").value
    val shape = RoundedCornerShape(16.dp)
    val colors = MaterialTheme.colorScheme
    Column(
        modifier.padding(horizontal = RailGroupInset).fillMaxWidth()
            .background(colors.primary.copy(alpha = 0.07f * t), shape)
            .border(1.dp, colors.outlineVariant.copy(alpha = t), shape)
            .padding(vertical = RailGap * t),
        horizontalAlignment = Alignment.CenterHorizontally,
        content = content,
    )
}

/** An expanded group's members share the header's center line, with the guide in the margin. */
@Composable
private fun RailGroupMembers(content: @Composable () -> Unit) {
    val line = MaterialTheme.colorScheme.primary.copy(alpha = 0.35f)
    Box(
        Modifier.padding(top = RailGap).fillMaxWidth()
            .drawBehind {
                val x = 4.dp.toPx()
                drawLine(line, Offset(x, 2.dp.toPx()), Offset(x, size.height - 2.dp.toPx()), strokeWidth = 2.dp.toPx(), cap = StrokeCap.Round)
            },
        contentAlignment = Alignment.TopCenter,
    ) { content() }
}

/** The + of edit mode: Add account or New label. */
@Composable
private fun RailAdd(onAddAccount: () -> Unit, onNewLabel: () -> Unit) {
    var menu by remember { mutableStateOf(false) }
    Box(Modifier.fillMaxWidth().height(RailTile).clickable { menu = true }, contentAlignment = Alignment.Center) {
        Icon(Glyphs.Add, contentDescription = "Add", tint = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.size(railGlyphSize().dp))
        DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
            DropdownMenuItem(leadingIcon = menuIcon(Glyphs.PersonAdd), text = { Text("Add account") }, onClick = { menu = false; onAddAccount() })
            DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Tag), text = { Text("New label") }, onClick = { menu = false; onNewLabel() })
        }
    }
}

/** The gentle wiggle of edit mode, in degrees; still when [on] is false (and with reduced motion). */
@Composable
private fun rememberWiggle(on: Boolean): Float {
    if (!on) return 0f
    val t = rememberInfiniteTransition(label = "wiggle")
    val angle by t.animateFloat(-1.5f, 1.5f, infiniteRepeatable(tween(150), RepeatMode.Reverse), label = "wiggle")
    return angle
}

/**
 * A column whose items can be dragged up and down while [enabled] (views.md "Channel rail", edit
 * mode). An item follows the finger and swaps with its neighbour once past half of it; [onMove] gets
 * each swap. The pointer modifier is applied only to the row's grip.
 */
@Composable
private fun ReorderColumn(keys: List<String>, enabled: Boolean, onMove: (from: Int, to: Int) -> Unit,
    item: @Composable (key: String, modifier: Modifier, drag: RailDrag?) -> Unit) {
    val current by rememberUpdatedState(keys)
    val move by rememberUpdatedState(onMove)
    var dragging by remember { mutableStateOf<String?>(null) }
    var offset by remember { mutableStateOf(0f) }
    val heights = remember { mutableStateMapOf<String, Int>() }
    val gap = with(LocalDensity.current) { RailGap.toPx() }
    Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(RailGap)) {
        for ((index, k) in keys.withIndex()) key(k) {
            fun moveBy(delta: Int): Boolean {
                val i = current.indexOf(k)
                if (i < 0 || i + delta !in current.indices) return false
                move(i, i + delta)
                return true
            }
            val drag = if (!enabled || keys.size < 2) null else RailDrag(
                modifier = Modifier.pointerInput(k) {
                    detectVerticalDragGestures(
                        onDragStart = { dragging = k; offset = 0f },
                        onDragEnd = { dragging = null; offset = 0f },
                        onDragCancel = { dragging = null; offset = 0f },
                    ) { change, dy ->
                        change.consume()
                        offset += dy
                        val ks = current
                        val i = ks.indexOf(k)
                        if (i >= 0) {
                            val above = ks.getOrNull(i - 1)?.let(heights::get)
                            val below = ks.getOrNull(i + 1)?.let(heights::get)
                            val step = railDragStep(offset, above, below, gap)
                            if (step != 0f && moveBy(if (step > 0) 1 else -1)) offset -= step
                        }
                    }
                },
                moveUp = if (index > 0) ({ moveBy(-1) }) else null,
                moveDown = if (index < keys.lastIndex) ({ moveBy(1) }) else null,
            )
            item(k, Modifier.onSizeChanged { heights[k] = it.height }.zIndex(if (dragging == k) 1f else 0f)
                .graphicsLayer { translationY = if (dragging == k) offset else 0f }, drag)
        }
    }
}

/** The signed row displacement after crossing a measured neighbour's midpoint. */
internal fun railDragStep(offset: Float, above: Int?, below: Int?, gap: Float): Float {
    val height = (if (offset < 0) above else below) ?: return 0f
    val step = height + gap
    return when {
        offset < -step / 2 -> -step
        offset > step / 2 -> step
        else -> 0f
    }
}

/** The glyph of a top entry of the rail. */
fun railViewIcon(v: RailView): ImageVector = when (v) {
    RailView.Inbox -> Glyphs.Inbox
    RailView.Drafts -> Glyphs.Compose
    RailView.Map -> MapGlyph
    RailView.Network -> NetworkGlyph
    RailView.Photos -> Glyphs.Gallery
    RailView.Calendar -> Glyphs.Event
    RailView.SendLater -> Glyphs.Clock
    RailView.Snoozed -> Glyphs.Snooze
    RailView.Archived -> Glyphs.Archive
    RailView.Muted -> Glyphs.BellOff
    RailView.Mentions -> Glyphs.Mention
    RailView.Requests -> Glyphs.PersonAdd
}

private class RailEye(val hidden: Boolean, val onToggle: () -> Unit)
private class RailGroupControl(val grouped: Boolean, val onToggle: () -> Unit)
private class RailDrag(val modifier: Modifier, val moveUp: (() -> Boolean)?, val moveDown: (() -> Boolean)?)

private val RailControlWidth = 48.dp

private val RailGripGlyph = glyph("rail_grip") {
    stroked(2f) {
        moveTo(5f, 6f); lineTo(19f, 6f)
        moveTo(5f, 12f); lineTo(19f, 12f)
        moveTo(5f, 18f); lineTo(19f, 18f)
    }
}

private val RailGroupedGlyph = glyph("rail_grouped") {
    stroked(1.8f) {
        moveTo(4f, 4f); lineTo(20f, 4f); lineTo(20f, 20f); lineTo(4f, 20f); close()
        moveTo(8f, 9f); lineTo(16f, 9f)
        moveTo(8f, 15f); lineTo(16f, 15f)
    }
}

private val RailFlatGlyph = glyph("rail_ungrouped") {
    stroked(1.8f) {
        moveTo(4f, 7f); lineTo(7f, 7f)
        moveTo(10f, 7f); lineTo(20f, 7f)
        moveTo(4f, 17f); lineTo(7f, 17f)
        moveTo(10f, 17f); lineTo(20f, 17f)
    }
}

@Composable
private fun RailDragHandle(label: String, drag: RailDrag) {
    Box(
        Modifier.size(RailControlWidth).then(drag.modifier).semantics {
            contentDescription = "Reorder $label"
            customActions = buildList {
                drag.moveUp?.let { add(CustomAccessibilityAction("Move $label up", it)) }
                drag.moveDown?.let { add(CustomAccessibilityAction("Move $label down", it)) }
            }
        },
        contentAlignment = Alignment.Center,
    ) {
        Icon(RailGripGlyph, contentDescription = null, tint = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.size(20.dp))
    }
}

@Composable
private fun RailVisibility(label: String, eye: RailEye) {
    Box(
        Modifier.size(RailControlWidth).toggleable(value = !eye.hidden, role = Role.Switch, onValueChange = { eye.onToggle() })
            .semantics { contentDescription = if (eye.hidden) "Show $label" else "Hide $label" },
        contentAlignment = Alignment.Center,
    ) {
        Icon(if (eye.hidden) Glyphs.EyeOff else Glyphs.Eye, contentDescription = null,
            tint = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.size(20.dp))
    }
}

@Composable
private fun RailGroupButton(label: String, grouping: RailGroupControl) {
    IconButton(
        onClick = grouping.onToggle,
        modifier = Modifier.size(RailControlWidth).semantics {
            stateDescription = if (grouping.grouped) "Grouped" else "Ungrouped"
        },
    ) {
        Icon(if (grouping.grouped) RailFlatGlyph else RailGroupedGlyph,
            contentDescription = if (grouping.grouped) "Ungroup $label" else "Group $label",
            tint = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.size(20.dp))
    }
}

/**
 * One rail tile: the glyph in a small rounded square, an unread badge, and an optional short [tag]
 * under it. In edit mode the body tilts by [rotation] degrees and dims for hidden entries.
 * The visibility, grouping and drag controls have their own touch and accessibility targets.
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun RailEntry(label: String, network: String?, selected: Boolean, unread: Int, color: String? = null,
    icon: ImageVector? = null, tag: String? = null, modifier: Modifier = Modifier, onLongClick: (() -> Unit)? = null,
    eye: RailEye? = null, rotation: Float = 0f, dim: Boolean = false, enabled: Boolean = true,
    header: Boolean? = null, small: Boolean = false, slot: Dp = RailWidth, live: Boolean = false,
    editing: Boolean = false, drag: RailDrag? = null, grouping: RailGroupControl? = null, onClick: () -> Unit) {
    val tile = if (small) RailMemberTile else RailTile
    val glyph = railGlyphSize(small)
    val corner = RoundedCornerShape(if (small) 10.dp else 12.dp)
    // At the labels stage the name fades in beside the tile (views.md "Channel rail").
    val names = if (editing) 1f else railNamesAlpha(LocalRailLabels.current)
    Row(modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        if (drag != null) RailDragHandle(label, drag)
        else if (editing) Spacer(Modifier.width(RailControlWidth))
        val click = if (enabled || onLongClick != null) {
            Modifier.combinedClickable(onClick = { if (enabled) onClick() }, onLongClick = onLongClick)
        } else Modifier
        Row(
            Modifier.weight(1f).then(click)
                .semantics(mergeDescendants = true) {
                    contentDescription = label
                    if (header != null) stateDescription = if (header) "Expanded" else "Collapsed"
                }
                .graphicsLayer { rotationZ = rotation; alpha = if (dim) 0.45f else 1f },
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(Modifier.width(if (editing) minOf(slot, 44.dp) else slot), horizontalAlignment = Alignment.CenterHorizontally) {
                Box {
                    if (icon == null && color == null && network != null && NetworkLogos.colour) {
                        // The colour icons: the tile itself takes the brand colour, a ring marks the selected one.
                        NetworkTile(network, tile, corner, markFraction = glyph.dp / tile, selected = selected,
                            contentDescription = null, maxMarkSize = glyph.dp)
                    } else Box(
                        Modifier.size(tile).clip(corner)
                            .background(if (selected) MaterialTheme.colorScheme.secondaryContainer else MaterialTheme.colorScheme.surfaceVariant),
                        contentAlignment = Alignment.Center,
                    ) {
                        if (icon != null) Icon(icon, contentDescription = null, modifier = Modifier.size(glyph.dp))
                        else if (color != null) LabelDot(color, if (small) 13 else 16)
                        else if (network == null) Icon(Glyphs.Inbox, contentDescription = null, modifier = Modifier.size(glyph.dp))
                        else NetworkIcon(network, glyph)
                    }
                    if (unread > 0) RailCount(unread, Modifier.align(Alignment.TopEnd).offset(x = 4.dp, y = (-4).dp))
                    else if (live) RailLiveDot(Modifier.align(Alignment.TopEnd).offset(x = 5.dp, y = (-5).dp))
                    if (header != null) RailChevron(header, Modifier.align(Alignment.BottomEnd).offset(x = 4.dp, y = 4.dp))
                }
                if (tag != null && names < 1f) {
                    // Compact captions fade as the full name appears beside the icon.
                    Text(tag, fontSize = if (small) 8.sp else 9.sp, lineHeight = 10.sp, maxLines = 1, overflow = TextOverflow.Clip,
                        fontWeight = if (header != null) FontWeight.SemiBold else null,
                        color = if (header != null) MaterialTheme.colorScheme.onSurface else MaterialTheme.colorScheme.onSurfaceVariant,
                        textAlign = TextAlign.Center,
                        modifier = Modifier.padding(horizontal = 2.dp, vertical = 1.dp)
                            .graphicsLayer { alpha = 1f - names }.clearAndSetSemantics {})
                }
            }
            if (names > 0f) {
                Text(label, maxLines = if (names == 1f) 2 else 1, overflow = TextOverflow.Ellipsis,
                    style = if (small) MaterialTheme.typography.bodySmall else MaterialTheme.typography.bodyMedium,
                    fontWeight = if (header != null) FontWeight.SemiBold else null,
                    color = if (header != null || selected) MaterialTheme.colorScheme.onSurface else MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.weight(1f).padding(end = RailGap).graphicsLayer { alpha = names }.clearAndSetSemantics {})
            }
        }
        if (grouping != null) RailGroupButton(label, grouping)
        if (eye != null) RailVisibility(label, eye)
    }
}

/** How far the rail is into its labels stage, 0 at icons … 1 fully widened (views.md "Channel rail"). */
val LocalRailLabels = compositionLocalOf { 0f }

/** The names' opacity for the labels stage's [fraction]: they fade in over the second half of the widening. */
fun railNamesAlpha(fraction: Float): Float = ((fraction - 0.3f) / 0.7f).coerceIn(0f, 1f)

/** A group header's chevron: down while folded, up while [open], in the quiet badge's pill. */
@Composable
private fun RailChevron(open: Boolean, modifier: Modifier = Modifier) {
    val angle by animateFloatAsState(if (open) -90f else 90f, tween(180), label = "chevron")
    Box(
        modifier.size(14.dp).clip(CircleShape).background(MaterialTheme.colorScheme.surfaceContainer).padding(1.dp)
            .clip(CircleShape).background(MaterialTheme.colorScheme.surfaceContainerHighest),
        contentAlignment = Alignment.Center,
    ) {
        Icon(SettingsGlyphs.Chevron, contentDescription = null, tint = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.size(10.dp).graphicsLayer { rotationZ = angle })
    }
}

/**
 * A rail tile's count (views.md "Channel rail"): small and quiet, the secondary text on a neutral pill
 * with a thin ring in the rail's colour that sets it off the tile, never the accent fill. Over 99 it
 * reads "99+".
 */
@Composable
fun RailCount(count: Int, modifier: Modifier = Modifier) {
    Box(
        modifier.clip(CircleShape).background(MaterialTheme.colorScheme.surfaceContainer).padding(1.dp)
            .clip(CircleShape).background(MaterialTheme.colorScheme.surfaceContainerHighest)
            .defaultMinSize(minWidth = 14.dp).padding(horizontal = 3.dp, vertical = 1.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(railCountText(count), color = MaterialTheme.colorScheme.onSurfaceVariant, fontSize = 10.sp, lineHeight = 12.sp,
            fontWeight = FontWeight.Medium)
    }
}

/** A rail count as shown: the number, or "99+" above 99. */
fun railCountText(count: Int): String = if (count > 99) "99+" else "$count"

/** The top bar's title while a channel is selected: its glyph and name. */
@Composable
fun RailTitle(channel: RailChannel) {
    Row(verticalAlignment = Alignment.CenterVertically) {
        val view = when {
            channel.photos -> RailView.Photos
            channel.calendar -> RailView.Calendar
            channel.scheduled -> RailView.SendLater
            else -> channel.filter?.let { f -> RailView.entries.firstOrNull { it.filter == f } }
        }
        if (view != null) Icon(railViewIcon(view), contentDescription = null, modifier = Modifier.size(22.dp))
        else if (channel.color != null) LabelDot(channel.color, 14)
        else NetworkIcon(channel.network, 22)
        Text("  " + channel.label, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}
