package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.selection.toggleable
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.key
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlin.io.encoding.Base64
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

// People search across networks (directory.md "People search"): local Chats, People and Messages at
// once, then "More on <network>" as each network answers.

/** How an account knows an identity (directory.md "Provenance"). */
@Serializable
data class IdentitySource(
    val accountId: String = "",
    val origin: String = "",
    val relation: String = "",
    val firstSeen: Long = 0,
    val lastSeen: Long = 0,
    val uses: Int = 0,
)

/** A person in search results and the People directory. */
@Serializable
data class PeopleRow(
    val id: Long,
    val displayName: String = "",
    val avatar: String = "",
    val isSelf: Boolean = false,
    val networks: List<String> = emptyList(),
    val identities: List<IdentityInfo> = emptyList(),
    val lastActivityTs: Long = 0,
    val tier: String = "",
    /** The strongest way the person is known, in plain words. */
    val known: String = "",
    /** Chat networks the person can be messaged on. */
    val reach: List<String> = emptyList(),
    /** Open merge suggestions (People directory only). */
    val suggestions: Int = 0,
) {
    fun summary() = PersonSummary(id, displayName, avatar, isSelf, networks, identities, lastActivityTs, tier)
}

@Serializable
data class LiveSearching(val network: String, val accountId: String = "", val name: String = "")

/** One entry of hub search's ranked list (views.md "Hub search"): a person, a chat or a message. */
@Serializable
data class RankedResult(
    val kind: String = "",
    val score: Double = 0.0,
    /** A message's content type: message, media, file, audio, location, link, event or call. */
    val type: String = "",
    /** Why a person matched ("Lives in Bratislava", "Works at Initech"). */
    val reason: String = "",
    val person: PeopleRow? = null,
    /** A chat hit, or the complete thread to open for a merged person hit. */
    val chat: Thread? = null,
    val message: SearchHit? = null,
    val conversationTitle: String = "",
    /** A delivery, flight, booking or trip (tracking.md "In search"). */
    val tracking: TrackingHit? = null,
    /** Scoped conversation data for a person without a merged navigation target. */
    val personThread: Thread? = null,
) {
    val mergedPersonChat: Thread?
        get() = chat?.takeIf(::isPersonThread)

    val contactActionThread: Thread?
        get() = mergedPersonChat ?: personThread?.takeIf(::isPersonThread)

    private fun isPersonThread(thread: Thread): Boolean =
        person != null && !person.isSelf && thread.kind == "person" && thread.personId == person.id
}

/** A tracking item or trip in search: its chat and the status card's one line. */
@Serializable
data class TrackingHit(
    val conversationId: Long = 0,
    val kind: String = "",
    val summary: String = "",
    val status: String = "",
    val tone: String = "",
    val active: Boolean = false,
    /** The code or field that matched, when the summary does not show it. */
    val matched: String = "",
)

/** The tracking chips (views.md "Search and filters"), shown only for kinds the user has. */
val TrackingSearchTypes = listOf(
    "deliveries" to "Deliveries", "flights" to "Flights", "stays" to "Stays", "cars" to "Car rentals",
    "rides" to "Rides", "bookings" to "Bookings", "trips" to "Trips", "orders" to "Orders", "returns" to "Returns",
)

/**
 * The single-select chip row (views.md "Search and filters"): the content types, then the tracking
 * types the user has items of. No chip selected means everything.
 */
fun searchChips(trackingAvailable: List<String>): List<Pair<String, String>> =
    SearchContentTypes + TrackingSearchTypes.filter { it.first in trackingAvailable }

/** The tracking chips the user has items for. */
suspend fun Api.searchTypes(): List<String> =
    (client.request<JsonObject>("search.types")["tracking"] as? JsonArray)?.mapNotNull { (it as? JsonPrimitive)?.content }.orEmpty()

@Serializable
data class SearchResponse(
    val searchId: String = "",
    val chats: List<Thread> = emptyList(),
    val people: List<PeopleRow> = emptyList(),
    val messages: List<SearchHit> = emptyList(),
    val live: List<LiveSearching> = emptyList(),
    /** Hub search's one ranked list. */
    val results: List<RankedResult> = emptyList(),
    val nextOffset: Int = 0,
)

