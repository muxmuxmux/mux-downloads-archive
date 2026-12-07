package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.lerp
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.path
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.serialization.Serializable
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.builtins.serializer
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray
import kotlinx.serialization.json.add
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.launch
import kotlin.math.roundToInt

// The Graph page (graph.md "Graph page"): everyone linked, as one live picture.

@Serializable
data class GraphNetworkNode(
    val person: GraphPerson = GraphPerson(),
    val circle: Long = 0,
    val strength: Double = 0.0,
    val networks: List<String> = emptyList(),
    val tier: String = "",
    val starred: Boolean = false,
    val cadenceDays: Int = 0,
    val city: String = "",
    val country: String = "",
    val profiles: List<String> = emptyList(),
    @kotlinx.serialization.SerialName("steam_friend") val steamFriend: Boolean = false,
    @kotlinx.serialization.SerialName("account_ids") val accountIds: List<String> = emptyList(),
)

@Serializable
data class GraphNetworkAccount(val id: String = "", val network: String = "", val name: String = "")

@Serializable
data class GraphNetworkLink(val a: Long = 0, val b: Long = 0, val weight: Double = 0.0, val manual: Boolean = false, val archived: Boolean = false)

@Serializable
data class GraphNetworkCircle(
    val id: Long = 0, val name: String = "", val count: Int = 0,
    @kotlinx.serialization.SerialName("name_source") val nameSource: CircleNameSource? = null,
    @kotlinx.serialization.SerialName("group_route") val groupRoute: CircleGroupRoute? = null,
)

@Serializable
data class CircleNameSource(
    val kind: String = "",
    @kotlinx.serialization.SerialName("conversation_id") val conversationId: Long = 0,
    @kotlinx.serialization.SerialName("person_id") val personId: Long = 0,
)

@Serializable
data class CircleGroupRoute(val merged: Boolean = false, val profiles: List<String> = emptyList())

internal fun GraphNetworkCircle.canOpenNameGroup(scopes: Set<String>): Boolean =
    nameSource?.kind == "group" && nameSource.conversationId > 0 &&
        groupRoute?.profiles?.containsAll(scopes) == true

internal fun GraphNetworkCircle.namePerson(shown: List<GraphNetworkNode>, scopes: Set<String>): GraphPerson? {
    val source = nameSource?.takeIf { it.kind == "person" && it.personId > 0 } ?: return null
    return shown.firstOrNull {
        it.circle == id && it.person.id == source.personId && it.profiles.containsAll(scopes)
    }?.person
}

private suspend fun Api.circleGroupRoute(id: Long, title: String, scopes: Set<String>): CircleGroupRoute? =
    client.request("graph.circle_group", buildJsonObject {
        put("conversation_id", id)
        put("title", title)
        putJsonArray("profiles") { scopes.forEach { add(it) } }
    })

/** Actual circle names, excluding the synthetic group of people with no links. */
internal fun graphCircleNames(circles: List<GraphNetworkCircle>): Map<Long, String> =
    circles.filter { it.id > 0 && it.name.isNotBlank() }.associate { it.id to it.name }

/** The user, for Show me (graph.md "Show me"): the self person to draw and their links to the people sent (a is the user). */
@Serializable
data class GraphMe(val person: GraphPerson = GraphPerson(), val links: List<GraphNetworkLink> = emptyList())

@Serializable
data class GraphNetwork(val state: String = "off", val nodes: List<GraphNetworkNode> = emptyList(),
    val links: List<GraphNetworkLink> = emptyList(), val total: Int = 0, val circles: List<GraphNetworkCircle> = emptyList(),
    val me: GraphMe? = null, val accounts: List<GraphNetworkAccount> = emptyList())

suspend fun Api.graphNetwork(
    limit: Int = 0, unlinked: Boolean = false, profileId: String? = null, circleSize: Int = 0,
): GraphNetwork = client.request("graph.network", buildJsonObject {
    put("limit", limit)
    if (unlinked) put("unlinked", true)
    profileId?.let { put("profile_id", it) }
    if (circleSize != 0) put("circle_size", circleSize)
})

/**
 * The Graph page's data fetched ahead (graph.md "Graph page"): while the rail shows Graph, the
 * network is fetched in the background and the most connected people's pictures decoded, so the
 * page opens at once. Kept for 10 minutes, like the core's own copy.
 */
object GraphNetworkPrefetch {
    const val Pictures = 60
    private data class Entry(val api: Api, val profile: String, val net: GraphNetwork, val at: kotlin.time.TimeMark)
    private var entry: Entry? = null

    fun fresh(api: Api, profile: String): GraphNetwork? = entry?.takeIf {
        it.api === api && it.profile == profile && it.at.elapsedNow() < kotlin.time.Duration.parse("10m")
    }?.net

    fun put(api: Api, profile: String, net: GraphNetwork) {
        entry = Entry(api, profile, net, kotlin.time.TimeSource.Monotonic.markNow())
    }

    /** Drops the held network, when who is a person changed (people.md "Marking yourself"). */
    fun clear() { entry = null }

    /** Fetches the network unless a fresh one is held, then decodes the first pictures. */
    suspend fun warm(api: Api, profile: String) {
        val n = fresh(api, profile) ?: api.graphNetwork(profileId = profile).also { if (it.state == "on") put(api, profile, it) }
        if (n.state != "on") return
        for (node in n.nodes.sortedByDescending { it.strength }.take(Pictures)) {
            if (node.person.avatar.isNotBlank()) avatarBitmap(api, node.person.avatar, 96)
        }
    }
}

/**
 * The force graph's people and links for the (filtered) network, sizes by how connected each person
 * is. With [showMe] (graph.md "Show me"), the user is added as one You node, linked to the people
 * drawn by their links of at least [minStrength]; the people and their own links stay as they are.
 */
