package io.most.shared

import androidx.compose.ui.graphics.vector.ImageVector
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json

// The channel rail's groups, order and edit mode (views.md "Channel rail"). Pure logic; ChannelRail.kt
// draws it.

/** The rail's groups of channels, in their default order. */
enum class RailGroup(val key: String, val label: String) {
    Phone("phone", "Phone"),
    Chats("chats", "Chats"),
    Social("social", "Social"),
    Email("email", "Email"),
    GitHub("github", "Developer"),
    Nearby("nearby", "Nearby"),
    Travel("travel", "Travel"),
    Shopping("shopping", "Shopping");

    /** The group's own entry's key, as the selection and the layout remember it. */
    val entryKey: String get() = "group:$key"
}

/** Chat networks known in this order; any other follows alphabetically. Google Messages is a chat. */
private val chatOrder = listOf("whatsapp", "messenger", "telegram", "signal", "gmessages")

/** The social networks, Instagram first, then alphabetically. */
private val socialOrder = listOf("instagram", "linkedin", "reddit", "x")

/** The local exchanges that need no server, in their order. */
private val nearbyOrder = listOf(ArrivalsNetwork, "bitchat", "localsend", "kdeconnect", "bonjour")

/** Tracking's travel types, in their order, with their names. */
val TravelTypes = listOf("flights" to "Flights", "stays" to "Stays", "cars" to "Car rentals", "rides" to "Rides",
    "bookings" to "Bookings", "trips" to "Trips")

/** Tracking's delivery type. */
const val DeliveriesType = "deliveries"

/** The Deliveries entry: Tracking's parcels, a member of Shopping beside Orders (shopping.md "Sidebar and search"). */
val DeliveriesChannel = RailChannel("trk:$DeliveriesType", "Deliveries", TrackingNetwork, tag = "Delivery",
    trackingTypes = listOf(DeliveriesType))

/** A Travel member: one tracking type, such as Flights. */
fun travelChannel(type: String, label: String): RailChannel =
    RailChannel("trk:$type", label, TrackingNetwork, tag = label.take(8).trimEnd(), trackingTypes = listOf(type))

/** Tracking's shopping types, in their order, with their names (shopping.md "Sidebar and search"). */
val ShoppingTypes = listOf("orders" to "Orders", "returns" to "Returns", "pricewatch" to "Price watch")

/** The marketplace type: Facebook Marketplace chats and Kijiji's and Craigslist's replies. */
const val MarketplaceType = "marketplace"

/** A Shopping member: one tracking type, such as Orders. */
fun shoppingChannel(type: String, label: String): RailChannel =
    RailChannel("trk:$type", label, TrackingNetwork, tag = label.take(8).trimEnd(), trackingTypes = listOf(type))

/** The Shopping group's Marketplace entry (views.md "Marketplace threads", shopping.md). */
val MarketplaceChannel = RailChannel("kind:marketplace", "Marketplace", "marketplace", kind = "marketplace",
    trackingTypes = listOf(MarketplaceType))

/** Shopping's tracking members in their order: Deliveries right after Orders. */
private val shoppingMemberTypes = listOf(ShoppingTypes[0].first, DeliveriesType) + ShoppingTypes.drop(1).map { it.first }

/** Every type the Shopping group's own entry filters to, Deliveries included. */
private val shoppingTypeKeys = shoppingMemberTypes + MarketplaceType

/** The group a channel belongs to. */
fun railGroupOf(c: RailChannel): RailGroup = when {
    c.group != null -> c.group
    c.trackingTypes.any { it in shoppingTypeKeys } || c.kind == "marketplace" -> RailGroup.Shopping
    c.network == TrackingNetwork -> RailGroup.Travel
    c.network == PhoneNetwork -> RailGroup.Phone
    c.network in EmailNetworks -> RailGroup.Email
    c.network == "github" -> RailGroup.GitHub
    c.network in nearbyOrder -> RailGroup.Nearby
    c.network in socialOrder -> RailGroup.Social
    else -> RailGroup.Chats
}

/** One entry per network, or one per account where a network has several, told apart by a short tag. */
private fun networkEntries(n: String, accts: List<Account>): List<RailChannel> =
    if (accts.size < 2) listOf(RailChannel("net:$n", networkLabel(n), n))
    else accts.sortedBy { it.id }.map {
        RailChannel("acct:${it.id}", "${networkLabel(n)} · ${shortAccountName(it)}", n, it.id, tag = railTag(it))
    }