/** The hub's type chips (views.md "Search and filters"): core type to label. */
val SearchContentTypes = listOf(
    "photo" to "Photos", "video" to "Videos", "file" to "Files", "audio" to "Audio", "location" to "Locations",
    "link" to "Links", "event" to "Events", "call" to "Calls",
)

/** One person a network returned, already stored as an identity. */
@Serializable
data class LiveHit(
    val identityId: Long,
    val personId: Long = 0,
    val userId: String = "",
    val name: String = "",
    val handle: String = "",
    val network: String = "",
    val accountId: String = "",
    /** Its rank in hub search, on the local results' scale (views.md "Ranking"). */
    val score: Double = 0.0,
    /** A saved picture of this exact network identity, when available locally. */
    val avatar: String = "",
    /** The active search's temporary JPEG thumbnail, when supplied by this login. */
    val avatarPreview: String = "",
)

/** One account's answer to a live search: done, limited, backoff or error. */
@Serializable
data class LiveResult(
    val searchId: String = "",
    val network: String = "",
    val accountId: String = "",
    val query: String = "",
    val state: String = "",
    val error: String = "",
    val results: List<LiveHit> = emptyList(),
)

suspend fun Api.searchQuery(query: String, scope: String, live: Boolean = true, limit: Int = 30, profileId: String? = null,
    types: List<String> = emptyList(), rail: HubFilter? = null, offset: Int = 0): SearchResponse =
    client.request("search.query", buildJsonObject {
        put("query", query); put("scope", scope); put("live", live); put("limit", limit)
        profileId?.let { put("profile_id", it) }
        if (types.isNotEmpty()) put("types", JsonArray(types.map { JsonPrimitive(it) }))
        rail?.let { put("rail", railJson(it)) }
        if (offset > 0) put("offset", offset)
    })

/** The channel rail's filter as search.query takes it (views.md "Search and filters"). */
fun railJson(f: HubFilter): JsonObject = buildJsonObject {
    fun strs(v: List<String>) = JsonArray(v.map { JsonPrimitive(it) })
    if (f.networks.isNotEmpty()) put("networks", strs(f.networks))
    if (f.accountIds.isNotEmpty()) put("account_ids", strs(f.accountIds))
    if (f.labelIds.isNotEmpty()) put("label_ids", JsonArray(f.labelIds.map { JsonPrimitive(it) }))
    if (f.repos.isNotEmpty()) put("repos", strs(f.repos))
    if (f.spaces.isNotEmpty()) put("spaces", strs(f.spaces))
    if (f.kinds.isNotEmpty()) put("kinds", strs(f.kinds))
    if (f.hasDraft) put("has_draft", true)
    if (f.mutedOnly) put("muted_only", true)
    if (f.mentionsOnly) put("mentions_only", true)
    if (f.archivedOnly) put("archived_only", true)
    if (f.snoozedOnly) put("snoozed_only", true)
    if (f.trackingTypes.isNotEmpty()) put("tracking_types", strs(f.trackingTypes))
}

suspend fun Api.searchCancel(searchId: String) {
    client.call("search.cancel", buildJsonObject { put("search_id", searchId) })
}

/** The explicit "Search <network> for …" tap. */
suspend fun Api.searchNetwork(searchId: String, accountId: String, query: String): LiveResult =
    client.request("search.network", buildJsonObject { put("search_id", searchId); put("account_id", accountId); put("query", query) })

/** Marks a live result the user picked as used and returns its identity and person. */
suspend fun Api.useSearchResult(accountId: String, userId: String): JsonObject =
    client.request("search.add_identity", buildJsonObject { put("account_id", accountId); put("user_id", userId) })

/** Asks for a bounded directory step (directory.md "Triggers"); the core decides whether it runs. */
suspend fun Api.triggerDirectory(kind: String, accountId: String = "") {
    client.call("directory.trigger", buildJsonObject { put("kind", kind); put("account_id", accountId) })
}

/** The live part of one search, per account, in arrival order. */
@Stable
class LiveSearchState {
    var searchId by mutableStateOf("")
    var query by mutableStateOf("")
    val pending = mutableStateMapOf<String, LiveSearching>()
    val results = mutableStateMapOf<String, LiveResult>()
    fun reset(id: String, q: String, live: List<LiveSearching>) {
        searchId = id; query = q
        pending.clear(); results.clear()
        for (l in live) pending[l.accountId] = l
    }

