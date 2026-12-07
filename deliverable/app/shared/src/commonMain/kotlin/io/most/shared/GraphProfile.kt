package io.most.shared

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.PagerState
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.State
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.math.PI
import kotlin.math.cos
import kotlin.math.roundToInt
import kotlin.math.sin

// What Graph shows on a person's profile (graph.md "On the profile"): stories and statuses, life
// events and the connections graph. All of it is absent while Graph is off.

@Serializable
data class GraphStory(
    val key: String = "",
    val personId: Long = 0,
    val network: String = "",
    val ts: Long = 0,
    val expire: Long = 0,
    val stub: Boolean = false,
    val kind: String = "text",
    val text: String = "",
    val blobRef: String = "",
    val mime: String = "",
    val canMarkSeen: Boolean = false,
    val viewed: Boolean = false,
    val receiptRequested: Boolean = false,
    val groupId: Long = 0,
    val author: String = "",
)

@Serializable
data class GraphStoryPreview(
    val key: String = "",
    val kind: String = "",
    val text: String = "",
    val ts: Long = 0,
    val expires: Long = 0,
    @kotlinx.serialization.SerialName("after_expiry") val afterExpiry: String = "",
    /** The network of the previewed story or status. */
    val network: String = "",
    /** A custom status (Slack, Discord, LINE) rather than a story (views.md "Pinning"). */
    val status: Boolean = false,
) {
    val isFriendStatus: Boolean get() = kind == "discord_status" || kind == "line_status"
    val hasPreview: Boolean get() = key.isNotBlank() || isFriendStatus

    fun label(): String = text.trim().ifBlank {
        when (kind) {
            "image" -> "Photo story"
            "video" -> "Video story"
            else -> "Story unavailable"
        }
    }
}

@Serializable
data class GraphStoryPerson(
    val person: GraphPerson = GraphPerson(), val networks: List<String> = emptyList(), val unseenTs: Long = 0,
    val preview: GraphStoryPreview = GraphStoryPreview(),
    val groupId: Long = 0,
) {
    val stripId: Long get() = if (groupId > 0) -groupId else person.id
}

@Serializable
data class GraphStoryPeople(val people: List<GraphStoryPerson> = emptyList())

suspend fun Api.graphStoryPeople(profileId: String?): GraphStoryPeople = client.request("graph.story_rings", buildJsonObject {
    if (profileId != null) put("profile_id", profileId)
})
suspend fun Api.graphStoryViewed(personId: Long, key: String, profileId: String?, groupId: Long = 0) {
    client.call("graph.story.viewed", buildJsonObject {
        put("person_id", personId); put("key", key)
        if (groupId > 0) put("group_id", groupId)
        if (profileId != null) put("profile_id", profileId)
    })
}

internal fun firstNewStory(stories: List<GraphStory>): Int = stories.indexOfFirst { !it.viewed }.coerceAtLeast(0)

internal fun storyStripPeople(
    people: List<GraphStoryPerson>, now: Long, unfiltered: Boolean, searching: Boolean, selecting: Boolean,
): List<GraphStoryPerson> {
    if (!unfiltered || searching || selecting) return emptyList()
    val cutoff = now - 24 * 60 * 60 * 1000L
    return people.filter { it.preview.ts > 0 && it.preview.ts > cutoff }.mapNotNull {
        val preview = it.preview
        if (preview.expires > 0 && now >= preview.expires) {
            if (preview.afterExpiry.isBlank()) return@mapNotNull null
            it.copy(preview = preview.copy(text = preview.afterExpiry), unseenTs = 0)
        } else if (it.unseenTs > cutoff) it else it.copy(unseenTs = 0)
    }
}

internal fun unpinnedStoryPeople(people: List<GraphStoryPerson>, pinnedStoryScopes: Set<Long>): List<GraphStoryPerson> =
    people.filter { it.stripId !in pinnedStoryScopes }

suspend fun Api.graphStories(personId: Long, profileId: String?, groupId: Long = 0): List<GraphStory> =
    client.request("graph.stories", buildJsonObject {
        put("person_id", personId)
        if (groupId > 0) put("group_id", groupId)
        if (profileId != null) put("profile_id", profileId)
    })
suspend fun Api.graphStorySeen(key: String, profileId: String?, automatic: Boolean = false, activeProfile: String? = null) =
    client.call("graph.story.seen", buildJsonObject {
        put("key", key)
        if (profileId != null) put("profile_id", profileId)
        if (automatic) put("automatic", true)
        if (activeProfile != null) put("active_profile_id", activeProfile)
    })

internal enum class WhatsAppStoryReceiptState(val message: String, val canSubmit: Boolean = false) {
    Sending("Sending request to WhatsApp…"),
    Submitted("Request sent to WhatsApp"),
    SubmittedPrivately("Read receipts are off. Request sent privately."),
    Unavailable("This WhatsApp status is unavailable"),
    Disconnected("Connect WhatsApp before marking this status seen", canSubmit = true),
    PrivacyUnavailable("Couldn’t check WhatsApp’s read-receipt setting", canSubmit = true),
    Withheld("This story’s receipt was withheld"),
    AlreadyRequested("A receipt was already requested"),
    Unconfirmed("Couldn’t confirm the request to WhatsApp");
}

internal suspend fun Api.markWhatsAppStorySeen(key: String, profileId: String?, automatic: Boolean = false,
    activeProfile: String? = null,
): WhatsAppStoryReceiptState = storyReceiptState(graphStorySeen(key, profileId, automatic, activeProfile) as? JsonObject)