private fun ordered(networks: Collection<String>, known: List<String>): List<String> =
    networks.sortedWith(compareBy({ known.indexOf(it).let { i -> if (i < 0) known.size else i } }, { it }))

/**
 * The rail's channels, every group's members in the groups' default order (views.md "Channel rail").
 * Most come from the accounts; Travel and Shopping (Deliveries among it) from the [threads] there are.
 */
fun railChannels(accounts: List<Account>, threads: List<Thread> = emptyList()): List<RailChannel> {
    val byNetwork = accounts.groupBy { it.network }
    val phone = if (PhoneNetwork in byNetwork) listOf(PhoneChannel) else emptyList()
    val chatNets = accounts.filter { it.kind == "chat" && it.network !in socialOrder && it.network !in nearbyOrder }.map { it.network }.toSet()
    val chats = ordered(chatNets, chatOrder).flatMap { networkEntries(it, byNetwork[it].orEmpty()) }
    val social = ordered(byNetwork.keys.filter { it in socialOrder }, socialOrder).flatMap { networkEntries(it, byNetwork[it].orEmpty()) }
    // One entry per Gmail or Outlook account, Gmail first.
    val email = accounts.filter { it.network in EmailNetworks }
        .sortedWith(compareBy({ it.network != "gmail" }, { it.remoteName.ifBlank { it.id } }))
    val mail = email.map {
        RailChannel("acct:${it.id}", it.remoteName.ifBlank { networkLabel(it.network) }, it.network, it.id,
            tag = if (email.size > 1) railTag(it) else null)
    }
    val nearby = nearbyOrder.filter { it in byNetwork }.flatMap { n ->
        // Quick Share arrivals, like Phone, once their account exists (nearby-share.md).
        if (n == ArrivalsNetwork) listOf(ArrivalsChannel) else networkEntries(n, byNetwork[n].orEmpty())
    }
    val types = threads.map { it.trackingType }.toSet()
    val travel = TravelTypes.filter { it.first in types }.map { (t, label) -> travelChannel(t, label) }
    // Shopping: Orders, Deliveries, Returns, Price watch, then Marketplace.
    val shopping = shoppingMemberTypes.filter { it in types }.map { t ->
        if (t == DeliveriesType) DeliveriesChannel else shoppingChannel(t, ShoppingTypes.first { it.first == t }.second)
    } + if (MarketplaceType in types || threads.any { it.kind == "marketplace" }) listOf(MarketplaceChannel) else emptyList()
    return phone + chats + social + mail + githubRailChannels(accounts) + nearby + travel + shopping
}

/**
 * A group's own entry: it filters to everything in the group. Its networks are its [members']
 * networks; Travel and Shopping filter by every type of theirs, so past trips of any type count.
 */
fun railGroupEntry(g: RailGroup, members: List<RailChannel>): RailChannel = when (g) {
    RailGroup.Travel -> RailChannel(g.entryKey, g.label, TrackingNetwork, group = g, trackingTypes = TravelTypes.map { it.first })
    RailGroup.Shopping -> RailChannel(g.entryKey, g.label, "marketplace", group = g, trackingTypes = shoppingTypeKeys)
    else -> RailChannel(g.entryKey, g.label, "", group = g,
        networks = members.filter { it.repo == null && it.space == null }.map { it.network }.distinct())
}

/** Every group's entry for [channels], so a remembered group can be restored before the rail is drawn. */
fun railGroupEntries(channels: List<RailChannel>): List<RailChannel> =
    channels.groupBy(::railGroupOf).map { (g, members) -> railGroupEntry(g, members) }

/**
 * Every rail channel a remembered selection can name, from the accounts alone (the chats are not
 * loaded yet): the members, every group's entry, and the tracking and Marketplace entries.
 */
fun railRestorable(accounts: List<Account>): List<RailChannel> {
    val members = railChannels(accounts) + DeliveriesChannel + TravelTypes.map { (t, l) -> travelChannel(t, l) } +
        ShoppingTypes.map { (t, l) -> shoppingChannel(t, l) } + MarketplaceChannel
    return members + railGroupEntries(members)
}

