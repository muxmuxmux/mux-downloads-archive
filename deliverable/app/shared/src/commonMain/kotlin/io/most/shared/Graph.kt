package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Card
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.snapshotFlow
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.path
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Graph (graph.md): the optional layer of facts about people, and the Today feed. Everything here
// shows only while the core says Graph is on; with Graph off the app is exactly as without it.

@Serializable
data class GraphPerson(val id: Long = 0, val name: String = "", val avatar: String = "", val archived: Boolean = false)

@Serializable
data class GraphEvidence(val source: String = "", val label: String = "", val ts: Long = 0, val note: String = "", val method: String = "")

@Serializable
data class GraphCard(
    val key: String,
    val kind: String = "",
    val day: String = "",
    val ts: Long = 0,
    val person: GraphPerson? = null,
    val people: List<GraphPerson> = emptyList(),
    val title: String = "",
    val line: String = "",
    val detail: String = "",
    val source: String = "",
    val why: List<GraphEvidence> = emptyList(),
    val actions: List<String> = emptyList(),
    val new: Boolean = false,
    val conversationId: Long = 0,
    val threadKind: String = "",
    val threadPersonId: Long = 0,
    val lastTs: Long = 0,
    /** Opens the network's own app, for a pointer (graph.md "Network emails, statuses and events"). */
    val pointerUrl: String = "",
)

@Serializable
data class GraphSource(
    val id: String,
    val name: String = "",
    val group: String = "",
    val reads: String = "",
    val gives: String = "",
    @SerialName("class") val sourceClass: String = "",
    val handling: String = "",
    val hosts: List<String> = emptyList(),
    val needs: String = "",
    val defaultOn: Boolean = false,
    val stored: Boolean = false,
    val enabled: Boolean = false,
)

@Serializable
data class GraphHidden(val personId: Long = 0, val name: String = "", val avatar: String = "", val identities: List<String> = emptyList())

@Serializable
data class GraphStatus(
    val state: String = "off",
    val hasData: Boolean = false,
    val notifyBirthdays: Boolean = false,
    val notifyInTown: Boolean = false,
    val myCity: GraphCity? = null,
    val sources: List<GraphSource> = emptyList(),
    val hidden: List<GraphHidden> = emptyList(),
)

@Serializable
data class GraphFactValue(val text: String = "", val sources: List<GraphEvidence> = emptyList(), val date: String = "")

@Serializable
data class GraphFact(
    val predicate: String = "",
    val label: String = "",
    val text: String = "",
    val sources: List<GraphEvidence> = emptyList(),
    val others: List<GraphFactValue> = emptyList(),
    val date: String = "",
)

suspend fun Api.graphStatus(): GraphStatus = client.request("graph.status")
suspend fun Api.graphSetState(state: String): GraphStatus {
    val status = client.request<GraphStatus>("graph.set_state", buildJsonObject { put("state", state) })
    if (status.state != "on") GraphLayouts.clear(this)
    return status
}
suspend fun Api.graphSetSource(id: String, on: Boolean): GraphStatus =
    client.request("graph.source.set", buildJsonObject { put("id", id); put("on", on) })
suspend fun Api.graphForget(source: String): GraphStatus =
    client.request("graph.forget", buildJsonObject { put("source", source) })
suspend fun Api.graphAct(key: String, action: String, lastTs: Long = 0) {
    client.call("graph.act", buildJsonObject { put("key", key); put("action", action); put("last_ts", lastTs) })
}
suspend fun Api.graphHidePerson(personId: Long) {
    client.call("graph.hide_person", buildJsonObject { put("person_id", personId) })
    StripSnapshot.forgetPerson(personId)
}
suspend fun Api.graphShowPerson(identities: List<String>): GraphStatus =
    client.request("graph.show_person", buildJsonObject { put("identities", JsonArray(identities.map { JsonPrimitive(it) })) })
@Serializable
data class GraphIcsFeed(val url: String = "", val host: String = "", val lastFetch: Long = 0, val error: String = "", val events: Int = 0)

suspend fun Api.graphFeeds(): List<GraphIcsFeed> = client.request("graph.ics.list")
suspend fun Api.graphAddFeed(url: String): List<GraphIcsFeed> = client.request("graph.ics.add", buildJsonObject { put("url", url) })
suspend fun Api.graphRemoveFeed(url: String): List<GraphIcsFeed> = client.request("graph.ics.remove", buildJsonObject { put("url", url) })

