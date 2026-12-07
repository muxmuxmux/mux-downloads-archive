package io.most.shared

import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import kotlin.math.max

// The Graph page's filters and sliders (graph.md "Graph page"), as plain functions over the
// network the core sends, so they are cheap to test and never touch the simulation's code.

/**
 * What the Graph page shows (graph.md "Graph page"). Each chip group picks at most one choice; null
 * means everyone.
 */
@kotlinx.serialization.Serializable
data class NetworkFilters(
    val network: String? = null,
    val circle: Long? = null,
    /** A profile's ID. */
    val profile: String? = null,
    /** "city:<name>" or "country:<code>". */
    val place: String? = null,
    /** At most this many people, the most connected first (capped at how many there are). */
    val maxPeople: Int = DefaultMaxPeople,
    /** Null means any positive link, 0 also keeps people with no links, positive values set a minimum. */
    val minStrength: Int? = null,
    /** The exact account selected in the Graph shortcuts. */
    val account: String? = null,
) {
    /** Whether any filter differs from its default. */
    val narrowing: Boolean get() = this != NetworkFilters()

    /** Whether to also fetch the people with no links in the full graph. */
    val wantsUnlinked: Boolean get() = minStrength == 0

    companion object {
        const val DefaultMaxPeople = 5000
    }
}

/** A chip group's choice after tapping [tapped]: it alone, or none (everyone) when it was the one chosen. */
fun <T> exclusiveChoice(current: T?, tapped: T): T? = if (current == tapped) null else tapped

/** The Max people slider's top: how many people there are (at least 1). */
fun maxPeopleCap(total: Int): Int = max(1, total)

/** The highest whole minimum that still leaves a link, or zero if none reaches 1. */
fun minStrengthCap(net: GraphNetwork): Int = (net.links.maxOfOrNull { it.weight } ?: 0.0).toInt().coerceAtLeast(0)

/** From left to right: people without links, any positive link, then the whole minimum strengths. */
fun strengthStep(minStrength: Int?): Int = when (minStrength) {
    0 -> 0
    null -> 1
    else -> minStrength + 1
}

fun minStrengthAt(step: Int): Int? = when (step) {
    0 -> 0
    1 -> null
    else -> step - 1
}

/** Where the filter panel goes (graph.md "The filter panel"): docked at the bottom, or at the side. */
sealed interface FilterPanelPlace {
    /** At the bottom, at most [maxHeightDp] tall. */
    data class Bottom(val maxHeightDp: Float) : FilterPanelPlace
    /** On the right, [widthDp] wide. */
    data class Side(val widthDp: Float) : FilterPanelPlace
}

/** The bottom panel's share of the page's height at most, and the side panel's width. */
const val FilterPanelMaxShare = 0.4f
const val FilterPanelSideDp = 340f
/** From this width on, the panel is at the side. */
const val FilterPanelWideDp = 600f

fun filterPanelPlace(widthDp: Float, heightDp: Float): FilterPanelPlace =
    if (widthDp >= FilterPanelWideDp) FilterPanelPlace.Side(FilterPanelSideDp) else FilterPanelPlace.Bottom(heightDp * FilterPanelMaxShare)

/**
 * The filter panel's state: open or closed; the Filters button toggles it, its close and the system
 * Back close it. [insetBottomPx] and [insetEndPx] are the space it takes, which the camera and
 * floating controls keep clear of.
 */
class FilterPanelState {
    var open: Boolean by androidx.compose.runtime.mutableStateOf(false)
        private set
    var insetBottomPx: Float by androidx.compose.runtime.mutableFloatStateOf(0f)
        private set
    var insetEndPx: Float by androidx.compose.runtime.mutableFloatStateOf(0f)
        private set

    fun toggle() { open = !open; if (!open) clearInsets() }
    fun close() { open = false; clearInsets() }

    /** The panel's measured size, in pixels, for where it is placed. */
    fun measured(place: FilterPanelPlace, widthPx: Float, heightPx: Float) {
        if (!open) return clearInsets()
        when (place) {
            is FilterPanelPlace.Bottom -> { insetBottomPx = heightPx; insetEndPx = 0f }
            is FilterPanelPlace.Side -> { insetEndPx = widthPx; insetBottomPx = 0f }
        }
    }

    private fun clearInsets() { insetBottomPx = 0f; insetEndPx = 0f }
}

/** A lowest-member circle ID can survive regrouping even when that circle's membership changes. */
internal fun sameGraphCircle(before: GraphNetwork?, after: GraphNetwork, id: Long): Boolean {
    val previous = before?.nodes?.filter { it.circle == id }?.mapTo(HashSet()) { it.person.id }.orEmpty()
    val current = after.nodes.filter { it.circle == id }.mapTo(HashSet()) { it.person.id }
    return previous.isNotEmpty() && previous == current
}

/** The choices the filter panel offers, each with how many people on the page it has, the largest first. */
data class FilterChoices(val networks: List<Pair<String, Int>>, val places: List<Pair<String, String>>)