/** A group on the rail: its own entry and its members (GitHub organizations and Discord guilds follow their parent). */
data class RailGroupEntry(val group: RailGroup, val entry: RailChannel, val members: List<RailChannel>, val grouped: Boolean) {
    /** The members that count: organizations, repositories and guilds belong to their account. */
    val primary: List<RailChannel> get() = members.filter { it.repo == null && it.space == null }

    /** Whether the category has one displayed primary member. */
    val single: Boolean get() = primary.size == 1

    fun childrenOf(member: RailChannel): List<RailChannel> =
        members.drop(members.indexOf(member) + 1).takeWhile { it.repo != null || it.space != null }
}

@Serializable
enum class RailGrouping {
    @SerialName("auto") Automatic,
    @SerialName("group") Group,
    @SerialName("ungroup") Ungroup,
}

/** One movable network row: a category header or one ungrouped account or network. */
data class RailNetworkRow(val group: RailGroupEntry, val member: RailChannel? = null) {
    val key: String get() = member?.key ?: group.entry.key
}

/**
 * The user's order and hidden entries (data-model.md "Preferences", `hub.rail_layout`): [order] has
 * the top entries', groups' and labels' keys, [members] each group's members' keys, [hidden] the
 * hidden keys. Keys not in them take their default place.
 */
@Serializable
data class RailLayout(
    val order: List<String> = emptyList(),
    val members: Map<String, List<String>> = emptyMap(),
    val hidden: List<String> = emptyList(),
    val grouping: Map<String, RailGrouping> = emptyMap(),
) {
    fun isHidden(key: String): Boolean = key in hidden

    /** Hides an entry; Inbox can't be hidden. */
    fun hide(key: String): RailLayout = if (key == InboxKey || key in hidden) this else copy(hidden = hidden + key)

    fun show(key: String): RailLayout = copy(hidden = hidden - key)

    fun groupingFor(group: RailGroup): RailGrouping = grouping[group.entryKey] ?: RailGrouping.Automatic

    fun withGrouping(group: RailGroup, mode: RailGrouping): RailLayout = copy(
        grouping = if (mode == RailGrouping.Automatic) grouping - group.entryKey else grouping + (group.entryKey to mode),
    )

    fun toggleGrouping(group: RailGroupEntry): RailLayout =
        withGrouping(group.group, if (group.grouped) RailGrouping.Ungroup else RailGrouping.Group)

    /** [shown] after moving its entry at [from] to [to], as the top-level order. */
    fun moved(shown: List<String>, from: Int, to: Int): RailLayout = copy(order = mergeOrder(order, move(shown, from, to)))

    /** A group's [shown] members after moving the one at [from] to [to]. */
    fun movedMember(group: String, shown: List<String>, from: Int, to: Int): RailLayout {
        val moved = move(shown, from, to)
        if (moved == shown) return this
        // Old flat positions must not supersede a newly chosen order inside this group.
        return copy(order = order.filterNot { it in shown },
            members = members + (group to mergeOrder(members[group].orEmpty(), moved)))
    }

    fun movedNetworks(shown: List<RailNetworkRow>, from: Int, to: Int): RailLayout {
        if (from !in shown.indices || to !in shown.indices || from == to) return this
        val reordered = shown.toMutableList().apply { add(to, removeAt(from)) }
        val oldFlatOrder = shown.filter { it.member != null }.groupBy { it.group.entry.key }
        val flatOrder = reordered.filter { it.member != null }.groupBy { it.group.entry.key }
        val displayedHeaders = shown.filter { it.member == null }.mapTo(mutableSetOf()) { it.key }
        val anchors = mutableSetOf<String>()
        val nextOrder = buildList {
            for (row in reordered) {
                val groupKey = row.group.entry.key
                if (row.member == null) {
                    add(groupKey)
                    if (row.group.grouped) {
                        val memberKeys = row.group.primary.map { it.key } + members[groupKey].orEmpty()
                        addAll(order.filter { it in memberKeys })
                    }
                } else {
                    // Lists without a category row retain an anchor at the first member.
                    if (groupKey !in displayedHeaders && anchors.add(groupKey)) add(groupKey)
                    add(row.member.key)
                }
            }
        }
        val nextMembers = flatOrder.filter { (key, rows) -> rows != oldFlatOrder[key] }.mapValues { (key, rows) ->
            mergeOrder(members[key].orEmpty(), rows.map { it.key })
        }
        return copy(order = mergeOrder(order, nextOrder), members = members + nextMembers)
    }

    fun encode(): String = RailLayoutJson.encodeToString(serializer(), this)

    companion object {
        /** Inbox's key; it can't be hidden. */
        const val InboxKey = "view:inbox"

        fun decode(s: String?): RailLayout =
            if (s.isNullOrBlank()) RailLayout()
            else runCatching { RailLayoutJson.decodeFromString(serializer(), s) }.getOrDefault(RailLayout()).migrated()
    }

    /**
     * A layout saved while Deliveries was a group of its own, now a member of Shopping (views.md
     * "Channel rail"): Shopping takes the old group's place when the user never placed Shopping, a
     * hidden Deliveries group becomes a hidden Deliveries member, and everything else is kept. A
     * hidden Shopping with Deliveries shown becomes Shopping shown with its other members hidden, so
     * Deliveries stays where it was and nothing the user hid comes back.
     */
    fun migrated(): RailLayout {
        val old = LegacyDeliveriesGroup
        if (old !in order && old !in hidden && old !in members) return this
        val shopping = RailGroup.Shopping.entryKey
        val keepDeliveries = shopping in hidden && old !in hidden
        val newOrder = if (shopping in order && !keepDeliveries) order - old
            else (if (old in order) order - shopping else order).map { if (it == old) shopping else it }
        var newHidden = hidden.map { if (it == old) DeliveriesChannel.key else it }
        if (keepDeliveries) newHidden = newHidden - shopping - DeliveriesChannel.key +
            (ShoppingTypes.map { "trk:${it.first}" } + MarketplaceChannel.key)
        return copy(order = newOrder.distinct(), members = members - old, hidden = newHidden.distinct())
    }
}

