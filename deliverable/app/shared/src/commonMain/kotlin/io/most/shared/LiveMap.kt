package io.most.shared

import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.math.roundToInt

// People's live positions on the Map, each with a live ring while it moves (location-sharing.md
// "On the Map"). Drawn over the map but outside its share frame, so a shared picture of the Map
// never shows where anyone is right now.

/** A person's active live location, from live.map. */
@Serializable
data class LivePosition(
    val personId: Long = 0,
    val name: String = "",
    val avatar: String = "",
    val lat: Double = 0.0,
    val lng: Double = 0.0,
    val updatedTs: Long = 0,
    val untilTs: Long = 0,
    val conversationId: Long = 0,
    val nativeId: String = "",
)

suspend fun Api.liveMap(profile: String?): List<LivePosition> =
    client.request("live.map", buildJsonObject { if (profile != null) put("profile", profile) })

/** How often the Map re-reads live positions while it is on screen; nothing runs off screen. */
const val LiveMapRefreshMs = 30_000L

/** The live positions of the current profile, re-read while the Map is on screen. */
@Composable
fun rememberLivePositions(api: Api, enabled: Boolean = true): List<LivePosition> {
    val profile = LocalProfiles.current?.scopeId
    var list by remember(api, profile) { mutableStateOf<List<LivePosition>>(emptyList()) }
    LaunchedEffect(api, profile, enabled) {
        if (!enabled) return@LaunchedEffect
        val refresh = Channel<Unit>(Channel.CONFLATED)
        launch {
            api.client.events.collect { event ->
                val ids = event.changedAvatarPeople()
                if (event.type() == "discovery.changed" || (ids.isNotEmpty() && list.any { it.personId in ids })) {
                    refresh.trySend(Unit)
                }
            }
        }
        launch {
            while (true) {
                AppForeground.await()
                refresh.trySend(Unit)
                delay(LiveMapRefreshMs)
            }
        }
        for (u in refresh) {
            list = try { api.liveMap(profile) } catch (e: Exception) { e.rethrowCancellation(); list }
        }
    }
    return list
}

/** The live rings over a map at [camera]; tapping one opens the person. */
@Composable
fun LiveRingsOverlay(api: Api, live: List<LivePosition>, camera: GeoCamera, onPerson: (Long) -> Unit, modifier: Modifier = Modifier) {
    if (live.isEmpty()) return
    val tilePx = with(LocalDensity.current) { 256.dp.toPx().toDouble() }
    val face = 34.dp
    val facePx = with(LocalDensity.current) { face.toPx() }
    val reduced = rememberReducedMotion()
    val pulse = if (reduced) 0.5f else rememberInfiniteTransition().animateFloat(0f, 1f,
        infiniteRepeatable(tween(1600), RepeatMode.Restart)).value
    val ring = MaterialTheme.colorScheme.primary
    BoxWithConstraints(modifier.fillMaxSize()) {
        val w = with(LocalDensity.current) { maxWidth.toPx().toDouble() }
        val h = with(LocalDensity.current) { maxHeight.toPx().toDouble() }
        val proj = MapProjection(camera, tilePx, w, h)
        for (p in live) {
            val (x, y) = proj.point(p.lat, p.lng)
            if (x < -facePx || y < -facePx || x > w + facePx || y > h + facePx) continue
            androidx.compose.runtime.key(p.personId) {
                Box(Modifier.offset { IntOffset((x - facePx).roundToInt(), (y - facePx).roundToInt()) }.size(face * 2)
                    .clickable { onPerson(p.personId) }, contentAlignment = Alignment.Center) {
                    Canvas(Modifier.fillMaxSize()) {
                        val r = size.minDimension / 2
                        drawCircle(ring.copy(alpha = 0.45f * (1f - pulse)), r * (0.55f + 0.45f * pulse), style = Stroke(3.dp.toPx()))
                        drawCircle(ring, facePx / 2 + 2.5.dp.toPx(), style = Stroke(2.5.dp.toPx()))
                    }
                    LiveFace(api, p, face)
                }
            }
        }
    }
}