private fun storyReceiptState(result: JsonObject?): WhatsAppStoryReceiptState {
    return when ((result?.get("outcome") as? JsonPrimitive)?.content) {
        "submitted" -> WhatsAppStoryReceiptState.Submitted
        "submitted_privately" -> WhatsAppStoryReceiptState.SubmittedPrivately
        "unavailable" -> WhatsAppStoryReceiptState.Unavailable
        "disconnected" -> WhatsAppStoryReceiptState.Disconnected
        "privacy_unavailable" -> WhatsAppStoryReceiptState.PrivacyUnavailable
        "withheld" -> WhatsAppStoryReceiptState.Withheld
        "already_requested" -> WhatsAppStoryReceiptState.AlreadyRequested
        else -> WhatsAppStoryReceiptState.Unconfirmed
    }
}
suspend fun Api.graphLifeEvents(personId: Long): List<GraphMoment> =
    client.request("graph.life_events", buildJsonObject { put("person_id", personId) })
suspend fun Api.graphAllConnections(personId: Long, limit: Int, profileId: String): List<GraphConnection> =
    client.request("graph.connections", buildJsonObject {
        put("person_id", personId)
        put("limit", limit)
        put("profile_id", profileId)
    })

/** A person's current stories, refreshed on graph.changed; empty while Graph is off. */
@Composable
fun rememberPersonStories(api: Api, personId: Long): List<GraphStory> = rememberPersonStoryFeed(api, personId).orEmpty()

@Composable
private fun rememberPersonStoryFeed(api: Api, personId: Long, groupId: Long = 0): List<GraphStory>? {
    val on = LocalGraph.current?.state == "on"
    val profileId = LocalProfiles.current?.scopeId
    var stories by remember(api, personId, groupId, on, profileId) { mutableStateOf<List<GraphStory>?>(null) }
    LaunchedEffect(api, personId, groupId, on, profileId) {
        if (!on) { stories = emptyList(); return@LaunchedEffect }
        val refreshes = Channel<Unit>(Channel.CONFLATED).apply { trySend(Unit) }
        launch {
            api.client.events.collect {
                if (it.type() in setOf("graph.changed", "graph.stories.changed", "profile.about.changed", "profiles.changed")) {
                    if (it.type() == "profiles.changed") stories = null
                    refreshes.trySend(Unit)
                }
            }
        }
        for (ignored in refreshes) {
            try { stories = api.graphStories(personId, profileId, groupId) } catch (e: Exception) {
                e.rethrowCancellation()
                if (stories == null) stories = emptyList()
            }
            delay(500)
        }
    }
    val nextExpiry = stories?.asSequence()?.map { it.expire }?.filter { it > 0 }?.minOrNull()
    LaunchedEffect(nextExpiry) {
        if (nextExpiry != null) {
            delay((nextExpiry - nowMillis()).coerceAtLeast(0))
            val now = nowMillis()
            stories = stories?.filter { it.expire == 0L || it.expire > now }
        }
    }
    val now = MinuteClock.now
    return if (on) stories?.filter { it.expire == 0L || it.expire > now } else emptyList()
}

/** The ring around a picture of someone with a new status or story (graph.md "Stories and statuses"). */
fun Modifier.storyRing(on: Boolean, unseen: Boolean = true): Modifier {
    if (!on) return this
    val colors = listOf(Color(0xFF25D366), Color(0xFF2AABEE), Color(0xFFD62976), Color(0xFF25D366))
    val brush = Brush.sweepGradient(colors.map { it.copy(alpha = if (unseen) 1f else 0.45f) })
    // Behind the content, so the avatar's network badges and their surface stroke always sit on
    // top of the ring, whatever the badge count (views.md "Avatar badges").
    return drawBehind {
        val stroke = StoryRingWidth.toPx()
        drawCircle(brush, radius = size.minDimension / 2 - stroke / 2, style = Stroke(stroke))
    }.padding(StoryRingInset)
}

internal val StoryRingWidth = 2.5.dp
internal val StoryRingInset = 3.dp

/** Whether a person has a status or story now, for the rings on hub rows and headers. */
@Composable
fun hasStory(personId: Long?): Boolean {
    val g = LocalGraph.current ?: return false
    return g.state == "on" && g.storyPeople.any { it.person.id == personId && it.unseenTs > 0 }
}