/** The key Deliveries had while it was a group of its own. */
internal const val LegacyDeliveriesGroup = "group:deliveries"

/** A remembered rail key as it is now: the old Deliveries group is the Deliveries member of Shopping. */
fun migrateRailKey(key: String): String = if (key == LegacyDeliveriesGroup) DeliveriesChannel.key else key

/** A remembered expanded group's key as it is now: the old Deliveries group lives in Shopping. */
fun migrateExpandedKey(key: String): String = if (key == LegacyDeliveriesGroup) RailGroup.Shopping.entryKey else key

/** The expanded groups as `hub.rail_expanded` keeps them (data-model.md "Preferences"): their keys, comma-separated. */
fun encodeRailExpanded(keys: Set<String>): String = keys.sorted().joinToString(",")

/** The expanded groups from `hub.rail_expanded`; none when it is absent. */
fun decodeRailExpanded(s: String?): Set<String> =
    s.orEmpty().split(',').map { it.trim() }.filter { it.isNotEmpty() }.map(::migrateExpandedKey).toSet()

private val RailLayoutJson = Json { ignoreUnknownKeys = true }

private fun move(keys: List<String>, from: Int, to: Int): List<String> {
    if (from !in keys.indices || to !in keys.indices) return keys
    return keys.toMutableList().apply { add(to, removeAt(from)) }
}

/** The new order of what is shown, then the saved keys not shown now (another profile's), in their order. */
private fun mergeOrder(saved: List<String>, shown: List<String>): List<String> = shown + saved.filter { it !in shown }

/**
 * [defaults] in the user's [saved] order. A key the user never placed (a network or label added
 * later) goes right after the key before it in the default order, or first when none is placed.
 */
fun applyOrder(defaults: List<String>, saved: List<String>): List<String> {
    val present = defaults.toSet()
    val out = saved.filter { it in present }.distinct().toMutableList()
    for ((i, k) in defaults.withIndex()) {
        if (k in out) continue
        val prev = defaults.subList(0, i).lastOrNull { it in out }
        out.add(if (prev == null) 0 else out.indexOf(prev) + 1, k)
    }
    return out
}

/** A top entry's layout key. */
val RailView.layoutKey: String get() = "view:${name.lowercase()}"

/** The rail's views, networks and labels in their display order. */
data class RailSections(
    val views: List<RailView>,
    val groups: List<RailGroupEntry>,
    val labels: List<RailChannel>,
    val networkRows: List<RailNetworkRow>,
) {
    fun showsChannel(key: String): Boolean = views.any { it.channel()?.key == key } ||
        labels.any { it.key == key } ||
        groups.any { group -> group.members.any { it.key == key } }
}