suspend fun Api.graphFacts(personId: Long, profileId: String = EverythingProfileId): List<GraphFact> =
    client.request("graph.facts", buildJsonObject {
        put("person_id", personId)
        put("profile_id", profileId)
    })

/** A moment's mark in a thread: a small sun. */
val MomentGlyph: ImageVector = ImageVector.Builder("graph_moment", 24.dp, 24.dp, 24f, 24f).apply {
    path(stroke = SolidColor(Color.Black), strokeLineWidth = 2f, strokeLineCap = StrokeCap.Round) {
        moveTo(16f, 12f)
        arcTo(4f, 4f, 0f, isMoreThanHalf = true, isPositiveArc = true, 8f, 12f)
        arcTo(4f, 4f, 0f, isMoreThanHalf = true, isPositiveArc = true, 16f, 12f)
        close()
        moveTo(12f, 2.5f); lineTo(12f, 4.5f)
        moveTo(12f, 19.5f); lineTo(12f, 21.5f)
        moveTo(2.5f, 12f); lineTo(4.5f, 12f)
        moveTo(19.5f, 12f); lineTo(21.5f, 12f)
    }
}.build()

/** The rail's Map: a folded map of three panels. */
val MapGlyph: ImageVector = ImageVector.Builder("graph_map", 24.dp, 24.dp, 24f, 24f).apply {
    path(stroke = SolidColor(Color.Black), strokeLineWidth = 1.8f, strokeLineCap = StrokeCap.Round,
        strokeLineJoin = androidx.compose.ui.graphics.StrokeJoin.Round) {
        moveTo(3f, 6f); lineTo(9f, 3.5f); lineTo(15f, 6f); lineTo(21f, 3.5f)
        lineTo(21f, 18f); lineTo(15f, 20.5f); lineTo(9f, 18f); lineTo(3f, 20.5f); close()
        moveTo(9f, 3.5f); lineTo(9f, 18f)
        moveTo(15f, 6f); lineTo(15f, 20.5f)
    }
}.build()

/** The app's view of Graph: its state, today's moments and who has a story, for the hub and rail. */
class GraphUiState(val api: Api, val profileId: String? = null, private val profilesLoaded: () -> Boolean = { true }) {
    var state by mutableStateOf("off")
    /**
     * The persons with a status or story now, for the rings (graph.md "Stories and statuses"). Until
     * the core first answers it is this profile's strip snapshot (views.md "Opening the app").
     */
    var storyPeople by mutableStateOf(StripSnapshot.entry(profileId, profilesLoaded(), nowMillis())?.stories.orEmpty())
        private set

    /** Whether [storyPeople] came from the core rather than the snapshot. */
    var storiesLive by mutableStateOf(false)
        private set

    /** Fills [storyPeople] from a snapshot loaded after this state was made, until the core answers. */
    fun seedFromSnapshot() {
        if (!storiesLive) StripSnapshot.entry(profileId, profilesLoaded(), nowMillis())?.let { storyPeople = it.stories }
    }

    suspend fun refreshStories() {
        // Stories are scoped to the active profile; until it is known the snapshot stays.
        if (!profilesLoaded()) return
        if (state != "on") {
            // An answer that Graph is off is live too: an empty strip replaces the snapshot.
            if (statusKnown) acceptStories(emptyList())
            return
        }
        try {
            acceptStories(api.graphStoryPeople(profileId).people)
        } catch (e: Exception) {
            e.rethrowCancellation()
        }
    }

    private fun acceptStories(people: List<GraphStoryPerson>) {
        storyPeople = people
        storiesLive = true
        StripSnapshot.saveStories(profileId, people, nowMillis())
    }

    /** Whether Graph's state came from the core yet; before that "off" is only the default. */
    private var statusKnown = false
    /** Today's moments per person, for the hub's lifts and moment lines (graph.md "Moments"). */
    var decorations by mutableStateOf<Map<Long, GraphDecoration>>(emptyMap())