/** The profile's stories strip: one thumbnail per status or story, oldest first. */
@Composable
fun GraphStoriesStrip(api: Api, stories: List<GraphStory>, onOpen: (Int) -> Unit) {
    if (stories.isEmpty()) return
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp)) {
        Text("Stories and status", style = MaterialTheme.typography.titleSmall)
        Spacer(Modifier.height(6.dp))
        Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            stories.forEachIndexed { i, s ->
                Column(horizontalAlignment = Alignment.CenterHorizontally, modifier = Modifier.width(72.dp).clickable { onOpen(i) }) {
                    Box(Modifier.size(72.dp, 104.dp).clip(RoundedCornerShape(10.dp)).background(storyColor(s)), contentAlignment = Alignment.Center) {
                        StoryThumb(api, s)
                        Box(Modifier.align(Alignment.TopStart).padding(4.dp)) { NetworkIcon(s.network, 14) }
                    }
                    Text(friendlyTime(s.ts), fontSize = 10.sp, maxLines = 1, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
        }
    }
}

private fun storyColor(s: GraphStory): Color = if (s.network == "telegram") Color(0xFF1F6FA8) else Color(0xFF128C7E)

@Composable
private fun StoryThumb(api: Api, s: GraphStory) {
    if (s.kind == "text" || s.blobRef.isBlank()) {
        Text(s.text.ifBlank { if (s.kind == "text") "" else "Media unavailable" }.take(60), color = Color.White, fontSize = 11.sp, textAlign = TextAlign.Center, maxLines = 5,
            overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(6.dp))
        return
    }
    val img by produceState<ImageBitmap?>(null, s.blobRef) {
        value = runCatching { api.mediaPath("mxc://most.local/${s.blobRef}") }.getOrNull()?.let {
            if (s.kind == "video") decodeVideoFrame(it, 240) else decodeImageFile(it, 240)
        }
    }
    img?.let { Image(it, contentDescription = null, contentScale = ContentScale.Crop, modifier = Modifier.fillMaxSize()) }
    if (s.kind == "video") Text("▶", color = Color.White, fontSize = 20.sp)
}

/** Open stories from the hub strip without opening a chat. Keep the adjacent feeds ready. */
@Composable
internal fun StripStoryViewer(
    api: Api, open: StripStoryOpen, onOpenProfile: (Long) -> Unit, onOpenChat: (Long) -> Unit,
    onMove: (StripStoryOpen) -> Unit, onDismiss: () -> Unit,
) {
    val entry = open.entry
    val profileId = LocalProfiles.current?.scopeId
    val cache = rememberStoryMediaCache(api)
    var emptyFeeds by remember(api, profileId, open.order) { mutableStateOf(emptySet<Long>()) }
    val graph = LocalGraph.current
    val liveIds = graph?.takeIf { it.storiesLive }?.storyPeople?.mapTo(HashSet()) { it.stripId }
    val unavailable = if (liveIds == null) emptyFeeds else emptyFeeds + open.order.map { it.stripId }.filterNot(liveIds::contains)
    val previous = storyNeighbour(open.order, entry.stripId, -1, unavailable)
    val next = storyNeighbour(open.order, entry.stripId, 1, unavailable)
    val feeds = listOfNotNull(previous, entry, next).associate { target ->
        target.stripId to key(target.stripId) { rememberPersonStoryFeed(api, target.person.id, target.groupId) }
    }
    val feedsReady = graph?.state == "on" && LocalProfiles.current?.loaded != false
    LaunchedEffect(feeds, feedsReady) {
        if (feedsReady) emptyFeeds = emptyFeeds + feeds.filterValues { it?.isEmpty() == true }.keys
    }
    val stories = feeds[entry.stripId]
    val available = stories.orEmpty()
    var startKey by remember(entry.stripId, open.key, profileId) { mutableStateOf<String?>(null) }
    LaunchedEffect(available, open) {
        if (stories != null && available.isEmpty() && (open.direction != 0 || startKey != null)) {
            val skipTo = when {
                open.direction < 0 -> previous
                open.direction > 0 -> next
                else -> null
            }
            if (skipTo != null) onMove(open.move(skipTo, open.direction)) else onDismiss()
        } else if (startKey == null) {
            startKey = storyEntryIndex(available, open.key, backwards = open.direction < 0)?.let { available[it].key }
        }
    }
    val start = startKey
    if (start != null && available.isNotEmpty()) {
        val nextStories = next?.let { feeds[it.stripId] }.orEmpty()
        val nextStory = storyEntryIndex(nextStories)?.let(nextStories::get)
        val previousStory = previous?.let { feeds[it.stripId]?.lastOrNull() }
        key(entry.stripId) {
            StoryViewer(api, entry.person.id, entry.person.name, available,
                storyEntryIndex(available, start) ?: 0,
                onOpenProfile = onOpenProfile, onDismiss = onDismiss, onOpenChat = onOpenChat,
                onNextPerson = next?.let { { onMove(open.move(it, 1)) } },
                onPreviousPerson = previous?.let { { onMove(open.move(it, -1)) } },
                nextAuthorStory = nextStory, previousAuthorStory = previousStory, mediaCache = cache,
            )
        }
    } else {
        AlertDialog(onDismissRequest = onDismiss, title = { Text(entry.person.name.ifBlank { "Stories" }) },
            text = { Text(when {
                stories == null || open.direction != 0 && start == null -> "Opening stories…"
                open.key != null -> "This story expired or is unavailable"
                else -> "No stories available"
            }) },
            confirmButton = { TextButton(onClick = onDismiss) { Text("Close") } })
    }
}

/** What tapping a one-person chat's header picture, name or story line opens (views.md "Header"). */
internal enum class ChatHeaderTap { Profile }

/**
 * A one-person chat header always opens the contact profile, which shows the stories, even while
 * the person has an active story (views.md "Header").
 */
@Suppress("UNUSED_PARAMETER")
internal fun chatHeaderTap(hasStory: Boolean): ChatHeaderTap = ChatHeaderTap.Profile

/** Shows the person's active story under the name; the header row it sits in opens the profile. */
@Composable
internal fun ChatStoryLine(api: Api, personId: Long?, name: String, onOpenProfile: (Long) -> Unit) {
    val graph = LocalGraph.current
    val story = graph?.storyPeople?.firstOrNull { it.person.id == personId }
    if (graph?.state == "on" && personId != null && story != null && story.preview.key.isNotBlank()) {
        Text(story.preview.label(), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.clickable(onClickLabel = "View profile") {
                if (chatHeaderTap(hasStory = true) == ChatHeaderTap.Profile) onOpenProfile(personId)
            })
    }
}

/** The ring marks an active story; tapping the picture opens the profile, where the stories are. */
@Composable
fun ChatStoryAvatar(api: Api, personId: Long, name: String, uri: String, network: String = "", onOpenProfile: (Long) -> Unit,
    networks: List<String> = emptyList()) {
    val graph = LocalGraph.current
    val story = if (graph?.state == "on") graph.storyPeople.firstOrNull { it.person.id == personId && it.preview.key.isNotBlank() } else null
    Box(Modifier.storyRing(story != null, story?.unseenTs?.let { it > 0 } == true)
        .clickable(onClickLabel = "View profile") {
            if (chatHeaderTap(hasStory = story != null) == ChatHeaderTap.Profile) onOpenProfile(personId)
        }) {
        Avatar(name, network.ifBlank { networks.firstOrNull().orEmpty() }, uri, api, size = 34, networks = networks)
    }
}

@Composable
internal fun StoryAuthorHeading(name: String, time: String, modifier: Modifier = Modifier, onOpenProfile: (() -> Unit)?) {
    Row(modifier.padding(start = 8.dp), verticalAlignment = Alignment.CenterVertically) {
        val action = if (onOpenProfile != null)
            Modifier.clickable(onClickLabel = "Open contact profile", role = Role.Button, onClick = onOpenProfile) else Modifier
        Box(Modifier.weight(1f, fill = false).then(action).heightIn(min = 48.dp), contentAlignment = Alignment.CenterStart) {
            Text(name.ifBlank { "Contact" }, color = Color.White, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        Text(" · $time", color = Color.White, maxLines = 1)
    }
}

@Composable
internal fun StoryViewer(api: Api, personId: Long, name: String, stories: List<GraphStory>, start: Int,
    onOpenProfile: ((Long) -> Unit)? = null, onDismiss: () -> Unit,
    onNextPerson: (() -> Unit)? = null, onPreviousPerson: (() -> Unit)? = null,
    /** Opens the person's chat from the header's name (views.md "Story viewer header"). */
    onOpenChat: ((Long) -> Unit)? = null,
    /** The person whose chat the viewer was opened in, if any. */
    chatPersonId: Long? = null,
    nextAuthorStory: GraphStory? = null, previousAuthorStory: GraphStory? = null,
    mediaCache: StoryMediaCache? = null,
) {
    if (stories.isEmpty()) {
        LaunchedEffect(Unit) { onDismiss() }
        return
    }
    val profiles = LocalProfiles.current
    val activeProfile = profiles?.active ?: GlobalProfileId
    val profileId = profiles?.scopeId
    val openedProfile = remember { activeProfile to profileId }
    if (openedProfile != (activeProfile to profileId)) {
        LaunchedEffect(activeProfile, profileId) { onDismiss() }
        return
    }
    val currentStories = rememberUpdatedState(stories)
    val pager = rememberPagerState(initialPage = start.coerceIn(0, stories.lastIndex)) { currentStories.value.size }
    val videoPlayback = remember { PhotoVideoPlayback() }
    val cache = mediaCache ?: rememberStoryMediaCache(api)
    val foreground by AppForeground.visible.collectAsState()
    val scope = rememberCoroutineScope()
    val settled = stories.getOrNull(pager.settledPage)
    val receipts = remember { mutableStateMapOf<String, WhatsAppStoryReceiptState>() }
    val presented = remember { mutableSetOf<String>() }
    val autoLoadAttempted = remember { mutableSetOf<String>() }
    val privateViewing = IncognitoState.privacy.storiesPrivate
    var note by remember(settled?.key) { mutableStateOf<String?>(null) }
    var loadingStory by remember(settled?.key) { mutableStateOf(false) }
    val dismissDistance = with(LocalDensity.current) { 80.dp.toPx() }
    // Playback of the current story (graph.md "Stories and statuses"): its bar, the still timer and holds.
    var held by remember { mutableStateOf(false) }
    var restart by remember { mutableStateOf(0) }
    var shownKey by remember { mutableStateOf<String?>(null) }
    var stillElapsed by remember(settled?.key, restart) { mutableStateOf(0L) }
    var videoPosition by remember(settled?.key, restart) { mutableStateOf(0L) }
    var videoDuration by remember(settled?.key, restart) { mutableStateOf(0L) }
    fun loadStory(story: GraphStory) {
        if (loadingStory) return
        loadingStory = true
        scope.launch {
            try {
                api.client.request<Unit>("graph.story.load", buildJsonObject {
                    put("person_id", story.personId)
                    put("key", story.key)
                    if (profileId != null) put("profile_id", profileId)
                })
                note = null
            } catch (e: Exception) {
                e.rethrowCancellation()
                note = "Couldn’t load this story"
            } finally {
                loadingStory = false
            }
        }
    }
    fun requestReceipt(story: GraphStory, automatic: Boolean) {
        if (!story.canMarkSeen || story.stub || story.receiptRequested || receipts[story.key]?.canSubmit == false) return
        receipts[story.key] = WhatsAppStoryReceiptState.Sending
        scope.launch {
            receipts[story.key] = try {
                if (story.network == "whatsapp") api.markWhatsAppStorySeen(story.key, profileId, automatic, activeProfile.takeIf { automatic })
                else {
                    val result = api.graphStorySeen(story.key, profileId, automatic, activeProfile.takeIf { automatic })
                    if (result is JsonObject) storyReceiptState(result) else WhatsAppStoryReceiptState.Submitted
                }
            } catch (e: Exception) {
                e.rethrowCancellation()
                WhatsAppStoryReceiptState.Unconfirmed
            }
        }
    }
    val moveNext by rememberUpdatedState(onNextPerson)
    val movePrevious by rememberUpdatedState(onPreviousPerson)
    val close by rememberUpdatedState(onDismiss)
    fun step(to: StoryStep) {
        when (to) {
            is StoryStep.Item -> if (to.index == pager.currentPage) restart++
                else scope.launch {
                    if (to.index < currentStories.value.size) pager.animateScrollToPage(to.index)
                }
            StoryStep.NextPerson -> moveNext?.invoke() ?: close()
            StoryStep.PreviousPerson -> movePrevious?.invoke()
            StoryStep.Close -> close()
        }
    }
    fun go(next: Boolean) {
        val feed = currentStories.value
        if (pager.isScrollInProgress || feed.getOrNull(pager.settledPage) == null) return
        step(if (next) storyForward(pager.settledPage, feed.size, moveNext != null)
            else storyBackward(pager.settledPage, movePrevious != null))
    }
    Dialog(onDismissRequest = onDismiss, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        val window = LocalWindowInfo.current
        val neighbours = adjacentStories(stories, pager.settledPage, nextAuthorStory, previousAuthorStory)
            .mapNotNull { it.mediaSource() }.distinct()
        val currentMedia = settled?.mediaSource()
        val mayPrepare = foreground && (window.isWindowFocused || platformCapabilities.macSystemSources) && profiles?.loaded != false
        val upcoming = stories.getOrNull(pager.settledPage + 1) ?: nextAuthorStory
        SideEffect {
            cache.interest = if (mayPrepare && settled != null) {
                val next = upcoming?.takeUnless { settled.stub && settled.network == it.network }
                StoryMediaInterest(settled.key, settled.stub, next?.providerPrefetchTarget())
            } else null
        }
        LaunchedEffect(cache, neighbours, currentMedia, mayPrepare) {
            cache.retain(neighbours + listOfNotNull(currentMedia))
            if (mayPrepare) cache.prepare(api, neighbours)
        }
        // Opening a Messenger or Instagram story loads its media from the provider (graph.md).
        val pendingMessengerStory = settled?.takeIf {
            (it.network == "messenger" || it.network == "instagram") && it.stub && !pager.isScrollInProgress &&
                (window.isWindowFocused || platformCapabilities.macSystemSources)
        }
        LaunchedEffect(pendingMessengerStory?.key) {
            pendingMessengerStory?.takeIf { autoLoadAttempted.add(it.key) }?.let { loadStory(it) }
        }
        fun onPresented(story: GraphStory) {
            if ((!window.isWindowFocused && !platformCapabilities.macSystemSources) || pager.isScrollInProgress ||
                currentStories.value.getOrNull(pager.settledPage)?.key != story.key ||
                story.stub || !presented.add(story.key)) return
            val automatic = !IncognitoState.privacy.storiesPrivate && (profiles == null || profiles.loaded)
            if (!story.viewed) scope.launch {
                try { api.graphStoryViewed(story.personId, story.key, profileId, story.groupId) } catch (e: Exception) { e.rethrowCancellation() }
            }
            if (automatic) requestReceipt(story, automatic = true)
        }
        // A still story advances after its time on screen; held or unfocused time does not count.
        val current = stories.getOrNull(pager.settledPage)
        val stillShowing = current != null && current.kind != "video" && shownKey == current.key &&
            !held && !pager.isScrollInProgress && (window.isWindowFocused || platformCapabilities.macSystemSources)
        LaunchedEffect(current?.key, restart, stillShowing) {
            if (!stillShowing) return@LaunchedEffect
            while (stillElapsed < StoryStillMillis) {
                delay(50)
                stillElapsed += 50
            }
            go(next = true)
        }
        Box(Modifier.fillMaxSize().background(Color.Black).pointerInput(dismissDistance) {
            var dy = 0f
            detectVerticalDragGestures(onDragStart = { dy = 0f }, onDragEnd = { if (dy > dismissDistance) close() }) { _, delta -> dy += delta }
        }.pointerInput(dismissDistance) {
            // Swiping sideways moves between people; taps move between one person's stories.
            var dx = 0f
            detectHorizontalDragGestures(onDragStart = { dx = 0f }, onDragEnd = {
                if (dx < -dismissDistance) step(StoryStep.NextPerson.takeIf { moveNext != null } ?: StoryStep.Close)
                else if (dx > dismissDistance && movePrevious != null) step(StoryStep.PreviousPerson)
            }) { _, delta -> dx += delta }
        }) {
            StoryPager(pager, currentStories) { page, story ->
                Box(Modifier.fillMaxSize().background(if (story.kind == "text") storyColor(story) else Color.Black)
                    .pointerInput(page, stories.size) {
                        detectTapGestures(
                            onPress = {
                                // Holding pauses the story and its bar until release.
                                held = true
                                try { tryAwaitRelease() } finally { held = false }
                            },
                            onTap = { at -> go(at.x >= size.width * 0.3f) },
                        )
                    },
                    contentAlignment = Alignment.Center) {
                    // Preserve the native video surface across changes in window focus.
                    val settledPage = page == pager.settledPage && !pager.isScrollInProgress
                    val visible = settledPage && window.isWindowFocused
                    key(if (settledPage) restart else 0) {
                        StoryBody(api, story, visible && !held, videoPlayback, keepVideoMounted = settledPage,
                            preparedMedia = story.mediaSource()?.let(cache::get),
                            onProgress = { position, duration -> if (settledPage) { videoPosition = position; videoDuration = duration } },
                            onEnded = { if (settledPage) go(next = true) },
                        ) {
                            onPresented(story)
                            if (settledPage) shownKey = story.key
                        }
                    }
                }
            }
            val s = stories.getOrNull(pager.currentPage) ?: return@Box
            val receipt = receipts[s.key]
            // The header takes its own taps and holds, so they never step through stories.
            Column(Modifier.fillMaxWidth().align(Alignment.TopStart).background(Color.Black.copy(alpha = 0.45f))
                .pointerInput(Unit) { detectTapGestures { } }.padding(12.dp)) {
                Row(horizontalArrangement = Arrangement.spacedBy(3.dp), modifier = Modifier.fillMaxWidth()) {
                    stories.indices.forEach { i ->
                        val fill = when {
                            i < pager.currentPage -> 1f
                            i > pager.currentPage -> 0f
                            else -> storyProgress(stories[i].kind, stillElapsed, videoPosition, videoDuration)
                        }
                        Box(Modifier.weight(1f).height(3.dp).clip(RoundedCornerShape(2.dp)).background(Color.White.copy(alpha = 0.35f))) {
                            Box(Modifier.fillMaxHeight().fillMaxWidth(fill).background(Color.White))
                        }
                    }
                }
                Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(top = 6.dp)) {
                    NetworkIcon(s.network, 16)
                    val openAuthor: (() -> Unit)? = if (s.personId > 0 && (s.groupId > 0 || s.personId == personId) && profiles?.loaded != false && !pager.isScrollInProgress) {
                        {
                            val current = currentStories.value.getOrNull(pager.settledPage)
                            val sameProfile = openedProfile == ((profiles?.active ?: GlobalProfileId) to profiles?.scopeId)
                            if (sameProfile && profiles?.loaded != false && !pager.isScrollInProgress &&
                                current != null && current.key == s.key && current.personId == s.personId) {
                                val action = storyAuthorAction(s.personId, chatPersonId, onOpenChat != null, onOpenProfile != null)
                                if (action != StoryAuthorAction.None) onDismiss()
                                when (action) {
                                    is StoryAuthorAction.Chat -> onOpenChat?.invoke(action.personId)
                                    is StoryAuthorAction.Profile -> onOpenProfile?.invoke(action.personId)
                                    StoryAuthorAction.Close, StoryAuthorAction.None -> Unit
                                }
                            }
                        }
                    } else null
                    StoryAuthorHeading(s.author.takeIf { s.groupId > 0 } ?: name, friendlyTime(s.ts), Modifier.weight(1f), openAuthor)
                    CloseIconButton(onDismiss, tint = Color.White)
                }
            }
            Column(Modifier.fillMaxWidth().align(Alignment.BottomCenter).background(Color.Black.copy(alpha = 0.45f)).padding(12.dp),
                horizontalAlignment = Alignment.CenterHorizontally) {
                if (s.kind != "text" && s.text.isNotBlank()) Text(s.text, color = Color.White, textAlign = TextAlign.Center)
                Row(verticalAlignment = Alignment.CenterVertically) {
                    val canGoBack = !pager.isScrollInProgress && (pager.currentPage > 0 || onPreviousPerson != null)
                    val canGoNext = !pager.isScrollInProgress && (pager.currentPage < stories.lastIndex || onNextPerson != null)
                    IconButton(onClick = { go(false) }, enabled = canGoBack) {
                        Icon(MenuGlyphs.ArrowLeft, "Previous story", tint = Color.White.copy(alpha = if (canGoBack) 1f else 0.35f))
                    }
                    IconButton(onClick = { go(true) }, enabled = canGoNext) {
                        Icon(MenuGlyphs.ArrowRight, "Next story", tint = Color.White.copy(alpha = if (canGoNext) 1f else 0.35f))
                    }
                }
                if (s.stub) TextButton(enabled = !loadingStory, onClick = { loadStory(s) }) {
                    Text(if (loadingStory) "Loading…" else "Load story", color = Color.White)
                }
                if (privateViewing) {
                    if (s.network != "instagram" && s.canMarkSeen && !s.stub && !s.receiptRequested && (receipt == null || receipt.canSubmit)) {
                        TextButton(onClick = { requestReceipt(s, automatic = false) }) {
                            Text("Mark seen on " + networkLabel(s.network), color = Color.White)
                        }
                    }
                    if (receipt != null) {
                        val network = networkLabel(s.network)
                        val message = if (s.network == "whatsapp") receipt.message else when (receipt) {
                            WhatsAppStoryReceiptState.Sending -> "Sending request to $network…"
                            WhatsAppStoryReceiptState.Submitted -> "Marked seen on $network"
                            WhatsAppStoryReceiptState.AlreadyRequested, WhatsAppStoryReceiptState.Withheld -> receipt.message
                            WhatsAppStoryReceiptState.Disconnected -> "Connect $network before marking this story seen"
                            else -> "Couldn’t confirm the request to $network"
                        }
                        Text(message, color = Color.White, fontSize = 12.sp, textAlign = TextAlign.Center)
                    }
                }
                note?.let { Text(it, color = Color.White, fontSize = 12.sp) }
            }
        }
    }
}

@Composable
internal fun StoryPager(pager: PagerState, stories: State<List<GraphStory>>, content: @Composable (Int, GraphStory) -> Unit) {
    // Pager layout can run during a feed update. Read the same snapshot as the page count,
    // and allow for a layout request for an index that has just disappeared.
    HorizontalPager(
        pager, Modifier.fillMaxSize(),
        key = { index -> stories.value.getOrNull(index)?.key ?: index },
        userScrollEnabled = false,
    ) { page ->
        stories.value.getOrNull(page)?.let { content(page, it) }
    }
}

@Composable
internal fun StoryBody(
    api: Api, story: GraphStory, active: Boolean, videoPlayback: PhotoVideoPlayback,
    keepVideoMounted: Boolean = active, onProgress: ((Long, Long) -> Unit)? = null, onEnded: (() -> Unit)? = null,
    preparedMedia: StoryMedia? = null,
    onPresented: () -> Unit,
) {
    if (story.kind == "text") {
        Text(story.text.ifBlank { "Story text unavailable" }, color = Color.White, fontSize = 26.sp, textAlign = TextAlign.Center,
            modifier = Modifier.verticalScroll(rememberScrollState()).padding(32.dp))
        if (active && story.text.isNotBlank() && !story.stub) LaunchedEffect(story.key) { onPresented() }
        return
    }
    val diagnoseVideo = story.kind == "video"
    if (story.blobRef.isBlank()) {
        if (diagnoseVideo && active) LaunchedEffect(story.key) {
            logStoryVideoFailure(StoryVideoFailure.NoBlob, null, story.mime, null, null)
        }
        Text(if (story.stub) "Story media hasn’t been loaded" else "Story media unavailable", color = Color.White)
        return
    }
    key(api, story.blobRef, story.kind) {
        val resolved = if (preparedMedia != null) preparedMedia else {
            val media by produceState<StoryMedia?>(null) {
                value = resolveStoryMedia(api, StoryMediaSource(story.blobRef, story.kind))
            }
            media
        }
        val path = resolved?.path
        val image = resolved?.image
        val failedLookup = resolved?.lookupFailure
        if (diagnoseVideo && active && failedLookup != null) LaunchedEffect(failedLookup) {
            logStoryVideoFailure(failedLookup, null, story.mime, null, null)
        }
        when {
            resolved == null -> Text("Loading story…", color = Color.White)
            story.kind == "video" && path != null -> if (keepVideoMounted) {
                StoryVideoBody(path, active, videoPlayback, story.mime.takeIf { diagnoseVideo }, onProgress, onEnded, onPresented)
            }
            image != null -> {
                Image(image, contentDescription = story.text, contentScale = ContentScale.Fit, modifier = Modifier.fillMaxSize())
                if (active && !story.stub) LaunchedEffect(story.key, image) { onPresented() }
            }
            else -> Text("Story media unavailable", color = Color.White)
        }
    }
}

@Composable
private fun StoryVideoBody(
    path: String, active: Boolean, videoPlayback: PhotoVideoPlayback, diagnosticMime: String?,
    onProgress: ((Long, Long) -> Unit)?, onEnded: (() -> Unit)?, onPresented: () -> Unit,
) {
    var ready by remember(path) { mutableStateOf<Boolean?>(null) }
    var playerError by remember(path) { mutableStateOf<Pair<Int, Int>?>(null) }
    var diagnosed by remember(path) { mutableStateOf(false) }
    var attempt by remember(path) { mutableStateOf(0) }
    if (active && ready == false && diagnosticMime != null && !diagnosed) {
        LaunchedEffect(path) {
            val error = playerError
            logStoryVideoFailure(
                if (error == null) StoryVideoFailure.FirstFrameTimeout else StoryVideoFailure.NativePlayer,
                path, diagnosticMime, error?.first, error?.second,
            )
            diagnosed = true
        }
    }
    LaunchedEffect(path, active, attempt) {
        if (active && ready == null) {
            delay(10_000)
            if (ready == null) when (storyVideoStall(attempt, playerError != null)) {
                StoryVideoStall.Retry -> attempt++
                StoryVideoStall.Unavailable -> ready = false
            }
        }
    }
    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
        // A new attempt builds a fresh player for the same file.
        if (ready != false) key(attempt) {
            VideoPlayer(path, Modifier.fillMaxSize(), onPlayback = { ok ->
                if (ok || storyVideoStall(attempt, playerError != null) == StoryVideoStall.Unavailable) ready = ok
            }, photoPlayback = videoPlayback, waitForFirstFrame = true, onPresented = onPresented, playing = active,
                onPlayerError = { what, extra -> playerError = what to extra }, onProgress = onProgress, onEnded = onEnded)
        }
        if (ready == null) Text("Loading video…", color = Color.White)
        if (ready == false) Text("Story video unavailable", color = Color.White)
    }
}

/** The profile's Life events (graph.md "Life events"): the 5 newest, with See all. */
@Composable
fun GraphLifeEvents(api: Api, personId: Long, onOpenConversation: (Long, String) -> Unit) {
    val on = LocalGraph.current?.state == "on"
    var events by remember(personId) { mutableStateOf<List<GraphMoment>>(emptyList()) }
    var all by remember { mutableStateOf(false) }
    var why by remember { mutableStateOf<GraphMoment?>(null) }
    val scope = rememberCoroutineScope()
    suspend fun load() { events = if (on) runCatching { api.graphLifeEvents(personId) }.getOrDefault(emptyList()) else emptyList() }
    LaunchedEffect(personId, on) { load() }
    if (events.isEmpty()) return
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp)) {
        Text("Life events", style = MaterialTheme.typography.titleSmall)
        for (m in if (all) events else events.take(5)) {
            Column(Modifier.fillMaxWidth().padding(vertical = 4.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        Text(m.line, style = MaterialTheme.typography.bodyMedium)
                        Text(m.source + " · " + friendlyDay(m.ts), style = MaterialTheme.typography.labelSmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    TextButton(onClick = { why = m }) { Text("Why?") }
                }
                Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                    if (m.pointerUrl.isNotBlank()) TextButton(onClick = { Links.tap(m.pointerUrl) }) { Text("Open in app") }
                    if (m.conversationId != 0L) TextButton(onClick = { onOpenConversation(m.conversationId, "") }) { Text("Open") }
                    for (a in m.actions) {
                        val label = when (a) { "confirm" -> "Confirm"; "reject" -> "Not right"; "dismiss" -> "Dismiss"; else -> a }
                        TextButton(onClick = { scope.launch { runCatching { api.graphAct(m.key, a) }; load() } }) { Text(label) }
                    }
                }
            }
        }
        if (events.size > 5) TextButton(onClick = { all = !all }) { Text(if (all) "Show fewer" else "See all ${events.size}") }
    }
    why?.let { m -> WhyDialog(m.line, m.why, onDismiss = { why = null }) }
}