fun filterChoices(net: GraphNetwork): FilterChoices {
    val networks = net.nodes.flatMap { it.networks.distinct() }.groupingBy { it }.eachCount()
        .entries.sortedWith(compareBy({ -it.value }, { it.key })).map { it.key to it.value }
    val cities = net.nodes.mapNotNull { it.city.takeIf { c -> c.isNotBlank() } }.groupingBy { it }.eachCount()
        .entries.sortedWith(compareBy({ -it.value }, { it.key })).map { "city:${it.key}" to "${it.key} ${it.value}" }
    val countries = net.nodes.mapNotNull { it.country.takeIf { c -> c.isNotBlank() } }.groupingBy { it }.eachCount()
        .entries.sortedWith(compareBy({ -it.value }, { it.key })).map { "country:${it.key}" to "${it.key} ${it.value}" }
    return FilterChoices(networks, countries + cities)
}

/**
 * The network as filtered: people who pass every chip, the links among them at least the minimum
 * strength, then the most connected [NetworkFilters.maxPeople]. The result's total counts the
 * eligible people before the cap. Only the lowest slider step keeps people without a qualifying link.
 */
fun applyNetworkFilters(net: GraphNetwork, f: NetworkFilters): GraphNetwork {
    var nodes = net.nodes.filter { n ->
        (f.network == null || f.network in n.networks) &&
            (f.account == null || f.account in n.accountIds) &&
            (f.circle == null || n.circle == f.circle) &&
            (f.profile == null || f.profile in n.profiles) &&
            (f.place == null || f.place == "city:${n.city}" || f.place == "country:${n.country}")
    }
    val ids = nodes.mapTo(HashSet()) { it.person.id }
    val minimum = f.minStrength ?: 0
    val links = net.links.filter { it.a in ids && it.b in ids && it.weight > 0 && it.weight >= minimum }
    if (!f.wantsUnlinked) {
        val linked = HashSet<Long>()
        for (l in links) { linked.add(l.a); linked.add(l.b) }
        nodes = nodes.filter {
            it.person.id in linked || (f.network == "steam" && f.minStrength == null && it.steamFriend)
        }
    }
    val eligible = nodes.size
    val most = f.maxPeople.coerceAtLeast(1)
    if (eligible <= most) return net.copy(nodes = nodes, links = links, total = eligible)

    val shown = nodes.sortedWith(compareByDescending<GraphNetworkNode> { it.strength }.thenBy { it.person.id }).take(most)
    val shownIds = shown.mapTo(HashSet()) { it.person.id }
    return net.copy(nodes = shown, links = links.filter { it.a in shownIds && it.b in shownIds }, total = eligible)
}

/** The deliberate profile selection may stay visible outside normal automatic filters or the cap. */
internal fun withFocusedGraphPerson(
    shown: GraphNetwork, all: GraphNetwork, personId: Long?, minStrength: Int, maxPeople: Int,
): GraphNetwork {
    if (personId == null || shown.nodes.any { it.person.id == personId }) return shown
    val node = all.nodes.firstOrNull { it.person.id == personId } ?: return shown
    val nodes = shown.nodes.take((maxPeople - 1).coerceAtLeast(0)) + node
    val ids = nodes.mapTo(HashSet()) { it.person.id }
    val links = shown.links.filter { it.a in ids && it.b in ids }
    val toFocus = all.links.filter {
        (it.a == personId || it.b == personId) && it.a in ids && it.b in ids && it.weight > 0 && it.weight >= minStrength
    }
    return shown.copy(nodes = nodes, links = links + toFocus, total = maxOf(shown.total, nodes.size))
}

// The caller passes the currently shown graph, so search never adds nodes or changes its filters.
fun searchNetwork(nodes: List<GraphNetworkNode>, query: String, limit: Int = 8): List<GraphNetworkNode> {
    val match = LocalNameQuery(query)
    if (match.empty) return emptyList()
    return nodes.mapNotNull { node ->
        match.name(node.person.name).takeIf { it != LocalNameMatch.None }?.let { node to it }
    }.sortedWith(compareByDescending<Pair<GraphNetworkNode, LocalNameMatch>> { it.second }
        .thenByDescending { it.first.strength }.thenBy { it.first.person.name })
        .take(limit).map { it.first }
}

/** The nodes to highlight while searching, or null for the usual picture with no query. */
fun searchHighlight(nodes: List<GraphNetworkNode>, query: String): Set<Long>? {
    val match = LocalNameQuery(query)
    if (match.empty) return null
    return nodes.asSequence().filter { match.name(it.person.name) != LocalNameMatch.None }.map { it.person.id }.toSet()
}

/**
 * A sideways-scrolling row of filter chips: whether to fade its start and end edges, from how far
 * it is scrolled ([value]) out of how far it can be ([max]). A row that fits fades at neither.
 */
data class ChipRowFade(val start: Boolean, val end: Boolean)

fun chipRowFade(value: Int, max: Int): ChipRowFade = ChipRowFade(start = max > 0 && value > 0, end = max > 0 && value < max)
