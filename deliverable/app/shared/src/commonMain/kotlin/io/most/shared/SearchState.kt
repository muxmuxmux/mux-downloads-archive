package io.most.shared

import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue

// Hub search's state (views.md "Search and filters", "Hub search"): search mode, the query, the one
// type chip, Back, the rail while searching, and how local and live results blend into one list.
// Plain state and functions, so they are tested without a UI.

/** What a system Back did in search. */
enum class SearchBack { None, Exit }

/** What a rail tap is while searching: a filter that re-scopes search, or a screen to go to. */
enum class RailTap { Filter, Destination }

/** The hub's search mode, kept by [HubChrome] so it survives opening a thread. */
@Stable
class SearchSession {
    var query by mutableStateOf("")
        private set
    /** The chosen type chip (views.md "Search and filters"), or null for All. */
    var type by mutableStateOf<String?>(null)
        private set
    /** Whether search mode is on: the field was focused, typed in or a type was chosen. */
    var active by mutableStateOf(false)
        private set
    /** Counts requests to focus the field and show the keyboard; each one is acted on. */
    var focusRequests by mutableIntStateOf(0)
        private set

    /** Search mode is on, or something keeps it on. */
    val searching: Boolean get() = active || query.isNotBlank() || type != null
    /** Results replace the hub list: a query is typed or a type is chosen. */
    val showsResults: Boolean get() = query.isNotBlank() || type != null

    /** The Search menu entry: enters search and always asks for focus and the keyboard. */
    fun open() {
        active = true
        focusRequests++
    }

    /** The field got focus. */
    fun focused() { active = true }

    fun edit(text: String) {
        query = text
        if (text.isNotEmpty()) active = true
    }

    /** A type chip tap: single-select; the selected one again means All. */
    fun pick(tapped: String?) {
        type = nextType(type, tapped)
        active = true
    }

    /** Sets the type from the chip row; a type enters search mode. */
    fun chooseType(t: String?) {
        type = t
        if (t != null) active = true
    }

    /** The back arrow: leaves search mode entirely. */
    fun exit() {
        query = ""
        type = null
        active = false
    }

    /** The ✕ clears the text while keeping the search mode and selected type. */
    fun clear() { query = "" }

    /**
     * System Back: dismisses search in one step, focused or not, keyboard shown or not. None
     * leaves Back to the hub's next step.
     */
    fun back(): SearchBack = if (!searching) SearchBack.None else { exit(); SearchBack.Exit }

    /** A rail tap while searching: a filter keeps search on (re-scoped), a destination leaves it. */
    fun rail(tap: RailTap) {
        if (tap == RailTap.Destination) exit()
    }
}

/**
 * The chip row's selection (views.md "Search and filters"): one type, or the hub list's Unread or
 * Moments, or nothing. The whole row is single-select.
 */
data class ChipRow(val type: String? = null, val unread: Boolean = false, val moments: Boolean = false) {
    /** The row after tapping [chip]: it alone is selected, or nothing when it already was. */
    fun tap(chip: String): ChipRow = when (chip) {
        ChipUnread -> if (unread) ChipRow() else ChipRow(unread = true)
        ChipMoments -> if (moments) ChipRow() else ChipRow(moments = true)
        else -> if (type == chip) ChipRow() else ChipRow(type = chip)
    }
}

const val ChipUnread = "unread"
const val ChipMoments = "moments"

/** Every chip of the one row, in order: the types, then Unread and (while Graph is on) Moments. */
fun chipRow(trackingAvailable: List<String>, momentsOn: Boolean): List<Pair<String, String>> =
    searchChips(trackingAvailable) + listOf(ChipUnread to "Unread") + (if (momentsOn) listOf(ChipMoments to "Moments") else emptyList())

/** The type after tapping [tapped] with [current] selected: single-select, tapping it again is none. */
fun nextType(current: String?, tapped: String?): String? = if (tapped == null || tapped == current) null else tapped

/** The rail's filter search follows (views.md "Search and filters"), or null for Inbox. */
fun railSearchFilter(channel: RailChannel?): HubFilter? = channel?.apply(HubFilter())?.takeIf { it != HubFilter() }