fun forceDataOf(net: GraphNetwork, showMe: Boolean = false, minStrength: Int = 0): Pair<List<ForceNode>, List<ForceLink>> {
    val maxS = net.nodes.maxOfOrNull { it.strength }?.coerceAtLeast(0.1) ?: 1.0
    val nodes = net.nodes.map { ForceNode(it.person.id, it.person.name, it.person.avatar, it.circle, (it.strength / maxS).toFloat()) }
    val links = net.links.map { ForceLink(it.a, it.b, it.weight.toFloat()) }
    val me = net.me?.takeIf { showMe } ?: return nodes to links
    val ids = nodes.mapTo(HashSet()) { it.id }
    // Every self person is this one node; a self person is never sent as a person, and never drawn as one.
    if (me.person.id in ids) return nodes to links
    val you = ForceNode(me.person.id, me.person.name, me.person.avatar, MeGroup, 1f, me = true)
    val mine = me.links.filter { it.b in ids && it.b != me.person.id && it.weight > 0 && it.weight >= minStrength }.distinctBy { it.b }
        .map { ForceLink(me.person.id, it.b, it.weight.toFloat()) }
    return (nodes + you) to (links + mine)
}

/** The You node's circle: its own, never a real circle's (whose IDs are person IDs or -1). */
const val MeGroup = Long.MIN_VALUE

internal fun shownComparisonPeople(selected: List<Long>, nodes: List<ForceNode>): List<Long> {
    val visible = nodes.asSequence().filterNot { it.me }.map { it.id }.toSet()
    return comparisonPeople(selected).filter { it in visible }
}

/** The Show me switch's key in the app's settings (graph.md "Show me"): "1" for on, off by default. */
const val ShowMePrefKey = "graph.me"

/** Show me when it was explicitly turned on. */
fun showMeOf(saved: String?): Boolean = saved == "1"

/** The rail's Graph: three linked dots. */
val NetworkGlyph: ImageVector = ImageVector.Builder("graph_network", 24.dp, 24.dp, 24f, 24f).apply {
    path(stroke = SolidColor(Color.Black), strokeLineWidth = 1.8f, strokeLineCap = StrokeCap.Round) {
        moveTo(7.6f, 8.2f); lineTo(10.6f, 15.4f)
        moveTo(8.6f, 6.6f); lineTo(15.6f, 7.4f)
        moveTo(17.6f, 9.4f); lineTo(13.6f, 15.6f)
    }
    path(fill = SolidColor(Color.Black)) {
        moveTo(9f, 6.5f); arcTo(2.5f, 2.5f, 0f, true, true, 4f, 6.5f); arcTo(2.5f, 2.5f, 0f, true, true, 9f, 6.5f); close()
        moveTo(20.5f, 7.5f); arcTo(2.5f, 2.5f, 0f, true, true, 15.5f, 7.5f); arcTo(2.5f, 2.5f, 0f, true, true, 20.5f, 7.5f); close()
        moveTo(14.5f, 17.5f); arcTo(2.5f, 2.5f, 0f, true, true, 9.5f, 17.5f); arcTo(2.5f, 2.5f, 0f, true, true, 14.5f, 17.5f); close()
    }
}.build()