    suspend fun refresh() {
        val st = runCatching { api.graphStatus() }.getOrNull() ?: return
        state = st.state
        statusKnown = true
        refreshStories()
        decorations = if (st.state == "on") runCatching { api.graphDecorate().associateBy { it.personId } }.getOrDefault(decorations)
            else emptyMap()
    }
}

/**
 * Graph's state for the whole app, refreshed on graph.changed. It also asks the platform to read
 * the phone's contacts again when the core says so (graph.md "On and off").
 */
@Composable
fun rememberGraphState(api: Api, profileId: String? = null, profilesLoaded: () -> Boolean = { true }): GraphUiState {
    val g = remember(api, profileId) { GraphUiState(api, profileId, profilesLoaded) }
    // A snapshot read from the file after the first frame still fills the strip, until the core answers.
    LaunchedEffect(g) {
        snapshotFlow { StripSnapshot.saved }.first { it != null }
        g.seedFromSnapshot()
    }
    // Stories wait for the active profile; ask as soon as it is known.
    LaunchedEffect(g) {
        snapshotFlow { profilesLoaded() }.first { it }
        g.refreshStories()
    }
    LaunchedEffect(g) {
        val stories = Channel<Unit>(Channel.CONFLATED)
        launch {
            for (ignored in stories) {
                AppForeground.await() // no core reads while the app is in the background; one refresh on return
                g.refreshStories()
                delay(500)
            }
        }
        val changed = Channel<Unit>(Channel.CONFLATED)
        launch {
            for (ignored in changed) {
                AppForeground.await() // no core reads while the app is in the background; one refresh on return
                g.refresh()
            }
        }
        g.refresh()
        api.client.events.collect { evt ->
            when (evt.type()) {
                "graph.changed" -> changed.trySend(Unit)
                "graph.stories.changed", "profile.about.changed", "profiles.changed" -> stories.trySend(Unit)
                "graph.reread_contacts" -> PhoneContactsHook.resync?.invoke()
            }
        }
    }
    val nextExpiry = g.storyPeople.asSequence().map { it.preview.expires }.filter { it > 0 }.minOrNull()
    LaunchedEffect(g, nextExpiry) {
        if (nextExpiry != null) {
            delay((nextExpiry - nowMillis()).coerceAtLeast(0))
            g.refreshStories()
        }
    }
    LaunchedEffect(g, MinuteClock.now / 60_000) { g.refreshStories() }
    LaunchedEffect(g, MinuteClock.now / 900_000) { g.refresh() }
    return g
}