/** Only a provider or account rail can browse its contacts with no query. */
internal fun HubFilter?.canBrowseContacts(): Boolean =
    this != null && (networks.isNotEmpty() || accountIds.isNotEmpty()) &&
        copy(networks = emptyList(), accountIds = emptyList()) == HubFilter()

/** One row of hub search's list. */
sealed interface SearchRow {
    val key: String
    val score: Double

    data class Local(val result: RankedResult) : SearchRow {
        override val key get() = when {
            result.person != null -> "person-${result.person.id}"
            result.chat != null -> "chat-${result.chat.id}"
            result.tracking != null -> "trk-${result.tracking.kind}-${result.tracking.conversationId}"
            else -> "msg-${result.message?.ref}"
        }
        override val score get() = result.score
    }

    /** With All, the matching photos and videos together, at the place of the best of them. */
    data class MediaStrip(val results: List<RankedResult>) : SearchRow {
        override val key get() = "media-strip"
        override val score get() = results.maxOfOrNull { it.score } ?: 0.0
    }

    data class Live(val hit: LiveHit) : SearchRow {
        override val key get() = "live-${hit.accountId}-${hit.identityId}"
        override val score get() = hit.score
    }
}

/**
 * Blends the local ranked results with the live hits of every network into one list (views.md
 * "Hub search"): live hits are mixed across networks by their score and placed among the local
 * rows by score, after any local row that scores at least as much; hits for people already shown
 * locally, and repeats, are left out. With All, photos and videos gather into one strip.
 */
fun blendSearchRows(results: List<RankedResult>, live: List<LiveHit>, type: String?): List<SearchRow> {
    val local = mutableListOf<SearchRow>()
    if (type == null) {
        val media = results.filter { it.kind == "message" && isVisualSearchType(it.type) }
        var stripPlaced = false
        for (r in results) {
            if (r.kind == "message" && isVisualSearchType(r.type)) {
                if (!stripPlaced) { local += SearchRow.MediaStrip(media); stripPlaced = true }
            } else local += SearchRow.Local(r)
        }
    } else results.forEach { local += SearchRow.Local(it) }
    if (type != null) return local
    val shownPersons = results.mapNotNull { it.person?.id }.toSet()
    val shownIdentities = results.flatMap { r -> r.person?.identities.orEmpty().map { it.id } }.toSet()
    val seen = mutableSetOf<Long>()
    val hits = live.filter { h ->
        (h.personId == 0L || h.personId !in shownPersons) && h.identityId !in shownIdentities && seen.add(h.identityId)
    }.sortedByDescending { it.score }
    val out = mutableListOf<SearchRow>()
    var i = 0
    for (row in local) {
        while (i < hits.size && hits[i].score > row.score) out += SearchRow.Live(hits[i++])
        out += row
    }
    while (i < hits.size) out += SearchRow.Live(hits[i++])
    return out
}

internal enum class SearchSection(val label: String) {
    Contacts("Your contacts"),
    Local("On this device"),
    Network("Network results"),
}

internal val PeopleRow.isSavedSearchContact: Boolean
    get() = !isSelf && identities.any { identity ->
        identity.network in savedContactNetworks || identity.sources.any { source ->
            source.origin == "card" || source.origin == "directory" && source.relation in savedDirectoryRelations
        }
    }

private val savedContactNetworks = setOf("androidcontacts", "maccontacts", "qrcontacts")
private val savedDirectoryRelations = setOf("address_book", "contact")

/** Section boundaries are presentation only. The row order inside each source stays ranked. */
internal fun searchSections(rows: List<SearchRow>): Map<SearchSection, List<SearchRow>> = rows.groupBy { row ->
    when {
        row is SearchRow.Live -> SearchSection.Network
        row is SearchRow.Local && row.result.person?.isSavedSearchContact == true -> SearchSection.Contacts
        else -> SearchSection.Local
    }
}

internal fun isVisualSearchType(type: String?) = type == "photo" || type == "video" || type == "media"