    internal fun accept(result: LiveResult) {
        if (searchId.isEmpty() || result.searchId != searchId || result.query != query) return
        val network = pending[result.accountId]?.network ?: results[result.accountId]?.network ?: return
        if (network != result.network) return
        results[result.accountId] = result
        pending.remove(result.accountId)
    }
}

private data class PeopleSearchScope(
    val scope: String, val profileId: String?, val types: List<String>, val rail: HubFilter?, val browseContacts: Boolean,
    val query: String,
)

internal const val SearchContactPageSize = 100

/**
 * Runs a people search for [query] (debounced) and keeps its sections and live results current.
 * The local response is null until results for the current scope arrive.
 */
@Composable
fun rememberPeopleSearch(api: Api, query: String, scope: String, profileId: String? = null,
    types: List<String> = emptyList(), rail: HubFilter? = null): Pair<SearchResponse?, LiveSearchState> {
    val browseContacts = query.isBlank() && scope == "hub" && types.isEmpty() && rail.canBrowseContacts()
    val q = query.trim()
    var scopedResponse by remember(api) { mutableStateOf<Pair<PeopleSearchScope, SearchResponse>?>(null) }
    var rosterRevision by remember(api) { mutableIntStateOf(0) }
    val criteria = PeopleSearchScope(scope, profileId, types, rail, browseContacts, q)
    val watchingRoster by rememberUpdatedState(browseContacts)
    val live = remember(api) { LiveSearchState() }
    val idle = remember { LiveSearchState() }
    LaunchedEffect(api) {
        try {
            api.client.events.collect { evt ->
                val type = evt.type()
                if (watchingRoster && type in setOf("people.changed", "directory.changed")) rosterRevision++
                if (type != "search.results") return@collect
                val r = (evt["result"] as? JsonObject)?.let { MostJson.decodeFromJsonElement<LiveResult>(it) } ?: return@collect
                live.accept(r)
            }
        } finally {
            withContext(NonCancellable) {
                if (live.searchId.isNotBlank()) runCatching { api.searchCancel(live.searchId) }
            }
        }
    }
    LaunchedEffect(api, criteria, rosterRevision.takeIf { browseContacts }) {
        if (live.searchId.isNotBlank()) try { api.searchCancel(live.searchId) } catch (e: Exception) { e.rethrowCancellation() }
        if (q.isEmpty() && types.isEmpty() && !browseContacts) {
            scopedResponse = null
            live.reset("", "", emptyList())
            return@LaunchedEffect
        }
        delay(200)
        // Type chips find messages only, so no network is asked.
        val res = try {
            api.searchQuery(q, scope, live = q.isNotEmpty() && types.isEmpty(),
                limit = if (browseContacts) SearchContactPageSize else 30,
                profileId = profileId, types = types, rail = rail)
        }
            catch (e: Exception) { e.rethrowCancellation(); null } ?: return@LaunchedEffect
        live.reset(res.searchId.takeIf { q.isNotEmpty() }.orEmpty(), q, res.live)
        scopedResponse = criteria to res
    }
    val current = scopedResponse?.takeIf { it.first == criteria }?.second
    return current to (if (current == null) idle else live)
}

/** The People section: each person with how they are known and where they can be reached. */
fun LazyListScope.peopleSection(api: Api, people: List<PeopleRow>, onOpenPerson: (Long) -> Unit, onOpenChannel: (Long, String) -> Unit) {
    if (people.isEmpty()) return
    item { SectionLabel("People") }
    items(people, key = { "person-${it.id}" }) { p ->
        PeopleResultRow(api, p, onOpenPerson, onOpenChannel)
        HorizontalDivider(thickness = 0.5.dp)
    }
}