/** Why do I see this? (graph.md "Resolving facts"): every source of a fact in plain words. */
@Composable
fun WhyDialog(title: String, why: List<GraphEvidence>, onDismiss: () -> Unit) {
    AlertDialog(onDismissRequest = onDismiss, confirmButton = { TextButton(onClick = onDismiss) { Text("OK") } },
        title = { Text("Why do I see this?") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(title, style = MaterialTheme.typography.titleSmall)
                if (why.isEmpty()) Text("No source recorded.")
                for (e in why) {
                    Column {
                        Text(e.label + if (e.ts > 0) " · read " + friendlyDay(e.ts) else "", style = MaterialTheme.typography.bodyMedium)
                        if (e.note.isNotBlank()) Text(e.note, style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                }
                Text("Everything Graph knows stays on this device.", style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        })
}

/** Settings → Graph (views.md "Today and Graph settings"), generated from the core's source registry. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun GraphSettingsScreen(api: Api, onBack: () -> Unit, onNotifications: () -> Unit = {}, onStorage: () -> Unit = {}) {
    var st by remember { mutableStateOf<GraphStatus?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var askOff by remember { mutableStateOf(false) }
    var askDelete by remember { mutableStateOf(false) }
    var forgetSource by remember { mutableStateOf<GraphSource?>(null) }
    var sourceCounts by remember(api) { mutableStateOf<Map<String, Long>>(emptyMap()) }
    var countsUnavailable by remember(api) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    fun run(block: suspend () -> GraphStatus?) {
        scope.launch {
            try {
                block()?.let { st = it }
                error = null
                try {
                    sourceCounts = api.client.request("graph.storage.counts")
                    countsUnavailable = false
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    countsUnavailable = true
                }
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message
            }
        }
    }
    LaunchedEffect(Unit) { run { api.graphStatus() } }
    Scaffold(topBar = {
        TopAppBar(title = { Text("Graph") },
            navigationIcon = { IconButton(onClick = onBack) { Icon(Glyphs.Back, contentDescription = "Back", modifier = Modifier.size(22.dp)) } })
    }) { padding ->
        val s = st
        Column(Modifier.padding(padding).fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Text("Graph collects what is happening with your people (stories and statuses, birthdays, where they live and work, " +
                "life events, how they are connected) from what is already on this device and your accounts, and shows it on " +
                "their profiles, as birthday notifications and on a map. Every fact has its source. Chats work the same with Graph off.", style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
            SettingsRow("Storage", "File sizes and cache controls", onClick = onStorage, trailingIcon = SettingsGlyphs.Shortcut)
            error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            if (s == null) {
                Text("Loading…")
                return@Column
            }
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Text("Graph", style = MaterialTheme.typography.titleMedium)
                    Text(when (s.state) {
                        "on" -> "On"
                        "paused" -> "Paused: nothing runs or shows; your Graph data is kept"
                        else -> "Off"
                    }, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                Switch(checked = s.state == "on", onCheckedChange = { on ->
                    if (on) run { api.graphSetState("on") } else askOff = true
                })
            }
            if (s.state == "off") return@Column
            HorizontalDivider()
            Text("Sources", style = MaterialTheme.typography.titleMedium)
            Text("Graph sources share SQLite storage. Turning a source off pauses its Graph use and keeps its saved data.",
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            if (countsUnavailable) Text("Source counts are unavailable.", style = MaterialTheme.typography.bodySmall)
            for ((group, sources) in s.sources.groupBy { it.group }) {
                Text(group, style = MaterialTheme.typography.labelLarge)
                for (src in sources) {
                    Column(Modifier.fillMaxWidth()) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Text(src.name, Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge)
                            Switch(checked = src.enabled, enabled = s.state == "on",
                                onCheckedChange = { on ->
                                    run {
                                        val st = api.graphSetSource(src.id, on)
                                        // Exact addresses start looking up at once (graph.md "Exact addresses").
                                        if (on && src.id == "geocode") ExactAddressesHook.kick?.invoke()
                                        st
                                    }
                                })
                        }
                        Text(src.reads, style = MaterialTheme.typography.bodySmall)
                        Text(src.gives, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        Text((if (src.hosts.isEmpty()) "Contacts nothing" else "Contacts " + src.hosts.joinToString(", ")) +
                            " · Needs: " + src.needs, style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant)
                        sourceCounts[src.id]?.let { count ->
                            val unit = if (src.id == "geocode") "saved address lookups" else "stored Graph observations"
                            Text("$count $unit", style = MaterialTheme.typography.bodySmall)
                        }
                        if (src.id == "ig.stories" && src.enabled && s.state == "on") {
                            TextButton(onClick = {
                                run {
                                    api.client.request<Unit>("graph.instagram_stories.refresh")
                                    null
                                }
                            }) { Text("Refresh Instagram stories and Notes") }
                        }
                        if (src.id == "github.people") Text("Learned data is in the main database.",
                            style = MaterialTheme.typography.bodySmall)
                        if (src.stored && src.id != "nearby") TextButton(onClick = { forgetSource = src }) { Text("Forget what was learned from it") }
                    }
                }
            }
            HorizontalDivider()
            GraphFeedsSection(api, enabled = s.state == "on")
            HorizontalDivider()
            // Birthday and in-town notifications are set with every other notification (views.md "Notification settings").
            SettingsRow("Birthday and in-town notifications",
                listOf(if (s.notifyBirthdays) "Birthdays on" else "Birthdays off", if (s.notifyInTown) "in town on" else "in town off")
                    .joinToString(", ") + " · Set in Notifications",
                onClick = onNotifications, trailingIcon = SettingsGlyphs.Shortcut)
            HorizontalDivider()
            GraphCitySection(api, s.myCity, onChanged = { run { api.graphStatus() } })
            if (s.hidden.isNotEmpty()) {
                HorizontalDivider()
                Text("Hidden from Graph", style = MaterialTheme.typography.titleMedium)
                for (h in s.hidden) {
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        Avatar(h.name, "", h.avatar, api, size = 32)
                        Spacer(Modifier.width(10.dp))
                        Text(h.name, Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis)
                        TextButton(onClick = { run { api.graphShowPerson(h.identities) } }) { Text("Show again") }
                    }
                }
            }
            HorizontalDivider()
            OutlinedButton(onClick = { askDelete = true }) { Text("Delete Graph's data") }
            Spacer(Modifier.height(24.dp))
        }
    }
    forgetSource?.let { source ->
        AlertDialog(onDismissRequest = { forgetSource = null },
            title = { Text("Forget data from ${source.name}?") },
            text = { Text("Graph clears what it learned from this source. While the source is enabled, it can learn from it again.") },
            confirmButton = { TextButton(onClick = {
                forgetSource = null
                run { api.graphForget(source.id) }
            }) { Text("Forget") } },
            dismissButton = { TextButton(onClick = { forgetSource = null }) { Text("Cancel") } })
    }
    if (askOff) {
        AlertDialog(onDismissRequest = { askOff = false },
            title = { Text("Turn Graph off?") },
            text = { Text("Keep Graph's data to turn it back on later where it stopped, or delete its data, including connections you added.") },
            confirmButton = { TextButton(onClick = { askOff = false; run { api.graphSetState("paused") } }) { Text("Keep Graph's data") } },
            dismissButton = { TextButton(onClick = { askOff = false; run { api.graphSetState("off") } }) { Text("Delete Graph's data") } })
    }
    if (askDelete) {
        AlertDialog(onDismissRequest = { askDelete = false },
            title = { Text("Delete Graph's data?") },
            text = { Text("Graph turns off and deletes its data, including connections you added. Your chats, contacts and merges stay on this device.") },
            confirmButton = { TextButton(onClick = { askDelete = false; run { api.graphSetState("off") } }) { Text("Delete") } },
            dismissButton = { TextButton(onClick = { askDelete = false }) { Text("Cancel") } })
    }
}

private fun GraphEvidence.profileExplanation(): ProfileSourceExplanation {
    val icon = when {
        source == "user" -> ProfileSourceIcon.Local
        method == "inferred" -> ProfileSourceIcon.Inferred
        source in setOf("androidcontacts", "gphotos") -> ProfileSourceIcon.Network(source)
        else -> ProfileSourceIcon.Evidence
    }
    val methodLabel = when (method) {
        "inferred" -> "Inferred"
        "observed" -> "Observed"
        "stated" -> "Stated"
        else -> ""
    }
    val details = listOf(methodLabel, note, if (ts > 0) "Read ${friendlyDay(ts)}" else "")
        .filter { it.isNotBlank() }.joinToString(" · ")
    return ProfileSourceExplanation(icon, label, details)
}

/** The contact profile's About (graph.md "Profile"): the person's facts with their sources, while Graph is on. */
@Composable
fun ProfileGraphFacts(api: Api, personId: Long, facts: List<GraphFact>, onMap: ((String) -> Unit)? = null,
    onPhotoMap: ((String) -> Unit)? = null, location: Boolean = false, onPickOnMap: ((Long) -> Unit)? = null,
    onOpenDate: ((Long) -> Unit)? = null) {
    // Where they live, combined from every source (graph.md "Where people live").
    var hasLocation by remember(personId) { mutableStateOf(false) }
    if (location) LaunchedEffect(personId) {
        hasLocation = runCatching { api.graphLocation(personId) }.getOrNull() != null
        api.client.events.collect { if (it.type() == "graph.changed") hasLocation = runCatching { api.graphLocation(personId) }.getOrNull() != null }
    }
    var why by remember(personId, LocalProfiles.current?.scopeId) { mutableStateOf<GraphFact?>(null) }
    val maps = rememberMapsOpener()
    var mapsNote by remember { mutableStateOf<String?>(null) }
    if (facts.isEmpty() && !(location && hasLocation)) return
    Column(Modifier.fillMaxWidth().padding(horizontal = ProfileCardInset, vertical = 4.dp)) {
        if (location && hasLocation) PersonLocationRow(api, personId, onMap, onPickOnMap)
        for ((label, group) in facts.groupBy { it.label }) {
            ProfileFieldGroup(label) {
                for (f in group) {
                    val scope = androidx.compose.runtime.rememberCoroutineScope()
                    val target = factTarget(f.predicate, f.text, "")
                    val today = calendarDay(MinuteClock.now, localZoneId())
                    val day = profileCalendarDay(f.date, today)
                    val project = if (f.predicate == "photo_place" && onPhotoMap != null) onPhotoMap else onMap
                    val showOnMap = project != null && f.predicate in setOf("lives_at", "lives_in", "photo_place")
                    ProfileFieldValue(f.text, f.sources.map { it.profileExplanation().icon }, onSources = { why = f },
                        trailing = if (day != null && onOpenDate != null) ({
                            ProfileValueAction(Glyphs.Event, "Open ${f.text} in Calendar") { onOpenDate(day) }
                        }) else null) {
                        if (f.predicate == "photo_place") PlacePhotoThumbs(api, personId, f.text.substringBefore(" · "))
                        if (f.predicate == "photo_home") Row {
                            TextButton(onClick = { scope.launch { runCatching { api.graphPhotoHome(personId, f.text, true) } } }) { Text("Accept") }
                            TextButton(onClick = { scope.launch { runCatching { api.graphPhotoHome(personId, f.text, false) } } }) { Text("Not right") }
                        }
                        if (showOnMap || target != null) Row(Modifier.align(Alignment.End)) {
                            if (showOnMap) TextButton(onClick = { project?.invoke(f.text.substringBefore(" · ")) }) { Text("On the map") }
                            if (target != null) TextButton(onClick = { mapsNote = maps.directions(target) }) { Text("Directions") }
                        }
                        if (target?.approximate == true) Text(ApproximateNote, style = MaterialTheme.typography.labelSmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    for (other in f.others) {
                        val otherDay = profileCalendarDay(other.date, today)
                        ProfileFieldValue(other.text, other.sources.map { it.profileExplanation().icon },
                            onSources = { why = f.copy(text = other.text, sources = other.sources, others = emptyList()) },
                            trailing = if (otherDay != null && onOpenDate != null) ({
                                ProfileValueAction(Glyphs.Event, "Open ${other.text} in Calendar") { onOpenDate(otherDay) }
                            }) else null)
                    }
                }
            }
        }
    }
    mapsNote?.let { note ->
        AlertDialog(onDismissRequest = { mapsNote = null }, confirmButton = { TextButton(onClick = { mapsNote = null }) { Text("OK") } },
            text = { Text(note) })
    }
    why?.let { f ->
        ProfileEvidenceDialog(f.label, f.text, f.sources.map { it.profileExplanation() }, onDismiss = { why = null })
    }
}

/** Settings → Graph → Calendar feeds (graph.md "Events from email and calendar feeds"). */
@Composable
fun GraphFeedsSection(api: Api, enabled: Boolean) {
    var feeds by remember { mutableStateOf<List<GraphIcsFeed>>(emptyList()) }
    var link by remember { mutableStateOf("") }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(enabled) { if (enabled) feeds = runCatching { api.graphFeeds() }.getOrDefault(emptyList()) }
    Text("Calendar feeds", style = MaterialTheme.typography.titleMedium)
    Text("Paste an ICS link (a Luma calendar, a Meetup group). mux fetches it hourly from that site only, and shows " +
        "its events with the people you know who attend.", style = MaterialTheme.typography.bodySmall,
        color = MaterialTheme.colorScheme.onSurfaceVariant)
    for (f in feeds) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                Text(f.host, style = MaterialTheme.typography.bodyLarge)
                Text(when {
                    f.error.isNotBlank() -> "Error: " + f.error
                    f.lastFetch == 0L -> "Not fetched yet"
                    else -> "${f.events} events · fetched " + friendlyTime(f.lastFetch)
                }, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            TextButton(onClick = { scope.launch { feeds = runCatching { api.graphRemoveFeed(f.url) }.getOrDefault(feeds) } }) { Text("Remove") }
        }
    }
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        androidx.compose.material3.OutlinedTextField(value = link, onValueChange = { link = it }, singleLine = true, enabled = enabled,
            placeholder = { Text("https://… or webcal://…") }, modifier = Modifier.weight(1f))
        TextButton(enabled = enabled && link.isNotBlank(), onClick = {
            scope.launch {
                try { feeds = api.graphAddFeed(link.trim()); link = ""; error = null } catch (e: Exception) { error = e.message }
            }
        }) { Text("Add") }
    }
    error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
}