private fun railNetworkRows(groups: List<RailGroupEntry>, order: List<String>, editing: Boolean): List<RailNetworkRow> {
    val rows = buildList {
        for (group in groups) {
            if (group.grouped || editing) add(RailNetworkRow(group))
            if (!group.grouped) addAll(group.primary.map { RailNetworkRow(group, it) })
        }
    }
    val byKey = rows.associateBy { it.key }
    val byGroup = groups.associateBy { it.entry.key }
    val placed = order.toSet()
    // Old layouts place groups by their header. An ungrouped category inherits that position
    // until its individual members are moved.
    val rowOrder = order.flatMap { key ->
        val group = byGroup[key]
        if (group == null || group.grouped) listOf(key)
        else buildList {
            if (editing) add(key)
            addAll(group.primary.map { it.key }.filterNot { it in placed })
        }
    }
    return applyOrder(rows.map { it.key }, rowOrder).map(byKey::getValue)
}

/**
 * The rail's sections from what shows now (views.md "Channel rail"): [views] the top entries,
 * [channels] the groups' members (with any organizations and guilds after their account), [labels]
 * the labels, ordered by [layout]. Edit mode also shows hidden rows in their saved positions.
 */
fun railSections(
    views: List<RailView>, channels: List<RailChannel>, labels: List<RailChannel>, layout: RailLayout,
    editing: Boolean = false,
): RailSections {
    val allViews = RailView.entries.associateBy { it.layoutKey }
    val shownViews = applyOrder(allViews.keys.toList(), layout.order).map(allViews::getValue)
        .filter { editing || it in views && (!layout.isHidden(it.layoutKey) || it == RailView.Inbox) }
    val byGroup = channels.groupBy(::railGroupOf)
    val groupOrder = applyOrder(RailGroup.entries.filter { it in byGroup }.map { it.entryKey }, layout.order)
    val allGroups = groupOrder.mapNotNull { k ->
        val g = RailGroup.entries.first { it.entryKey == k }
        val all = byGroup[g].orEmpty()
        // Organizations, repositories and guilds stay right after the account they belong to.
        val children = mutableMapOf<String, MutableList<RailChannel>>()
        var parent: String? = null
        val primary = mutableListOf<RailChannel>()
        for (c in all) {
            if (c.repo == null && c.space == null) { primary += c; parent = c.key }
            else parent?.let { children.getOrPut(it) { mutableListOf() } += c }
        }
        val memberOrder = applyOrder(primary.map { it.key }, layout.members[k].orEmpty())
        val members = memberOrder.map { mk -> primary.first { it.key == mk } }
        if (members.isEmpty()) return@mapNotNull null
        val visible = members.filterNot { layout.isHidden(it.key) }
        val grouped = when (layout.groupingFor(g)) {
            RailGrouping.Automatic -> visible.size >= 2 || g == RailGroup.GitHub
            RailGrouping.Group -> true
            RailGrouping.Ungroup -> false
        }
        RailGroupEntry(g, railGroupEntry(g, visible), members.flatMap { listOf(it) + children[it.key].orEmpty() }, grouped)
    }
    val groups = if (editing) allGroups else allGroups.mapNotNull { group ->
        if (layout.isHidden(group.entry.key)) return@mapNotNull null
        val visible = group.primary.filterNot { layout.isHidden(it.key) }
        if (visible.isEmpty()) null else group.copy(members = visible.flatMap { listOf(it) + group.childrenOf(it) })
    }
    val orderedRows = railNetworkRows(allGroups, layout.order, editing)
    val shownByGroup = groups.associateBy { it.entry.key }
    val networkRows = orderedRows.mapNotNull { row ->
        val group = shownByGroup[row.group.entry.key] ?: return@mapNotNull null
        if (!editing && row.member?.let { layout.isHidden(it.key) } == true) null else row.copy(group = group)
    }
    val labelOrder = applyOrder(labels.map { it.key }, layout.order)
    val shownLabels = labelOrder.filter { editing || !layout.isHidden(it) }.map { k -> labels.first { it.key == k } }
    return RailSections(shownViews, groups, shownLabels, networkRows)
}