@Composable
private fun LiveFace(api: Api, p: LivePosition, size: androidx.compose.ui.unit.Dp) {
    val img by produceState<androidx.compose.ui.graphics.ImageBitmap?>(null, p.avatar) { value = avatarBitmap(api, p.avatar, 96) }
    val bmp = img
    if (bmp != null) {
        Image(bmp, contentDescription = p.name, modifier = Modifier.size(size).clip(CircleShape))
    } else {
        Box(Modifier.size(size).clip(CircleShape).background(forceGroupColour(p.personId)), contentAlignment = Alignment.Center) {
            val letter = avatarLetter(p.name)
            Text(letter, color = Color.White, fontSize = if (letter.length > 1) 8.sp else 14.sp,
                fontWeight = FontWeight.Bold, maxLines = 1, softWrap = false)
        }
    }
}

// The rail's live indicator (views.md "Channel rail", graph.md "Map"): while anyone shares a live
// location with the user, the Map entry carries a small green live dot.

/** A live share ends this long after its last update when it has no end time (the core's rule). */
const val LiveMaxDurationMs = 8L * 3600_000

/** When a live position stops counting: its end time, else its last update plus the longest share. */
fun liveEndsAt(p: LivePosition): Long = if (p.untilTs > 0) p.untilTs else p.updatedTs + LiveMaxDurationMs

/** How many people share a live location with the user at [now]. */
fun liveSharingCount(live: List<LivePosition>, now: Long): Int = live.count { liveEndsAt(it) > now }

/** When the count next drops by time alone (the soonest end still ahead), or 0 when nothing is live. */
fun liveNextEnd(live: List<LivePosition>, now: Long): Long = live.map { liveEndsAt(it) }.filter { it > now }.minOrNull() ?: 0L

/** The Map entry's name in the rail's labels stage: "Map · 2 live" while anyone shares, else "Map". */
fun railMapLabel(liveCount: Int): String = if (liveCount > 0) "Map · $liveCount live" else "Map"

/** Whether a core event may start or end a live share: a live card added, or any message changed. */
fun liveEventMatters(type: String, item: JsonObject?): Boolean = when (type) {
    "item.changed", "conversation.removed", "conversation.deleted", "profiles.changed" -> true
    "item.added" -> item?.get("live") != null
    else -> false
}

/**
 * How many people share a live location with the user in the current profile, kept current: read
 * again when a message may have started, updated or stopped a share (at most every two seconds),
 * and when the soonest share ends. Nothing is read while [enabled] is false.
 */
@Composable
fun rememberLiveSharingCount(api: Api, enabled: Boolean): Int {
    val profile = LocalProfiles.current?.scopeId
    var live by remember { mutableStateOf<List<LivePosition>>(emptyList()) }
    var now by remember { mutableStateOf(nowMillis()) }
    LaunchedEffect(api, profile, enabled) {
        if (!enabled) { live = emptyList(); return@LaunchedEffect }
        val refresh = Channel<Unit>(Channel.CONFLATED)
        launch { api.client.events.collect { e ->
            if (e.type() == "discovery.changed" || liveEventMatters(e.type(), e["item"] as? JsonObject)) refresh.trySend(Unit)
        } }
        refresh.trySend(Unit)
        for (u in refresh) {
            live = try { api.liveMap(profile) } catch (e: Exception) { e.rethrowCancellation(); live }
            now = nowMillis()
            delay(2000)
        }
    }
    // A share that ends by time takes the dot away without any event.
    val next = liveNextEnd(live, now)
    LaunchedEffect(next) {
        if (next > 0) { delay((next - nowMillis()).coerceAtLeast(0) + 500); now = nowMillis() }
    }
    return liveSharingCount(live, now)
}

/** The rail's green live dot; a gently pulsing ring around it unless motion is reduced. */
@Composable
fun RailLiveDot(modifier: Modifier = Modifier) {
    val reduced = rememberReducedMotion()
    val pulse = if (reduced) 0f else rememberInfiniteTransition(label = "live").animateFloat(0f, 1f,
        infiniteRepeatable(tween(1800), RepeatMode.Restart), label = "live").value
    val edge = MaterialTheme.colorScheme.surfaceContainer
    Canvas(modifier.size(16.dp)) {
        val r = 4.dp.toPx()
        if (!reduced) drawCircle(LiveGreen.copy(alpha = 0.5f * (1f - pulse)), r + 3.5.dp.toPx() * pulse, style = Stroke(1.5.dp.toPx()))
        drawCircle(edge, r + 1.5.dp.toPx())
        drawCircle(LiveGreen, r)
    }
}

/** The live indicator's green, the same in light and dark themes. */
val LiveGreen = Color(0xFF2EA043)
