package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.selection.selectable
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Live locations (location-sharing.md): the live card in chats, and sharing the user's own live
// location where the network keeps one moving.

/** A live location's newest point, as the core folds it onto its start message. */
@Serializable
data class LiveLocation(
    val lat: Double = 0.0,
    val lng: Double = 0.0,
    val updatedTs: Long = 0,
    /** When it ends; 0 when the network does not say. */
    val untilTs: Long = 0,
    val stopped: Boolean = false,
    /** Whether most receives its updates; false where only the start is bridged. */
    val follows: Boolean = false,
)

/** One of the user's running shares; [untilTs] is 0 for a share that runs until the user stops it. */
@Serializable
data class LiveShareInfo(
    val shareId: String = "",
    val conversationId: Long = 0,
    val untilTs: Long = 0,
    val network: String = "",
    val title: String = "",
) {
    fun runningAt(now: Long): Boolean = untilTs <= 0 || untilTs > now
}

/** The longest live location the networks offer: 8 hours. */
const val LiveLongestMs = 8 * 3_600_000L

/** The durations Share live location offers (location-sharing.md "Sending"). */
val LiveDurations: List<Pair<String, Long>> = listOf("15 min" to 15 * 60L, "1 h" to 3600L, "8 h" to 8 * 3600L)

/** The duration of a share that runs until the user stops it. */
const val LiveUntilStopped = 0L

/** The sheet's durations: Until I stop only where the network keeps a live location with no end. */
fun liveDurations(untilStopped: Boolean): List<Pair<String, Long>> =
    if (untilStopped) LiveDurations + ("Until I stop" to LiveUntilStopped) else LiveDurations

/** The warning under Share live location while Incognito is on (location-sharing.md "Sending"). */
const val LiveIncognitoWarning = "Incognito is on. Sharing sends your location to this chat until it ends."

/** When a share ends: "Ends 03:12", or "Until you stop". */
fun liveShareEndLine(untilTs: Long, now: Long): String =
    if (untilTs <= 0) "Until you stop" else "Ends " + timeOfDay(untilTs, now)

/**
 * The ongoing notification's title and text: "Sharing live location with Alice on Telegram" and
 * "Ends 03:12" for one share, "Sharing live location in 2 chats" for several.
 */
fun liveNotificationText(shares: List<LiveShareInfo>, now: Long): Pair<String, String> {
    if (shares.size > 1) return "Sharing live location in ${shares.size} chats" to "Tap to see them or stop"
    val s = shares.firstOrNull() ?: return "Sharing live location" to ""
    val title = buildString {
        append("Sharing live location")
        if (s.title.isNotBlank()) append(" with ").append(s.title)
        if (s.network.isNotBlank()) append(" on ").append(s.network)
    }
    return title to liveShareEndLine(s.untilTs, now)
}

/**
 * How often the phone asks for a new position (battery.md "Live location"): balanced power after
 * 25 m and 30 s; with Battery Saver on or the battery at 15% or below, low power after 100 m and
 * 2 minutes. [batteryPct] below 0 is unknown.
 */
data class LiveCadence(val intervalMs: Long, val distanceM: Float, val lowPower: Boolean)

fun liveCadence(batteryPct: Int, saver: Boolean): LiveCadence =
    if (saver || batteryPct in 0..15) LiveCadence(120_000L, 100f, lowPower = true)
    else LiveCadence(30_000L, 25f, lowPower = false)

/** The heartbeat while still: the core sends one after 5 minutes without a move. */
const val LiveHeartbeatMs = 5 * 60_000L

/** What a live card shows. */
sealed interface LiveCard {
    /** Moving: updated at [updatedTs], ending at [untilTs] (0 unknown). */
    data class Moving(val updatedTs: Long, val untilTs: Long) : LiveCard

    /** Over, with the last known point's time. */
    data class Ended(val lastSeenTs: Long) : LiveCard

    /** Only its start reached most; it moves in [app]. */
    data class InApp(val app: String) : LiveCard

    /** Only its start reached most, and it is surely over by now. */
    data class Shared(val startTs: Long) : LiveCard
}

/** The card state of a live location whose start message is from [itemTs] on [network], at [now]. */
fun liveCardOf(live: LiveLocation, itemTs: Long, network: String, now: Long): LiveCard {
    if (!live.follows) {
        return if (now - itemTs < LiveLongestMs) LiveCard.InApp(networkLabel(network)) else LiveCard.Shared(itemTs)
    }
    val updated = maxOf(live.updatedTs, itemTs)
    val over = live.stopped || (live.untilTs > 0 && now >= live.untilTs) || (live.untilTs <= 0 && now - updated >= LiveLongestMs)
    return if (over) LiveCard.Ended(updated) else LiveCard.Moving(updated, live.untilTs)
}

/** The card's status line: "Live · updated 2 min ago · until 14:30", "Live location ended · last seen 14:32". */
fun liveCardLine(card: LiveCard, now: Long): String = when (card) {
    is LiveCard.Moving -> {
        val ago = friendlyTime(card.updatedTs, now).let { if (it == "now") "just now" else it }
        "Live · updated $ago" + if (card.untilTs > 0) " · until " + timeOfDay(card.untilTs, now) else ""
    }
    is LiveCard.Ended -> "Live location ended · last seen " + timeOfDay(card.lastSeenTs, now)
    is LiveCard.InApp -> "Live · follow it in ${card.app}"
    is LiveCard.Shared -> "Live location · shared " + timeOfDay(card.startTs, now)
}