/** A person result that opens directly or expands to show reachable channels. */
@Composable
fun PeopleResultRow(
    api: Api,
    p: PeopleRow,
    onOpenPerson: (Long) -> Unit,
    onOpenChannel: (Long, String) -> Unit,
    openDirectly: Boolean = false,
    selected: Boolean = false,
    onSelect: (() -> Unit)? = null,
    menuItems: (@Composable (dismiss: () -> Unit) -> Unit)? = null,
) {
    var menuOpen by remember(p.id) { mutableStateOf(false) }
    var open by remember(p.id) { mutableStateOf(false) }
    var detail by remember(p.id) { mutableStateOf<PersonDetail?>(null) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val profileId = LocalProfiles.current?.scopeId ?: EverythingProfileId
    val openUrl = rememberUrlOpener { error = it }
    LaunchedEffect(open, openDirectly) {
        if (open && !openDirectly && detail == null) detail = try { api.person(p.id, profileId) } catch (e: Exception) { e.rethrowCancellation(); error = e.message; null }
    }
    val onTap = { if (openDirectly) onOpenPerson(p.id) else open = !open }
    val rowActions = when {
        menuItems != null -> Modifier.combinedClickable(
            onClick = onTap, onLongClickLabel = "Contact actions", onLongClick = { menuOpen = true },
        )
        onSelect != null -> Modifier.combinedClickable(
            onClick = onTap, onLongClickLabel = if (selected) "Deselect contact" else "Select contact", onLongClick = onSelect,
        )
        else -> Modifier.clickable(onClick = onTap)
    }
    Column {
        Box {
            Row(Modifier.fillMaxWidth().then(rowActions).padding(horizontal = 12.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically) {
                val avatarAction = if (onSelect == null) Modifier else
                    Modifier.toggleable(selected, role = Role.Checkbox, onValueChange = { onSelect() })
                Box(avatarAction) {
                    if (selected) SelectedMark(40)
                    else Avatar(p.displayName, p.reach.firstOrNull().orEmpty(), p.avatar, api, size = 40, networks = p.reach)
                }
                Spacer(Modifier.width(12.dp))
                Column(Modifier.weight(1f)) {
                    Text(p.displayName.ifBlank { "Unknown" }, fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        NetworkBadges(p.reach)
                        if (p.known.isNotBlank()) {
                            if (p.reach.isNotEmpty()) Spacer(Modifier.width(6.dp))
                            Text(p.known, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                                maxLines = 1, overflow = TextOverflow.Ellipsis)
                        }
                    }
                }
                if (p.suggestions > 0) Text("${p.suggestions} suggested", style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.primary)
            }
            if (menuItems != null) {
                val dismiss = { menuOpen = false }
                DropdownMenu(expanded = menuOpen, onDismissRequest = dismiss) { menuItems(dismiss) }
            }
        }
        if (open && !openDirectly) {
            val d = detail
            Column(Modifier.fillMaxWidth().padding(start = 64.dp, end = 12.dp, bottom = 8.dp)) {
                error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
                if (d == null) Text("Loading…", style = MaterialTheme.typography.bodySmall)
                else {
                    for (c in d.channels) {
                        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth().padding(vertical = 2.dp)) {
                            NetworkIcon(c.network, 16)
                            Text("  ${networkLabel(c.network)}", modifier = Modifier.weight(1f))
                            OutlinedButton(onClick = { onOpenChannel(c.id, c.title) }) { Text("Open") }
                        }
                    }
                    for (o in d.newChats) {
                        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth().padding(vertical = 2.dp)) {
                            NetworkIcon(o.network, 16)
                            Column(Modifier.weight(1f).padding(start = 8.dp)) {
                                Text("${networkWithAccount(LocalAccounts.current, o.network, o.accountId)} · no conversation yet")
                                Text(if (o.available) o.known.ifBlank { o.handle } else o.reason, style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant)
                            }
                            // Nothing is started before this tap (views.md "New conversation").
                            if (o.available) Button(enabled = !busy, onClick = {
                                busy = true
                                scope.launch {
                                    try {
                                        if (o.openUrl.isNotBlank()) openUrl(o.openUrl)
                                        else if (o.network == "steam") onOpenPerson(d.id)
                                        else onOpenChannel(api.startPersonChat(d.id, profileId, o).id, d.displayName)
                                    }
                                    catch (e: Exception) { e.rethrowCancellation(); error = e.message } finally { busy = false }
                                }
                            }) { Text(if (busy) "Starting…" else "Message") }
                        }
                    }
                    if (d.channels.isEmpty() && d.newChats.isEmpty()) {
                        // Known only from Google Photos, say: nothing to open, the profile instead.
                        Text(noChatsLine(d.displayName), style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    TextButton(onClick = { onOpenPerson(p.id) }) { Text("View contact") }
                }
            }
        }
    }
}

/** "More on <network>": each account's live results, a spinner while it searches, its limits. */
fun LazyListScope.liveSections(
    api: Api,
    live: LiveSearchState,
    local: List<PeopleRow>,
    onOpenChannel: (Long, String) -> Unit,
    onOpenPerson: (Long) -> Unit,
    onAddTo: (Long) -> Unit,
) {
    val shown = local.flatMap { p -> p.identities.map { it.id } }.toSet()
    val accounts = (live.pending.keys + live.results.keys).distinct().sorted()
    for (acc in accounts) {
        val r = live.results[acc]
        val network = r?.network ?: live.pending[acc]?.network ?: ""
        val hits = r?.results.orEmpty().filter { it.identityId !in shown }
        val quiet = r != null && r.state == "done" && hits.isEmpty()
        if (quiet) continue
        item(key = "live-head-$acc") {
            Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(end = 12.dp)) {
                SectionLabel("More on ${networkLabel(network)}")
                if (r == null) CircularProgressIndicator(Modifier.size(14.dp).padding(top = 8.dp), strokeWidth = 2.dp)
            }
        }
        if (r != null && r.state != "done") item(key = "live-state-$acc") {
            LiveLimitRow(api, live, r, onDone = { res -> live.results[acc] = res })
        }
        items(hits, key = { "live-$acc-${it.identityId}" }) { h ->
            LiveHitRow(api, h, onOpenPerson, onAddTo)
            HorizontalDivider(thickness = 0.5.dp)
        }
    }
}

@Composable
internal fun LiveLimitRow(api: Api, live: LiveSearchState, r: LiveResult, onDone: (LiveResult) -> Unit) {
    val scope = rememberCoroutineScope()
    var busy by remember { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 4.dp)) {
        when (r.state) {
            "backoff" -> Text("${networkLabel(r.network)} asked us to slow down; try again later.", style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
            "error" -> Text("Couldn't search ${networkLabel(r.network)}: ${r.error}", style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.error, maxLines = 2, overflow = TextOverflow.Ellipsis)
            else -> TextButton(enabled = !busy, onClick = {
                busy = true
                scope.launch {
                    try { onDone(api.searchNetwork(live.searchId, r.accountId, live.query)) }
                    catch (e: Exception) { e.rethrowCancellation() } finally { busy = false }
                }
            }) { Text("Search ${networkLabel(r.network)} for \"${live.query}\"") }
        }
    }
}

/** A button on a network result row (views.md "Hub search"). */
internal enum class LiveHitAction { AddTo }

/**
 * The buttons a network result row shows. Tapping the row already opens the person's conversation,
 * or their profile when nothing can be written (views.md "Opening a person"), so there is no
 * Message button; **Add to…** stays where the caller offers it.
 */
internal fun liveHitActions(addTo: Boolean): List<LiveHitAction> = if (addTo) listOf(LiveHitAction.AddTo) else emptyList()

/** A live identity with the exact account it can be messaged through; tapping it opens the person. */
@Composable
internal fun LiveHitRow(
    api: Api,
    h: LiveHit,
    onOpenPerson: (Long) -> Unit,
    onAddTo: ((Long) -> Unit)? = null,
) {
    val scope = rememberCoroutineScope()
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val title = h.name.ifBlank { h.handle.ifBlank { "Unknown" } }
    val preview by key(h.accountId, h.userId, h.avatarPreview) {
        produceState<ImageBitmap?>(null) {
            if (h.avatarPreview.isNotEmpty() && h.avatarPreview.length <= 100_000) {
                value = withContext(Dispatchers.Default) {
                    runCatching { decodeImage(Base64.decode(h.avatarPreview)) }.getOrNull()
                }
            }
        }
    }
    Column(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Avatar(title, h.network, h.avatar, api, size = 36, preview = preview)
            Spacer(Modifier.width(12.dp))
            Column(Modifier.weight(1f).clickable(enabled = h.personId != 0L) {
                scope.launch {
                    try { api.useSearchResult(h.accountId, h.userId) } catch (e: Exception) { e.rethrowCancellation() }
                    onOpenPerson(h.personId)
                }
            }) {
                Text(title, fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                Text(listOf(networkLabel(h.network), h.handle).filter { it.isNotBlank() }.joinToString(" · "),
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            if (LiveHitAction.AddTo in liveHitActions(addTo = onAddTo != null)) TextButton(enabled = !busy && h.personId != 0L, onClick = {
                scope.launch {
                    try { api.useSearchResult(h.accountId, h.userId) } catch (e: Exception) { e.rethrowCancellation() }
                    onAddTo?.invoke(h.personId)
                }
            }) { Text("Add to…") }
        }
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
    }
}

private val originOrder = listOf("chat", "card", "directory", "email", "lookup", "search")

/** How an identity is known, in plain words (directory.md "Provenance"); mirrors the core's SourceText. */
fun provenanceText(sources: List<IdentitySource>, network: String): String? {
    val s = sources.minByOrNull { originOrder.indexOf(it.origin).let { i -> if (i < 0) 99 else i } } ?: return null
    val name = networkLabel(network)
    return when (s.origin) {
        "chat" -> "Chatted on $name"
        "card" -> "In your contacts"
        "email" -> if (s.uses > 1) "You emailed them ${s.uses} times" else "You emailed them"
        "lookup" -> "Looked up by you"
        "search" -> "Found by search"
        "directory" -> when (s.relation) {
            "connection" -> "In your $name connections"
            "friend" -> "$name friend"
            "follower" -> "Follows you on Instagram"
            "following" -> "You follow on Instagram"
            "mutual_follow" -> "You follow each other on Instagram"
            "member" -> "Member of your $name workspace"
            "photo" -> "Named in your Google Photos"
            // GitHub's people pass (github.md "Who becomes an identity").
            "collaborator" -> "Co-contributor on GitHub"
            "team" -> "In your team on GitHub"
            "org_member" -> "Member of an organization on GitHub"
            else -> "In your $name contacts"
        }
        else -> null
    }
}

suspend fun Api.refreshPerson(personId: Long, profileId: String) {
    client.call("directory.refresh_person", buildJsonObject {
        put("person_id", personId)
        put("profile_id", profileId)
    })
}

/**
 * The contact profile's directory part (views.md "Contact profile"): networks with no conversation
 * yet, each with how the person is known there and Message, after the tap only.
 */
@Composable
fun ProfileReachableChannels(
    api: Api, p: PersonDetail, onOpenChannel: (Long, String) -> Unit, onMessageSteam: (Long, NewChatOption) -> Unit,
) {
    val scope = rememberCoroutineScope()
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val profileId = LocalProfiles.current?.scopeId ?: EverythingProfileId
    val openUrl = rememberUrlOpener { error = it }
    LaunchedEffect(p.id, profileId) { try { api.refreshPerson(p.id, profileId) } catch (e: Exception) { e.rethrowCancellation() } }
    val open = p.newChats.filter { it.available || it.network == "steam" }
    if (open.isEmpty()) return
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 4.dp)) {
        SectionLabel("Messaging options")
        for (o in open) {
            Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth().padding(vertical = 2.dp)) {
                NetworkIcon(o.network, 18)
                Column(Modifier.weight(1f).padding(start = 10.dp)) {
                    Text(networkWithAccount(LocalAccounts.current, o.network, o.accountId))
                    Text(if (o.available) o.known.ifBlank { o.handle } else o.reason, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    if (o.steamStatus.isNotBlank()) {
                        Text(o.steamActivityLabel(),
                            style = MaterialTheme.typography.bodySmall)
                    }
                }
                if (o.available) Button(enabled = !busy, onClick = {
                    busy = true
                    scope.launch {
                        try {
                            if (o.openUrl.isNotBlank()) openUrl(o.openUrl)
                            else if (o.network == "steam") onMessageSteam(p.id, o)
                            else onOpenChannel(api.startPersonChat(p.id, profileId, o).id, p.displayName)
                        }
                        catch (e: Exception) { e.rethrowCancellation(); error = e.message } finally { busy = false }
                    }
                }) { Text(if (busy) "Starting…" else "Message") }
            }
        }
        for (url in open.map { it.profileUrl }.filter { it.isNotBlank() }.distinct()) {
            TextButton(onClick = { openUrl(url) }) { Text("Open Steam profile") }
        }
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
    }
}