/** The Graph page: everyone linked, live; search, filters, share and zoom. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun GraphNetworkScreen(api: Api, onBack: () -> Unit, onOpenProfile: (Long) -> Unit,
    onOpenNameGroup: (Long, String, Boolean) -> Unit, focusPerson: Long = 0, profileScope: String? = null,
    onCompare: ((List<Long>) -> Unit)? = null) {
    val active = LocalScreenActive.current
    val currentActive by rememberUpdatedState(active)
    val networkScope = profileScope ?: EverythingProfileId
    var net by remember(api, networkScope) { mutableStateOf(GraphNetworkPrefetch.fresh(api, networkScope)) }
    val initialPerson = focusPerson.takeIf { it > 0 }
    var pickedId by rememberSaveable { mutableStateOf(initialPerson) }
    var pickedCircleId by rememberSaveable(networkScope) { mutableStateOf<Long?>(null) }
    var comparing by rememberSaveable(networkScope) { mutableStateOf(false) }
    var compared by rememberSaveable(networkScope, stateSaver = jsonSaver(ListSerializer(Long.serializer()))) {
        mutableStateOf(emptyList<Long>())
    }
    fun closeCompare() {
        comparing = false
        compared = emptyList()
    }
    fun toggleCompare(id: Long) {
        if (id <= 0) return
        compared = if (id in compared) compared - id else compared + id
    }
    var focusedOnOpen by remember(focusPerson) { mutableStateOf(false) }
    var failed by remember(api, networkScope) { mutableStateOf(false) }
    var filters by rememberSaveable(networkScope, stateSaver = jsonSaver(NetworkFilters.serializer())) { mutableStateOf(NetworkFilters()) }
    var circleSize by rememberSaveable(networkScope) { mutableIntStateOf(0) }
    var appliedCircleSize by remember(api, networkScope) { mutableIntStateOf(0) }
    var circleRegroupVersion by remember(api, networkScope) { mutableIntStateOf(0) }
    var accountRailExpanded by rememberSaveable(networkScope) { mutableStateOf(false) }
    val panel = remember { FilterPanelState() }
    var searchOpen by rememberSaveable { mutableStateOf(false) }
    var searchText by rememberSaveable { mutableStateOf("") }
    var error by remember { mutableStateOf<String?>(null) }
    val controller = remember { ForceGraphController() }
    val scope = androidx.compose.runtime.rememberCoroutineScope()
    val shareState = remember { ShareState() }
    val shareLayer = androidx.compose.ui.graphics.rememberGraphicsLayer()
    // Fetch people with no links only when requested, once per network revision.
    var withUnlinked by remember(api, networkScope) { mutableStateOf<GraphNetwork?>(null) }
    var networkRevision by remember(api, networkScope) { mutableIntStateOf(0) }
    var requestedRevision by remember(api, networkScope) { mutableIntStateOf(if (net == null) 1 else 0) }
    var unlinkedRevision by remember(api, networkScope) { mutableIntStateOf(-1) }
    var unlinkedFailed by remember(api, networkScope) { mutableStateOf(false) }
    // The Advanced sliders' changes, kept in the global prefs.
    var overrides by remember { mutableStateOf(ForceOverrides()) }
    var overridesLoaded by remember { mutableStateOf(false) }
    // Show me (graph.md "Show me"): off by default, kept in the global prefs.
    var showMe by remember { mutableStateOf(false) }
    // The small-graph card (graph.md "Graph page"): its syncing line, Dismiss for this visit, and Add more sources.
    val accounts = rememberAccountsList(api)
    var growthDismissed by remember { mutableStateOf(false) }
    var sourcesOpen by remember { mutableStateOf(false) }
    LaunchedEffect(api, networkScope) {
        api.client.events.collect { evt ->
            evt.exchangedPreference(ShowMePrefKey)?.let { showMe = showMeOf(it) }
            when (evt.type()) {
                "people.changed", "graph.changed", "archive.current.changed", "discovery.changed", "profiles.changed", "person.avatars_changed",
                "account.changed", "account.removed" -> {
                    GraphNetworkPrefetch.clear()
                    requestedRevision++
                }
            }
        }
    }
    val filterWantsUnlinked = filters.wantsUnlinked
    LaunchedEffect(api, active, networkScope, requestedRevision, circleSize, filterWantsUnlinked) {
        val size = circleSize
        val revision = requestedRevision
        val regroup = size != appliedCircleSize
        if (!active || (!regroup && networkRevision == revision)) return@LaunchedEffect
        fun current() = currentActive && circleSize == size && requestedRevision == revision &&
            filters.wantsUnlinked == filterWantsUnlinked
        failed = false
        try {
            if (regroup) delay(180)
            val fresh = api.graphNetwork(profileId = networkScope, circleSize = size)
            ensureActive()
            if (!current()) return@LaunchedEffect
            val needUnlinked = filterWantsUnlinked || withUnlinked != null ||
                (initialPerson != null && pickedId == initialPerson && fresh.nodes.none { it.person.id == initialPerson })
            val expanded = if (regroup && needUnlinked && fresh.state == "on")
                api.graphNetwork(unlinked = true, profileId = networkScope, circleSize = size) else null
            ensureActive()
            if (!current()) return@LaunchedEffect
            if (fresh.state != "on") {
                GraphNetworkPrefetch.clear()
                GraphLayouts.clear(api)
            } else if (size == 0) GraphNetworkPrefetch.put(api, networkScope, fresh)
            Snapshot.withMutableSnapshot {
                if (regroup) {
                    val before = if (filterWantsUnlinked) withUnlinked ?: net else net
                    val after = if (filterWantsUnlinked) expanded ?: fresh else fresh
                    if (filters.circle?.let { !sameGraphCircle(before, after, it) } == true) filters = filters.copy(circle = null)
                    if (pickedCircleId?.let { !sameGraphCircle(before, after, it) } == true) pickedCircleId = null
                    withUnlinked = expanded
                    unlinkedRevision = if (expanded == null) -1 else revision
                    unlinkedFailed = false
                    appliedCircleSize = size
                    circleRegroupVersion++
                }
                net = fresh
                networkRevision = revision
            }
        } catch (e: Exception) {
            e.rethrowCancellation()
            if (current()) failed = true
        }
    }
    LaunchedEffect(Unit) {
        val prefs = runCatching { api.prefs(0) }.getOrNull().orEmpty()
        overrides = ForceOverrides.decode(prefs[ForceOverrides.PrefKey])
        showMe = showMeOf(prefs[ShowMePrefKey])
        overridesLoaded = true
    }
    LaunchedEffect(overrides) {
        if (!overridesLoaded) return@LaunchedEffect
        kotlinx.coroutines.delay(500)
        try { api.setPref(0, ForceOverrides.PrefKey, overrides.encode()) } catch (e: Exception) { e.rethrowCancellation() }
    }
    val wantFocusFallback = initialPerson != null && pickedId == initialPerson && net?.nodes?.none { it.person.id == initialPerson } == true
    val wantUnlinked = filters.wantsUnlinked || wantFocusFallback
    LaunchedEffect(api, active, networkScope, wantUnlinked, networkRevision, appliedCircleSize, net?.state) {
        val revision = networkRevision
        val size = appliedCircleSize
        fun current() = currentActive && size == appliedCircleSize && revision == networkRevision
        if (current() && wantUnlinked && net?.state == "on" && unlinkedRevision != revision) {
            unlinkedFailed = false
            try {
                val expanded = api.graphNetwork(unlinked = true, profileId = networkScope, circleSize = size)
                ensureActive()
                if (current()) {
                    withUnlinked = expanded
                    unlinkedRevision = revision
                }
            } catch (e: Exception) {
                e.rethrowCancellation()
                if (current()) unlinkedFailed = true
            }
        }
    }
    PlatformBackHandler(enabled = active && comparing && !panel.open && !searchOpen) { closeCompare() }
    PlatformBackHandler(enabled = active && panel.open && !searchOpen) { panel.close() }
    PlatformBackHandler(enabled = active && searchOpen) { searchOpen = false; searchText = "" }
    Scaffold(topBar = {
        TopAppBar(title = { Text(if (comparing) "Select people" else "Graph") },
            navigationIcon = { IconButton(onClick = { if (comparing) closeCompare() else onBack() }) {
                Icon(Glyphs.Back, contentDescription = if (comparing) "Cancel selection" else "Back", modifier = Modifier.size(22.dp))
            } },
            actions = {
                if (onCompare != null && !comparing && net?.state == "on" && !shareState.framing) {
                    TextButton(onClick = {
                        comparing = true
                        compared = listOfNotNull(pickedId).filter { id -> net?.me?.person?.id != id }
                        pickedId = null
                        pickedCircleId = null
                    }) { Text("Select") }
                }
            })
    }) { padding ->
        BoxWithConstraints(Modifier.padding(padding).fillMaxSize()) {
            val n = if (filters.wantsUnlinked && net?.state == "on") withUnlinked ?: net else net
            when {
                n == null -> Text(if (failed) "Couldn't load the graph." else "Loading…", modifier = Modifier.padding(16.dp))
                n.state != "on" -> Text("Graph is off.", modifier = Modifier.padding(16.dp))
                !overridesLoaded -> Text("Loading…", modifier = Modifier.padding(16.dp))
                else -> {
                    val minimum = filters.minStrength ?: 0
                    val originalPick = initialPerson.takeIf { it == pickedId && filters.account == null }
                    val all = if (wantFocusFallback) withUnlinked ?: n else n
                    val shown = remember(n, all, filters, originalPick) {
                        withFocusedGraphPerson(applyNetworkFilters(n, filters), all, originalPick, minimum, filters.maxPeople)
                    }
                    val (nodes, links) = remember(shown, showMe, minimum) { forceDataOf(shown, showMe, minimum) }
                    val auto = remember(nodes.size) { ForceParams.forNetwork(nodes.size) }
                    val circleNames = remember(shown.circles) { graphCircleNames(shown.circles) }
                    val picked = nodes.firstOrNull { it.id == pickedId }
                    val circleId = pickedCircleId
                    val circleName = circleId?.let(circleNames::get)
                    val circlePeople = remember(nodes, circleId, circleName) {
                        shownCirclePeople(nodes, circleId.takeIf { circleName != null })
                    }
                    val circleMembers = remember(circlePeople) { circlePeople.mapTo(HashSet()) { it.id } }
                    val circleSelected = circlePeople.isNotEmpty()
                    val compareIds = remember(nodes, compared) { shownComparisonPeople(compared, nodes) }
                    val compareOutlines = remember(compareIds) { compareIds.toSet() }
                    if (circleId != null && !circleSelected) LaunchedEffect(circleId) {
                        if (pickedCircleId == circleId) pickedCircleId = null
                    }
                    var warningDismissed by remember(filters, shown.total, shown.nodes.size) { mutableStateOf(false) }
                    // As the user types, only the people whose name matches stay prominent.
                    val matches = remember(shown, searchOpen, searchText) { if (searchOpen) searchHighlight(shown.nodes, searchText) else null }
                    ShareFrame(shareState, shareLayer, Modifier.fillMaxSize()) {
                        ForceGraphView(api, nodes, links, Modifier.fillMaxSize(), highlightId = picked?.id, controller = controller,
                            spacing = overrides.effectiveSpacing, hideNames = shareState.namesHidden, matchIds = matches, overrides = overrides,
                            circleNames = circleNames, auto = auto, highlightCircle = circleMembers, layoutProfile = networkScope, regroupVersion = circleRegroupVersion,
                            outlinedPeople = if (comparing) compareOutlines else emptySet(),
                            onCircleTap = if (shareState.framing) null else { id ->
                                if (comparing) {
                                    compared = comparisonPeople(compareIds + shownCirclePeople(nodes, id).map { it.id })
                                } else {
                                    pickedId = null
                                    pickedCircleId = id
                                    searchOpen = false
                                    searchText = ""
                                }
                            },
                            onBackground = { pickedId = null; pickedCircleId = null },
                            onReady = {
                                if (!focusedOnOpen && picked?.id == initialPerson && initialPerson != null) {
                                    focusedOnOpen = true
                                    controller.focus(initialPerson)
                                }
                            }) {
                            if (comparing) {
                                if (!it.me) toggleCompare(it.id)
                            } else {
                                pickedCircleId = null
                                pickedId = it.id
                            }
                        }
                    }
                    if (searchOpen && !shareState.framing) {
                        Column(Modifier.align(Alignment.TopCenter).fillMaxWidth().padding(8.dp)
                            .background(MaterialTheme.colorScheme.surface, RoundedCornerShape(12.dp)).padding(4.dp)) {
                            SharedSearchField(searchText, { searchText = it }, "Find a person", focus = rememberFocusOnShow(),
                                onExit = { searchOpen = false; searchText = "" })
                            for (hit in searchNetwork(shown.nodes, searchText)) {
                                Row(Modifier.fillMaxWidth().clickable {
                                    if (comparing) toggleCompare(hit.person.id) else {
                                        pickedCircleId = null
                                        pickedId = hit.person.id
                                        controller.focus(hit.person.id)
                                        searchOpen = false
                                        searchText = ""
                                    }
                                }.padding(horizontal = 12.dp, vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                                    Avatar(hit.person.name, "", hit.person.avatar, api, size = 28)
                                    Spacer(Modifier.width(8.dp))
                                    Text(hit.person.name, Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis)
                                    if (comparing && hit.person.id in compareOutlines) {
                                        Icon(Glyphs.Check, "Selected", modifier = Modifier.size(18.dp))
                                    }
                                }
                            }
                        }
                    }
                    val density = androidx.compose.ui.platform.LocalDensity.current
                    // The floating controls and the card stay clear of the filter panel.
                    val clearBottom = with(density) { panel.insetBottomPx.toDp() }
                    val clearEnd = with(density) { panel.insetEndPx.toDp() }
                    controller.insetBottom = panel.insetBottomPx
                    controller.insetEnd = panel.insetEndPx
                    val waitingForUnlinked = filters.wantsUnlinked && withUnlinked == null
                    val showWarning = !searchOpen && !waitingForUnlinked && shown.total > shown.nodes.size && !warningDismissed
                    val growth = graphGrowthCard(nodes.count { !it.me }, filters.wantsUnlinked, showMe, canShowMe = n.me != null,
                        hidden = growthDismissed || searchOpen || shareState.framing || waitingForUnlinked || picked != null ||
                            circleSelected || comparing, accounts = accounts)
                    fun setShowMe(on: Boolean) {
                        showMe = on
                        scope.launch { try { api.setPref(0, ShowMePrefKey, if (on) "1" else "0") } catch (e: Exception) { e.rethrowCancellation() } }
                    }
                    val growthView: @Composable (Modifier) -> Unit = { modifier ->
                        if (growth != null) GraphGrowthCardView(growth, modifier,
                            onShowUnlinked = { filters = filters.copy(minStrength = 0) }, onShowMe = { setShowMe(true) },
                            onAddSources = { sourcesOpen = true }, onDismiss = { growthDismissed = true })
                    }
                    val bottomGrowth = growth != null && !growth.centred
                    val showBottomCards = !shareState.framing && (showWarning || bottomGrowth || picked != null || circleSelected || comparing)
                    val avoidBottomCards = picked != null || circleSelected || comparing || (showWarning && maxWidth - clearEnd < 328.dp)
                    var bottomCardsHeight by remember(showBottomCards) { mutableIntStateOf(0) }
                    val accountGraph = withUnlinked ?: n
                    val accountChoices = remember(accountGraph) { graphAccountChoices(accountGraph) }
                    val pickedAccount = filters.account
                    if (pickedAccount != null && withUnlinked != null && unlinkedRevision == networkRevision &&
                        accountChoices.none { it.id == pickedAccount }) {
                        LaunchedEffect(pickedAccount) { filters = filters.copy(account = null) }
                    }
                    if (!searchOpen && !shareState.framing && accountChoices.isNotEmpty() &&
                        (!avoidBottomCards || bottomCardsHeight > 0)) {
                        val cardsClearance = if (avoidBottomCards) with(density) { bottomCardsHeight.toDp() } + 8.dp else 0.dp
                        BoxWithConstraints(Modifier.align(Alignment.BottomStart).fillMaxHeight()
                            .padding(start = 12.dp, bottom = clearBottom + cardsClearance + 12.dp,
                                top = if (waitingForUnlinked || nodes.isEmpty()) 72.dp else 12.dp)
                            .width(48.dp)) {
                            if (maxHeight >= 48.dp) key(accountChoices.first().id) {
                                PlatformBackHandler(enabled = active && !panel.open && accountRailExpanded &&
                                    maxHeight >= GraphAccountRailMinimumExpandedHeight) { accountRailExpanded = false }
                                GraphAccountRail(accountChoices, filters.account, accountRailExpanded, maxHeight,
                                    Modifier.align(Alignment.BottomStart), onExpand = { accountRailExpanded = it }) { id ->
                                    filters = filters.copy(account = exclusiveChoice(filters.account, id))
                                    pickedId = null
                                    pickedCircleId = null
                                }
                            }
                        }
                    }
                    if (!searchOpen && !shareState.framing) {
                        when {
                            waitingForUnlinked -> Text(
                                if (unlinkedFailed) "Couldn't load people with no links." else "Loading people with no links…",
                                modifier = Modifier.align(Alignment.TopStart).padding(end = clearEnd).padding(16.dp))
                            nodes.isEmpty() && !(n.nodes.isEmpty() && growth != null) -> Text(
                                if (n.nodes.isEmpty()) "No connections yet: people appear here once they share groups, emails or meetings."
                                else "No people match these filters.",
                                modifier = Modifier.align(Alignment.TopStart).padding(end = clearEnd).padding(16.dp))
                        }
                    }
                    if (growth != null && growth.centred) growthView(Modifier.align(Alignment.Center).padding(end = clearEnd).padding(24.dp))
                    if (!shareState.framing) Column(Modifier.align(Alignment.BottomEnd).padding(end = clearEnd, bottom = clearBottom).padding(12.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        MapControlButton("Find a person", enabled = true, onClick = { searchOpen = true }) { Icon(Glyphs.Search, null, Modifier.size(22.dp)) }
                        MapControlButton(if (filters.narrowing) "Filters (on)" else "Filters", enabled = true, onClick = { panel.toggle() }) {
                            Icon(FilterGlyph, null, Modifier.size(22.dp),
                                tint = if (filters.narrowing) MaterialTheme.colorScheme.primary else androidx.compose.material3.LocalContentColor.current)
                        }
                        if (!comparing) MapControlButton("Share", enabled = true, onClick = { searchOpen = false; searchText = ""; shareState.start() }) { Icon(MenuGlyphs.Share, null, Modifier.size(22.dp)) }
                        MapControlButton("Zoom in", enabled = controller.canZoomIn, onClick = { controller.zoom(true) }) { Text("+", fontSize = 22.sp) }
                        MapControlButton("Zoom out", enabled = controller.canZoomOut, onClick = { controller.zoom(false) }) { Text("−", fontSize = 22.sp) }
                    }
                    if (showBottomCards) Column(
                        Modifier.align(Alignment.BottomCenter).fillMaxWidth()
                            .padding(end = clearEnd, bottom = clearBottom + 12.dp)
                            .onSizeChanged { bottomCardsHeight = it.height },
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        if (showWarning) BoxWithConstraints(Modifier.fillMaxWidth()) {
                            // Reserve room for the zoom controls on both edges when the viewport fits it.
                            val start = if (maxWidth >= 328.dp) 72.dp else 12.dp
                            GraphLimitWarning(
                                shown = shown.nodes.size, eligible = shown.total,
                                modifier = Modifier.align(Alignment.Center).padding(start = start, end = 72.dp),
                                onDismiss = { warningDismissed = true },
                                onShowAll = { filters = filters.copy(maxPeople = Int.MAX_VALUE) },
                            )
                        }
                        if (bottomGrowth) BoxWithConstraints(Modifier.fillMaxWidth()) {
                            val start = if (maxWidth >= 328.dp) 72.dp else 12.dp
                            growthView(Modifier.align(Alignment.Center).padding(start = start, end = 72.dp))
                        }
                        if (comparing) {
                            Row(Modifier.fillMaxWidth().padding(start = 12.dp, end = 72.dp)
                                .background(MaterialTheme.colorScheme.surface, RoundedCornerShape(16.dp)).padding(start = 12.dp, end = 4.dp),
                                verticalAlignment = Alignment.CenterVertically) {
                                Text("${compareIds.size} selected", Modifier.weight(1f), style = MaterialTheme.typography.titleSmall)
                                TextButton(enabled = compareIds.size >= 2, onClick = { onCompare?.invoke(compareIds) }) { Text("Compare") }
                            }
                        }
                        if (picked != null || circleSelected) {
                            val linked = remember(picked, links) {
                                picked?.let { person -> links.count { it.a == person.id || it.b == person.id } } ?: 0
                            }
                            Column(Modifier.fillMaxWidth().padding(start = 12.dp, end = 72.dp)
                                .background(MaterialTheme.colorScheme.surface, RoundedCornerShape(16.dp)).padding(12.dp)) {
                                Row(verticalAlignment = Alignment.CenterVertically) {
                                    if (picked != null) Avatar(picked.name, "", picked.avatar, api, size = 40)
                                    else Box(Modifier.size(40.dp), contentAlignment = Alignment.Center) {
                                        Box(Modifier.size(20.dp).background(forceGroupColour(requireNotNull(circleId)), CircleShape))
                                    }
                                    Spacer(Modifier.width(10.dp))
                                    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                        val title = when {
                                            picked == null -> circleName.orEmpty()
                                            picked.me -> "You"
                                            else -> picked.name
                                        }
                                        val detail = when {
                                            picked != null -> if (linked == 1) "1 connection here" else "$linked connections here"
                                            circleMembers.size == 1 -> "1 person shown"
                                            else -> "${circleMembers.size} people shown"
                                        }
                                        Text(title, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                        Text(detail, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                                        if (picked != null && shown.links.any { it.manual && (it.a == picked.id || it.b == picked.id) }) {
                                            ConnectionSourceBadge("Added by you")
                                        }
                                    }
                                    if (picked != null && picked.id > 0) TextButton(onClick = { onOpenProfile(picked.id) }) { Text("Open profile") }
                                    IconButton(onClick = { pickedId = null; pickedCircleId = null }) {
                                        Icon(Glyphs.Close, contentDescription = "Close selection", modifier = Modifier.size(20.dp))
                                    }
                                }
                                if (circleSelected) key(circleId) {
                                    val circle = shown.circles.firstOrNull { it.id == circleId }
                                    val scopes = setOfNotNull(profileScope, filters.profile)
                                    if (circle != null) {
                                        var openingGroup by remember(circleId) { mutableStateOf(false) }
                                        val source = circle.nameSource
                                        val person = circle.namePerson(shown.nodes, scopes)
                                        val reason = when (source?.kind) {
                                            "group" -> "Named after the group chat with the most members in this circle."
                                            "employer" -> "Named after the most common employer."
                                            "city" -> "Named after the most common city."
                                            "person" -> person?.let { "Named after ${it.name}, a circle member." }
                                                ?: "Named after a circle member."
                                            else -> null
                                        }
                                        val openGroup: (() -> Unit)? = if (source != null && !openingGroup && circle.canOpenNameGroup(scopes)) {
                                            {
                                                openingGroup = true
                                                scope.launch {
                                                    try {
                                                        val route = api.circleGroupRoute(source.conversationId, circle.name, scopes)
                                                        if (!currentActive || pickedCircleId != circle.id ||
                                                            setOfNotNull(profileScope, filters.profile) != scopes) return@launch
                                                        if (route == null) error = "This group chat is no longer available here."
                                                        else onOpenNameGroup(source.conversationId, circle.name, route.merged)
                                                    } catch (e: Exception) {
                                                        e.rethrowCancellation()
                                                        error = "Couldn't open the group chat."
                                                    } finally {
                                                        openingGroup = false
                                                    }
                                                }
                                            }
                                        } else null
                                        CircleNameReason(reason, openGroup, person?.takeIf { !it.archived && it.id > 0 }?.let { { onOpenProfile(it.id) } })
                                    }
                                    CirclePeopleRow(api, circlePeople, onOpenProfile)
                                    if (onCompare != null && comparisonPeople(circlePeople.map { it.id }).size >= 2) TextButton(onClick = {
                                        onCompare(comparisonPeople(circlePeople.map { it.id }))
                                    }) { Text("Compare circle") }
                                }
                            }
                        }
                    }
                    if (panel.open && !shareState.framing) NetworkFilterPanel(n, filters, panel, onChange = { filters = it },
                        circleSize = circleSize, appliedCircleSize = appliedCircleSize, circleSizeFailed = failed,
                        onCircleSize = { circleSize = it }, onRetryCircleSize = { requestedRevision++ },
                        onReset = { filters = NetworkFilters(); circleSize = 0 },
                        auto = auto, overrides = overrides, onOverrides = { overrides = it },
                        showMe = showMe, onShowMe = ::setShowMe)
                    ShareFraming(shareState, shareLayer, "mux graph", onError = { error = it })
                }
            }
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.align(Alignment.TopCenter).padding(48.dp)) }
        }
    }
    if (sourcesOpen) AddSourcesSheet(accounts, onDismiss = { sourcesOpen = false })
}

/** The Graph's inline cap warning. Its buttons leave the graph interactive around the card. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun CircleNameReason(reason: String?, openGroup: (() -> Unit)?, openPerson: (() -> Unit)?) {
    if (reason != null) Text(reason, modifier = Modifier.padding(top = 4.dp, bottom = 4.dp),
        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
    if (openGroup != null) TextButton(onClick = openGroup) { Text("Open group chat") }
    if (openPerson != null) TextButton(onClick = openPerson) { Text("Open profile") }
}

@Composable
private fun CirclePeopleRow(api: Api, people: List<ForceNode>, onOpenProfile: (Long) -> Unit) {
    LazyRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        items(people, key = { it.id }) { person ->
            Column(Modifier.width(64.dp).then(if (person.id > 0) Modifier.clickable(role = Role.Button, onClickLabel = "Open profile") {
                onOpenProfile(person.id)
            } else Modifier).padding(vertical = 4.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                Box(Modifier.clearAndSetSemantics {}) {
                    Avatar(person.name, "", person.avatar, api, size = 40)
                }
                Text(nodeLabel(person), modifier = Modifier.clearAndSetSemantics { contentDescription = person.name }, maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.labelSmall)
            }
        }
    }
}

@Composable
private fun GraphLimitWarning(shown: Int, eligible: Int, modifier: Modifier, onDismiss: () -> Unit, onShowAll: () -> Unit) {
    val colors = MaterialTheme.colorScheme
    val amber = Color(liveColor(LiveTone.Delay))
    val dark = colors.surface.luminance() < 0.5f
    val background = lerp(colors.surface, amber, if (dark) 0.24f else 0.13f)
    val icon = lerp(amber, colors.onSurface, if (dark) 0.55f else 0.35f)
    val buttonColors = ButtonDefaults.textButtonColors(contentColor = colors.onSurface)
    Column(modifier.widthIn(max = 280.dp).background(background, RoundedCornerShape(12.dp))
        .padding(horizontal = 12.dp, vertical = 4.dp).semantics { liveRegion = LiveRegionMode.Polite }) {
        Row(Modifier.padding(top = 6.dp), horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically) {
            Icon(MenuGlyphs.Warning, contentDescription = null, tint = icon, modifier = Modifier.size(16.dp))
            Text("Showing $shown of $eligible eligible people", color = colors.onSurface,
                style = MaterialTheme.typography.bodySmall)
        }
        FlowRow(Modifier.align(Alignment.End), horizontalArrangement = Arrangement.End) {
            TextButton(onClick = onDismiss, colors = buttonColors) { Text("Dismiss") }
            TextButton(onClick = onShowAll, colors = buttonColors) { Text("Show all") }
        }
    }
}

/** The Graph page's small-graph card (graph.md "Graph page"): why it is small and what grows it. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun GraphGrowthCardView(
    card: GraphGrowthCard, modifier: Modifier, onShowUnlinked: () -> Unit, onShowMe: () -> Unit,
    onAddSources: () -> Unit, onDismiss: () -> Unit,
) {
    Column(modifier.widthIn(max = 320.dp).background(MaterialTheme.colorScheme.surface, RoundedCornerShape(12.dp))
        .padding(horizontal = 12.dp, vertical = 4.dp).semantics { liveRegion = LiveRegionMode.Polite }) {
        Text(GraphGrowthText, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 8.dp))
        card.syncing?.let {
            Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(top = 4.dp))
        }
        FlowRow(Modifier.align(Alignment.End), horizontalArrangement = Arrangement.End) {
            if (card.showUnlinked) TextButton(onClick = onShowUnlinked) { Text("Show people with no links") }
            if (card.showMe) TextButton(onClick = onShowMe) { Text("Show me") }
            TextButton(onClick = onAddSources) { Text("Add more sources") }
            TextButton(onClick = onDismiss) { Text("Dismiss") }
        }
    }
}

/**
 * The Graph page's filter panel (graph.md "The filter panel"): not modal, docked at the bottom on a
 * phone (at most 40% of the height) or at the side on a wide window, scrolling inside itself; the
 * picture stays live and interactive beside it.
 */