suspend fun Api.liveStart(conversationId: Long, lat: Double, lng: Double, durationS: Long): LiveShareInfo =
    client.request("live.start", buildJsonObject {
        put("conversation_id", conversationId); put("lat", lat); put("lng", lng); put("duration_s", durationS)
    })

suspend fun Api.liveStop(shareId: String): Unit = client.call("live.stop", buildJsonObject { put("share_id", shareId) }).let { }

suspend fun Api.liveShares(): List<LiveShareInfo> = client.request("live.list")

/** The user's running shares, for the chat's Stop sharing; refreshed when a share starts or stops. */
object LiveShares {
    var running by mutableStateOf<List<LiveShareInfo>>(emptyList())
        private set

    suspend fun refresh(api: Api) {
        running = try { api.liveShares() } catch (e: Exception) { e.rethrowCancellation(); running }
    }

    fun inConversation(conversationId: Long, now: Long): LiveShareInfo? =
        running.firstOrNull { it.conversationId == conversationId && it.runningAt(now) }

    fun active(now: Long): List<LiveShareInfo> = running.filter { it.runningAt(now) }
}

/** Starts and stops the platform's share: its foreground service and notification. */
interface LiveShareRunner {
    fun start(info: LiveShareInfo)
    fun stop(shareId: String)
}

@Composable
expect fun rememberLiveShareRunner(): LiveShareRunner

/**
 * A live location's bubble content: the map at its newest point and the status line, updated in
 * place. [onStop] is set on the user's own running share.
 */
@Composable
fun LiveLocationCard(item: Item, live: LiveLocation, network: String, onStop: (() -> Unit)?) {
    val services = rememberDeviceServices()
    val open = rememberUrlOpener {}
    val now = MinuteClock.now
    val card = liveCardOf(live, item.ts, network, now)
    val moving = card is LiveCard.Moving
    Column(Modifier.clickable { open(geoLink(live.lat, live.lng, "")) }) {
        MapView(MapCamera(live.lat, live.lng, 15), services, Modifier.fillMaxWidth().height(150.dp))
        Text(liveCardLine(card, now), style = MaterialTheme.typography.bodyMedium, maxLines = 2, overflow = TextOverflow.Ellipsis,
            color = if (moving) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant,
            fontWeight = if (moving) FontWeight.SemiBold else FontWeight.Normal,
            modifier = Modifier.padding(start = 10.dp, end = 10.dp, top = 6.dp))
        if (onStop != null && moving) {
            TextButton(onClick = onStop, modifier = Modifier.padding(start = 2.dp)) { Text("Stop sharing") }
        }
    }
}

/** The card for a bubble: the user's own running share in this chat gets Stop sharing. */
@Composable
fun LiveLocationBubble(api: Api, item: Item, live: LiveLocation) {
    val runner = rememberLiveShareRunner()
    val scope = rememberCoroutineScope()
    if (item.fromMe) androidx.compose.runtime.LaunchedEffect(item.id) { LiveShares.refresh(api) }
    val share = if (item.fromMe) LiveShares.inConversation(item.conversationId, MinuteClock.now) else null
    LiveLocationCard(item, live, item.accountId.substringBefore(':'), onStop = share?.let { s ->
        {
            scope.launch {
                runner.stop(s.shareId)
                runCatching { api.liveStop(s.shareId) }
                LiveShares.refresh(api)
            }
        }
    })
}

/**
 * Sharing live location (location-sharing.md "Sending"): every running share with its chat,
 * network and end, each with Stop, and Stop all. Opened from the notification and from More.
 */
@OptIn(androidx.compose.material3.ExperimentalMaterial3Api::class)
@Composable
fun LiveSharesScreen(api: Api, onBack: () -> Unit) {
    val runner = rememberLiveShareRunner()
    val scope = rememberCoroutineScope()
    var busy by remember { mutableStateOf(false) }
    androidx.compose.runtime.LaunchedEffect(Unit) {
        while (true) {
            LiveShares.refresh(api)
            kotlinx.coroutines.delay(15_000)
        }
    }
    val now = MinuteClock.now
    val shares = LiveShares.active(now)
    fun stop(ids: List<String>) {
        busy = true
        scope.launch {
            for (id in ids) {
                runner.stop(id)
                runCatching { api.liveStop(id) }
            }
            LiveShares.refresh(api)
            busy = false
        }
    }
    androidx.compose.material3.Scaffold(topBar = {
        androidx.compose.material3.TopAppBar(
            title = { Text("Sharing live location") },
            navigationIcon = { BackIconButton(onBack) },
            actions = {
                if (shares.size > 1) TextButton(enabled = !busy, onClick = { stop(shares.map { it.shareId }) }) { Text("Stop all") }
            },
        )
    }) { pad ->
        Column(Modifier.padding(pad).padding(horizontal = 16.dp)) {
            if (shares.isEmpty()) {
                Text("You are not sharing your live location.", style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(vertical = 16.dp))
            }
            for (s in shares) {
                Row(Modifier.fillMaxWidth().padding(vertical = 10.dp), verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        Text(s.title.ifBlank { "Chat" }, style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        Text(listOf(s.network, liveShareEndLine(s.untilTs, now)).filter { it.isNotBlank() }.joinToString(" · "),
                            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    TextButton(enabled = !busy, onClick = { stop(listOf(s.shareId)) }) { Text("Stop") }
                }
            }
        }
    }
}