/**
 * The profile's connections graph (graph.md "Connections" on the profile): the person in the
 * centre, their strongest links around them, line thickness by weight. Tapping someone shows how
 * they are connected, with Open profile to walk on.
 */
@Composable
fun GraphConnectionsGraph(api: Api, personId: Long, name: String, avatar: String, onOpenProfile: (Long) -> Unit, onOpenGraph: () -> Unit) {
    val on = LocalGraph.current?.state == "on"
    val profileId = LocalProfiles.current?.scopeId ?: EverythingProfileId
    var links by remember(api, personId, profileId) { mutableStateOf<List<GraphConnection>>(emptyList()) }
    var pickedId by remember(personId, profileId) { mutableStateOf<Long?>(null) }
    var edit by remember(personId, profileId) { mutableStateOf<ManualConnectionEdit?>(null) }
    var remove by remember(personId, profileId) { mutableStateOf<Pair<GraphPerson, GraphManualRelationship>?>(null) }
    var removing by remember(personId, profileId) { mutableStateOf(false) }
    var error by remember(personId, profileId) { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val refreshes = remember(api, personId, profileId) { Channel<Unit>(Channel.CONFLATED) }
    LaunchedEffect(api, personId, profileId, on) {
        if (!on) {
            links = emptyList()
            return@LaunchedEffect
        }
        refreshes.trySend(Unit)
        launch {
            api.client.events.collect { event ->
                val ids = event.changedAvatarPeople()
                if (event.type() in setOf("graph.changed", "discovery.changed", "people.changed", "profiles.changed") ||
                    (ids.isNotEmpty() && links.any { it.person.id in ids })) {
                    refreshes.trySend(Unit)
                }
            }
        }
        for (ignored in refreshes) {
            try {
                links = api.graphAllConnections(personId, 14, profileId)
            } catch (e: Exception) {
                e.rethrowCancellation()
            }
            delay(300)
        }
    }
    if (!on) return
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp)) {
        if (LocalShowSectionTitle.current) Text("Connections", style = MaterialTheme.typography.titleSmall)
        val forceNodes = remember(links, personId, name, avatar) {
            val maxW = links.maxOfOrNull { it.weight }?.coerceAtLeast(0.1) ?: 1.0
            listOf(ForceNode(personId, name, avatar, group = 0, weight = 1f)) +
                links.map { ForceNode(it.person.id, it.person.name, it.person.avatar, group = 1, weight = (it.weight / maxW).toFloat()) }
        }
        val forceLinks = remember(links, personId) { links.map { ForceLink(personId, it.person.id, it.weight.toFloat()) } }
        ForceGraphView(api, forceNodes, forceLinks, Modifier.fillMaxWidth().height(if (links.isEmpty()) 144.dp else 300.dp),
            pinnedId = personId, pannable = false) { tapped ->
            if (tapped.id != personId) pickedId = tapped.id
        }
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
            TextButton(onClick = { edit = ManualConnectionEdit() }) { Text("Add connection") }
            TextButton(onClick = onOpenGraph) { Text("Open Graph") }
        }
    }
    val selected = links.firstOrNull { it.person.id == pickedId }
    if (selected != null && edit == null && remove == null) {
        AlertDialog(onDismissRequest = { pickedId = null },
            title = { Text("How they're connected") },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Avatar(selected.person.name, "", selected.person.avatar, api, size = 36)
                        Text("${name.substringBefore(' ')} and ${selected.person.name}", style = MaterialTheme.typography.titleSmall)
                    }
                    val inferred = selected.why.filterNot { it.source == AddedByYouConnectionSource }
                    if (inferred.isNotEmpty() || selected.manual.isEmpty()) Text(selected.line, style = MaterialTheme.typography.bodyMedium)
                    for (item in selected.manual) {
                        Column {
                            ConnectionSourceBadge("Added by you")
                            Text(item.label, style = MaterialTheme.typography.bodyMedium)
                            Row {
                                TextButton(onClick = { edit = ManualConnectionEdit(selected.person, item) }) { Text("Edit") }
                                TextButton(onClick = {
                                    error = null
                                    remove = selected.person to item
                                }) { Text("Remove") }
                            }
                        }
                    }
                    for (e in inferred) {
                        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                            if (e.source.isNotBlank()) ConnectionSourceBadge(networkLabel(e.source))
                            Text(e.label, style = MaterialTheme.typography.bodySmall)
                        }
                    }
                    if (inferred.any { it.source == "gphotos" }) GPhotosPersonStrip(api, personId, name, other = selected.person.id)
                }
            },
            confirmButton = { TextButton(onClick = { pickedId = null; onOpenProfile(selected.person.id) }) { Text("Open profile") } },
            dismissButton = { TextButton(onClick = { pickedId = null }) { Text("Close") } })
    }
    edit?.let { draft ->
        GraphConnectionEditor(api, profileId, personId, draft, onDismiss = { edit = null }, onSaved = {
            edit = null
            refreshes.trySend(Unit)
        })
    }
    remove?.let { (person, relationship) ->
        AlertDialog(
            onDismissRequest = { if (!removing) remove = null },
            title = { Text("Remove connection?") },
            text = {
                Text(error ?: relationship.label, color = if (error != null) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurface)
            },
            confirmButton = {
                TextButton(enabled = !removing, onClick = {
                    error = null
                    removing = true
                    scope.launch {
                        try {
                            api.changeGraphConnection(profileId, personId, person.id, relationship.id, "", remove = true)
                            pickedId = null
                            remove = null
                            refreshes.trySend(Unit)
                        } catch (e: Exception) {
                            e.rethrowCancellation()
                            error = e.message ?: "Couldn't remove connection"
                        } finally {
                            removing = false
                        }
                    }
                }) { Text(if (removing) "Removing…" else "Remove") }
            },
            dismissButton = { TextButton(onClick = { remove = null }, enabled = !removing) { Text("Cancel") } },
        )
    }
}

@Composable
internal fun ConnectionSourceBadge(source: String) {
    Surface(shape = RoundedCornerShape(6.dp), color = MaterialTheme.colorScheme.secondaryContainer) {
        Text(source, modifier = Modifier.padding(horizontal = 6.dp, vertical = 2.dp),
            color = MaterialTheme.colorScheme.onSecondaryContainer, style = MaterialTheme.typography.labelSmall)
    }
}