@Composable
private fun androidx.compose.foundation.layout.BoxScope.NetworkFilterPanel(
    net: GraphNetwork, f: NetworkFilters, panel: FilterPanelState, onChange: (NetworkFilters) -> Unit,
    circleSize: Int, appliedCircleSize: Int, circleSizeFailed: Boolean, onCircleSize: (Int) -> Unit,
    onRetryCircleSize: () -> Unit, onReset: () -> Unit, auto: ForceParams, overrides: ForceOverrides,
    onOverrides: (ForceOverrides) -> Unit, showMe: Boolean, onShowMe: (Boolean) -> Unit,
) {
    var advancedOpen by remember { mutableStateOf(false) }
    val choices = remember(net) { filterChoices(net) }
    val profiles = LocalProfiles.current?.profiles.orEmpty()
    androidx.compose.foundation.layout.BoxWithConstraints(Modifier.matchParentSize()) {
        val place = filterPanelPlace(maxWidth.value, maxHeight.value)
        val shape = when (place) {
            is FilterPanelPlace.Bottom -> RoundedCornerShape(topStart = 16.dp, topEnd = 16.dp)
            is FilterPanelPlace.Side -> RoundedCornerShape(topStart = 16.dp, bottomStart = 16.dp)
        }
        val box = when (place) {
            is FilterPanelPlace.Bottom -> Modifier.align(Alignment.BottomCenter).fillMaxWidth()
                .heightIn(max = place.maxHeightDp.dp)
            is FilterPanelPlace.Side -> Modifier.align(Alignment.CenterEnd).width(place.widthDp.dp).fillMaxHeight()
        }
        androidx.compose.material3.Surface(box.onSizeChanged { panel.measured(place, it.width.toFloat(), it.height.toFloat()) },
            shape = shape, tonalElevation = 3.dp, shadowElevation = 8.dp) {
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 16.dp, vertical = 4.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text("Filters", style = MaterialTheme.typography.titleMedium, modifier = Modifier.weight(1f))
                TextButton(enabled = f.narrowing || circleSize != 0 || appliedCircleSize != 0, onClick = onReset) { Text("Reset") }
                IconButton(onClick = { panel.close() }) { Icon(Glyphs.Close, contentDescription = "Close filters", modifier = Modifier.size(20.dp)) }
            }
            Text("Colours are circles: groups found from how people are linked, not networks.",
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            // Each group picks one choice at most; tapping the chosen chip again shows everyone.
            Text("Circles", style = MaterialTheme.typography.labelLarge)
            CircleSizeControl(circleSize, appliedCircleSize, circleSizeFailed, onCircleSize, onRetryCircleSize)
            ChipRow {
                for (c in net.circles.sortedByDescending { it.count }) {
                    androidx.compose.material3.FilterChip(selected = f.circle == c.id, onClick = { onChange(f.copy(circle = exclusiveChoice(f.circle, c.id))) },
                        leadingIcon = { Box(Modifier.size(10.dp).background(forceGroupColour(c.id), androidx.compose.foundation.shape.CircleShape)) },
                        label = { Text("${c.name} ${c.count}", maxLines = 1, overflow = TextOverflow.Ellipsis) })
                }
            }
            if (choices.networks.isNotEmpty()) {
                Text("Networks", style = MaterialTheme.typography.labelLarge)
                ChipRow {
                    for ((nw, count) in choices.networks) {
                        androidx.compose.material3.FilterChip(selected = f.network == nw, onClick = { onChange(f.copy(network = exclusiveChoice(f.network, nw))) },
                            leadingIcon = { NetworkIcon(nw, 16) }, label = { Text("${networkLabel(nw)} $count") })
                    }
                }
            }
            if (profiles.size > 1) {
                Text("Profile", style = MaterialTheme.typography.labelLarge)
                ChipRow {
                    for (p in profiles) {
                        androidx.compose.material3.FilterChip(selected = f.profile == p.id, onClick = { onChange(f.copy(profile = exclusiveChoice(f.profile, p.id))) },
                            label = { Text(p.name) })
                    }
                }
            }
            if (choices.places.isNotEmpty()) {
                Text("Place", style = MaterialTheme.typography.labelLarge)
                ChipRow {
                    for ((key, label) in choices.places.take(60)) {
                        androidx.compose.material3.FilterChip(selected = f.place == key, onClick = { onChange(f.copy(place = exclusiveChoice(f.place, key))) },
                            label = { Text(label) })
                    }
                }
            }
            val total = maxPeopleCap(net.nodes.size)
            val most = minOf(f.maxPeople, total)
            Text("Max people: $most" + if (most >= total) " (everyone)" else "", style = MaterialTheme.typography.labelLarge)
            androidx.compose.material3.Slider(value = most.toFloat(), valueRange = 1f..maxOf(2, total).toFloat(),
                onValueChange = { v -> onChange(f.copy(maxPeople = v.toInt().coerceIn(1, total))) })
            val strength = f.minStrength
            val step = strengthStep(strength)
            val lastStep = maxOf(minStrengthCap(net) + 1, step)
            val label = when (strength) {
                0 -> "Show people with no links"
                null -> "Any positive link"
                else -> strength.toString()
            }
            Text("Minimum link strength: $label", style = MaterialTheme.typography.labelLarge)
            androidx.compose.material3.Slider(value = step.toFloat(), valueRange = 0f..lastStep.toFloat(),
                steps = lastStep - 1, onValueChange = { onChange(f.copy(minStrength = minStrengthAt(kotlin.math.round(it).toInt()))) })
            // The experimental playground over the automatic sizes and forces, folded by default.
            Row(Modifier.fillMaxWidth().clickable { advancedOpen = !advancedOpen }.padding(vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically) {
                Text("Advanced (experimental)", style = MaterialTheme.typography.titleSmall, modifier = Modifier.weight(1f))
                Text(if (advancedOpen) "Hide" else "Show", style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary)
            }
            if (advancedOpen) {
                // Show me (graph.md "Show me"): the user as one You node, off by default.
                Row(Modifier.fillMaxWidth().clickable(enabled = net.me != null) { onShowMe(!showMe) }, verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        Text("Show me", style = MaterialTheme.typography.labelLarge)
                        Text("You, linked to the people you know directly.", style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    androidx.compose.material3.Switch(checked = showMe, enabled = net.me != null, onCheckedChange = onShowMe)
                }
                AdvancedForceSliders(auto, overrides, onOverrides)
            }
            Spacer(Modifier.height(12.dp))
        }
        }
    }
}

private const val CircleSizeLimit = 20

@Composable
private fun CircleSizeControl(size: Int, appliedSize: Int, failed: Boolean, change: (Int) -> Unit, retry: () -> Unit) {
    val label = when {
        size < 0 -> "Smaller ${-size} of $CircleSizeLimit"
        size > 0 -> "Larger $size of $CircleSizeLimit"
        else -> "Balanced"
    }
    Text("Circle size · $label", style = MaterialTheme.typography.labelLarge)
    Text("Member counts follow the connections.", style = MaterialTheme.typography.bodySmall,
        color = MaterialTheme.colorScheme.onSurfaceVariant)
    androidx.compose.material3.Slider(value = size.toFloat(), valueRange = -CircleSizeLimit.toFloat()..CircleSizeLimit.toFloat(),
        onValueChange = { change(it.roundToInt()) },
        modifier = Modifier.fillMaxWidth().semantics {
            contentDescription = "Circle size"
            stateDescription = label
        })
    if (size != appliedSize) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(if (failed) "Couldn’t update circles" else "Updating circles…",
                color = MaterialTheme.colorScheme.onSurfaceVariant, style = MaterialTheme.typography.bodySmall,
                modifier = Modifier.weight(1f).semantics { liveRegion = LiveRegionMode.Polite })
            if (failed) TextButton(onClick = retry) { Text("Retry") }
        }
    }
}