/**
 * The groups shown expanded (views.md "Channel rail"): those the user [expanded], and outside edit
 * mode the group of a selected member, which can't be folded away under its own selection.
 */
fun railExpandedKeys(expanded: Set<String>, selected: RailChannel?, groups: List<RailGroupEntry>, editing: Boolean = false): Set<String> {
    val withSelected = if (editing || selected == null) null
        else groups.firstOrNull { it.grouped && it.members.any { m -> m.key == selected.key } }?.entry?.key
    return groups.filter { it.grouped && (it.entry.key in expanded || it.entry.key == withSelected) }.map { it.entry.key }.toSet()
}

/** What a tap on a group's header does: the groups expanded after it, and the channel to pick (null: the selection stays). */
data class RailGroupTap(val expanded: Set<String>, val pick: RailChannel? = null)

/**
 * A tap on [group]'s header (views.md "Channel rail"): a folded group expands and filters to the whole
 * group; an expanded one folds, and a selected member of it gives way to the whole group, so the
 * filter never names a hidden tile. In edit mode the tap only expands or folds.
 */
fun tapRailGroup(group: RailGroupEntry, expanded: Set<String>, selected: RailChannel?, groups: List<RailGroupEntry>,
    editing: Boolean = false): RailGroupTap {
    val key = group.entry.key
    val memberSelected = selected != null && group.members.any { it.key == selected.key }
    return if (key in railExpandedKeys(expanded, selected, groups, editing))
        RailGroupTap(expanded - key, pick = if (!editing && memberSelected) group.entry else null)
    else RailGroupTap(expanded + key, pick = if (editing) null else group.entry)
}

/** The group entry a selected member returns to on Back; null for a group itself or anything else. */
fun railParent(selected: RailChannel?, groups: List<RailGroupEntry>): RailChannel? = selected?.let { s ->
    groups.firstOrNull { it.grouped && it.members.any { m -> m.key == s.key } }?.entry
}

/** A selected header follows its presentation, or gives way to its sole visible member or Inbox. */
internal fun railSelectedGroup(group: RailGroup, groups: List<RailGroupEntry>): RailChannel? =
    groups.firstOrNull { it.group == group }?.let { if (it.grouped) it.entry else it.primary.singleOrNull() }

/**
 * The rail's edit mode (views.md "Channel rail"). The Edit button toggles it, a long-press on a tile
 * enters it, Done and Back leave it. While editing, a group tap expands or folds it without filtering
 * (see [tapRailGroup]), and the rail shows hidden rows inline and its +.
 */
data class RailEdit(val editing: Boolean = false) {
    fun toggle(): RailEdit = if (editing) RailEdit() else RailEdit(editing = true)
    fun longPress(): RailEdit = if (editing) this else RailEdit(editing = true)

    /** Back leaves edit mode; null when Back is not for the rail. */
    fun back(): RailEdit? = if (editing) RailEdit() else null

    val showsAdd: Boolean get() = editing
}

/** A group's glyph. */
fun railGroupIcon(g: RailGroup): ImageVector = when (g) {
    RailGroup.Phone -> Glyphs.Phone
    RailGroup.Chats -> Glyphs.Chat
    RailGroup.Social -> Glyphs.Group
    RailGroup.Email -> Glyphs.Mail
    RailGroup.GitHub -> MenuGlyphs.Code
    RailGroup.Nearby -> Glyphs.Nearby
    RailGroup.Travel -> Glyphs.Plane
    RailGroup.Shopping -> Glyphs.Tag
}

/** A channel's own glyph where it is not a network's mark: groups, tracking types, organizations. */
fun railChannelIcon(c: RailChannel): ImageVector? = when {
    c.group != null -> railGroupIcon(c.group)
    DeliveriesType in c.trackingTypes -> Glyphs.Parcel
    MarketplaceType in c.trackingTypes -> null
    c.trackingTypes.any { it in shoppingTypeKeys } -> Glyphs.Tag
    "stays" in c.trackingTypes -> Glyphs.Place
    "trips" in c.trackingTypes -> MapGlyph
    "bookings" in c.trackingTypes -> Glyphs.Event
    c.trackingTypes.isNotEmpty() -> Glyphs.Plane
    c.repo != null -> if (c.repo.endsWith("/*")) Glyphs.Org else Glyphs.Repo
    else -> null
}