/**
 * One group of filter chips as a single row that scrolls sideways (graph.md "Graph page"), fading
 * out at an edge its chips go past.
 */
@Composable
fun ChipRow(content: @Composable androidx.compose.foundation.layout.RowScope.() -> Unit) {
    val scroll = rememberScrollState()
    val fade = chipRowFade(scroll.value, scroll.maxValue)
    Row(Modifier.fillMaxWidth()
        .graphicsLayer { compositingStrategy = androidx.compose.ui.graphics.CompositingStrategy.Offscreen }
        .drawWithContent {
            drawContent()
            val edge = 32.dp.toPx().coerceAtMost(size.width / 3)
            if (fade.start || fade.end) {
                val a = edge / size.width
                drawRect(androidx.compose.ui.graphics.Brush.horizontalGradient(
                    0f to (if (fade.start) Color.Transparent else Color.Black), a to Color.Black,
                    1f - a to Color.Black, 1f to (if (fade.end) Color.Transparent else Color.Black)),
                    blendMode = androidx.compose.ui.graphics.BlendMode.DstIn)
            }
        }
        .horizontalScroll(scroll), horizontalArrangement = Arrangement.spacedBy(6.dp), content = content)
}

/** A field's focus that is taken, with the keyboard, as soon as the field shows (graph.md: search opens ready to type). */
@Composable
fun rememberFocusOnShow(): androidx.compose.ui.focus.FocusRequester {
    val focus = remember { androidx.compose.ui.focus.FocusRequester() }
    val keyboard = androidx.compose.ui.platform.LocalSoftwareKeyboardController.current
    LaunchedEffect(Unit) {
        // After the field is placed, so the request finds it.
        androidx.compose.runtime.withFrameNanos { }
        try { focus.requestFocus() } catch (e: Exception) { e.rethrowCancellation() }
        keyboard?.show()
    }
    return focus
}

/** Filters: three sliders. */
val FilterGlyph: ImageVector = ImageVector.Builder("graph_filter", 24.dp, 24.dp, 24f, 24f).apply {
    path(stroke = SolidColor(Color.Black), strokeLineWidth = 1.8f, strokeLineCap = StrokeCap.Round) {
        moveTo(4f, 7f); lineTo(20f, 7f)
        moveTo(4f, 12f); lineTo(20f, 12f)
        moveTo(4f, 17f); lineTo(20f, 17f)
    }
    path(fill = SolidColor(Color.Black)) {
        moveTo(10f, 7f); arcTo(2.2f, 2.2f, 0f, true, true, 5.6f, 7f); arcTo(2.2f, 2.2f, 0f, true, true, 10f, 7f); close()
        moveTo(18.4f, 12f); arcTo(2.2f, 2.2f, 0f, true, true, 14f, 12f); arcTo(2.2f, 2.2f, 0f, true, true, 18.4f, 12f); close()
        moveTo(13f, 17f); arcTo(2.2f, 2.2f, 0f, true, true, 8.6f, 17f); arcTo(2.2f, 2.2f, 0f, true, true, 13f, 17f); close()
    }
}.build()

/** Fit to the selected person on the Map. */
val FitGlyph: ImageVector = ImageVector.Builder("graph_fit", 24.dp, 24.dp, 24f, 24f).apply {
    path(stroke = SolidColor(Color.Black), strokeLineWidth = 1.8f, strokeLineCap = StrokeCap.Round,
        strokeLineJoin = androidx.compose.ui.graphics.StrokeJoin.Round) {
        moveTo(4f, 9f); lineTo(4f, 4f); lineTo(9f, 4f)
        moveTo(15f, 4f); lineTo(20f, 4f); lineTo(20f, 9f)
        moveTo(20f, 15f); lineTo(20f, 20f); lineTo(15f, 20f)
        moveTo(9f, 20f); lineTo(4f, 20f); lineTo(4f, 15f)
    }
}.build()
