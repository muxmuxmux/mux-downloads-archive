package io.most.shared

import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.snap
import androidx.compose.animation.core.spring
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.Channel.Factory.CONFLATED
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.launch
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

// Tracking (tracking.md): deliveries, flights and bookings found in the user's emails and texts, one
// chat per item with a status card at its top. The core does the finding; the UI shows the card, the
// updates, the rail entry and the settings.

/** Tracking's network; its one account is "tracking:device". */
const val TrackingNetwork = "tracking"

/** The event the core sends when a card, the active count or the status changes. */
const val TrackingChangedEvent = "tracking.changed"

/** The rail's Tracking entry, after Quick Share (tracking.md "What the user sees"). */
val TrackingChannel = RailChannel("net:$TrackingNetwork", "Tracking", TrackingNetwork)

// ---- the core's answers ----

/** The backfill's state ("done", "running", "pending", "off") and its last result. */
@Serializable
data class TrackingBackfill(
    val state: String = "off",
    val emails: Int = 0,
    val texts: Int = 0,
    val created: Int = 0,
    val linked: Int = 0,
    val finishedTs: Long = 0,
    /** What the server lookback matched and stored (tracking.md "Lookback"). */
    val lookbackMatched: Int = 0,
    val lookbackStored: Int = 0,
)

/** One live-update service: whether its key is set (never the key), the month's usage and budget. */
@Serializable
data class TrackingService(
    val id: String = "",
    val name: String = "",
    /** "deliveries" or "flights". */
    @SerialName("for") val forWhat: String = "",
    val hasKey: Boolean = false,
    val used: Int = 0,
    val budget: Int = 0,
    val month: String = "",
    val error: String = "",
    val free: String = "",
    val keyHelp: String = "",
    val httpOnly: Boolean = false,
)

/** tracking.status: the settings, the active count and the backfill (tracking.md "Core API"). */
@Serializable
data class TrackingStatus(
    val enabled: Boolean = false,
    val active: Int = 0,
    val deliveries: Int = 0,
    val flights: Int = 0,
    val rides: Int = 0,
    val other: Int = 0,
    val backfill: TrackingBackfill = TrackingBackfill(),
    val checkinReminder: Boolean = true,
    val leaveReminder: Boolean = false,
    val leaveMinutes: Int = 180,
    val deliveryService: String = "off",
    val flightService: String = "off",
    val services: List<TrackingService> = emptyList(),
    /** How far back the server lookback and the backfill read, in days (tracking.md "Lookback"). */
    val lookbackDays: Int = 730,
    val pickupReminder: Boolean = false,
    val returnReminder: Boolean = false,
    /** Reminds 15 minutes before a scheduled ride; off by default. */
    val rideReminder: Boolean = false,
    /** Lists the emails and texts of tracking chats in the inbox too; off folds them in. */
    val showTrackedSeparately: Boolean = false,
    /** Reminds three days before an order's return window closes; off by default (shopping.md). */
    val returnWindowReminder: Boolean = false,
    /** Keeps price-drop alerts as Price watch items; off by default (shopping.md). */
    val priceWatch: Boolean = false,
    /** Fetches shop emails' remote product pictures for order chats; off by default (shopping.md "Chat pictures"). */
    val productPictures: Boolean = false,
    /** The Android Live Update switches (tracking.md "Android Live Updates"): deliveries and flights on, rides off. */
    val liveUpdates: Boolean = true,
    val liveDeliveries: Boolean = true,
    val liveFlights: Boolean = true,
    val liveRides: Boolean = false,
)

/** A label and value of the card, with Copy when [copy] (tracking numbers, booking codes). */
@Serializable
data class TrackingRow(val label: String = "", val value: String = "", val copy: Boolean = false)

/** A button of the card; [kind] is "track", "checkin", "manage" or "other". */
@Serializable
data class TrackingLink(val label: String = "", val url: String = "", val kind: String = "other")

/** One leg of a flight, train or bus. */
@Serializable
data class TrackingSegment(
    val fromCode: String = "",
    val fromName: String = "",
    val fromDetail: String = "",
    val toCode: String = "",
    val toName: String = "",
    val toDetail: String = "",
    val depart: String = "",
    val departNote: String = "",
    val arrive: String = "",
    val arriveNote: String = "",
)

/** A boarding pass or ticket barcode: [format] is "qr", "aztec", "pdf417" or "code128". */
@Serializable
data class TrackingBarcode(val format: String = "", val data: String = "")

/** The collapsed card's parts, as the core words them (tracking.md "Collapsed and expanded"). */
@Serializable
data class TrackingBrief(
    val lead: String = "",
    val status: String = "",
    val `when`: String = "",
    val extra: String = "",
    /** A delivery's stage reached, 0 to 1. */
    val progress: Double = 0.0,
    val copyValue: String = "",
    val copyLabel: String = "",
    val trackUrl: String = "",
    val trackLabel: String = "",
    /** Flights: departure and arrival instants (ms, estimated when known), delay, gate change, check-in window. */
    val departTs: Long = 0,
    val arriveTs: Long = 0,
    val delayMin: Int = 0,
    val gateChanged: Boolean = false,
    val checkinHours: Int = 0,
    /** A delivery's stage on the mini stage graph, -1 off it. */
    val stage: Int = -1,
)

/** One row of a trip's itinerary: a flight, stay or rental, opening its own chat. */
@Serializable
data class TripLeg(val conversationId: Long = 0, val kind: String = "", val `when`: String = "", val what: String = "",
    val code: String = "", val status: String = "", val tone: String = "neutral")

/** Another chat of the same trip. */
@Serializable
data class TrackingTripLink(val conversationId: Long = 0, val title: String = "")

/** tracking.card: the status card at the top of a tracking chat (tracking.md "Status card"). */
@Serializable
data class TrackingCard(
    val conversationId: Long = 0,
    /** delivery, flight, lodging, car, train, bus, event or restaurant. */
    val kind: String = "",
    val title: String = "",
    val status: String = "",
    val statusLabel: String = "",
    /** neutral, good, warn or bad. */
    val tone: String = "neutral",
    /** A delivery's stages; empty for anything else. */
    val stages: List<String> = emptyList(),
    /** The current stage's index, -1 without a stage bar. */
    val stage: Int = -1,
    val rows: List<TrackingRow> = emptyList(),
    val links: List<TrackingLink> = emptyList(),
    val segments: List<TrackingSegment> = emptyList(),
    val barcode: TrackingBarcode? = null,
    val trip: List<TrackingTripLink> = emptyList(),
    /** The trip it is part of, such as "Trip to Vienna, Aug 2026". */
    val tripTitle: String = "",
    /** That trip's own chat, 0 for none. */
    val tripConversationId: Long = 0,
    /** A trip card's itinerary: each flight, stay and rental. */
    val legs: List<TripLeg> = emptyList(),
    /** The collapsed card's one line, in parts. */
    val brief: TrackingBrief = TrackingBrief(),
    /** A carrier's notice joined this delivery by weak signals; the card offers Split. */
    val groupedAutomatically: Boolean = false,
    /** A delivery's order chat, 0 for none (shopping.md "Orders"). */
    val orderConversationId: Long = 0,
    /** An order's return-by instant (epoch ms), 0 for none; [returnEstimated] when it is the store's usual window. */
    val returnBy: Long = 0,
    val returnEstimated: Boolean = false,
    /** The email thread of a seller's or listing's latest message, for Reply by email; 0 for none. */
    val replyConversationId: Long = 0,
    val canRefresh: Boolean = false,
    val serviceNote: String = "",
    /** Delivered only because the user marked it so (tracking.md "Delivery", Mark delivered). */
    val markedDelivered: Boolean = false,
    /** An active delivery not yet delivered or cancelled: the menu offers Mark delivered. */
    val canMarkDelivered: Boolean = false,
)

/** The payload of a "tracking" item: one update and where it came from. */
@Serializable
data class TrackingUpdate(
    /** email, sms, service or reminder. */
    val source: String = "",
    val sourceItemId: Long = 0,
    val sourceConversationId: Long = 0,
    val sourceNativeId: String = "",
    val network: String = "",
    val sender: String = "",
    val subject: String = "",
    /** False for a finding that did not pass the authentication gate; null when not said. */
    val authenticated: Boolean? = null,
    /** markup, rules or "". */
    val method: String = "",
    val status: String = "",
    val statusLabel: String = "",
    val text: String = "",
    val place: String = "",
)

// ---- the core API ----

suspend fun Api.trackingStatus(): TrackingStatus = client.request("tracking.status")

/** Changes any of Tracking's settings; null leaves a setting as it is. */
suspend fun Api.trackingSet(
    enabled: Boolean? = null,
    deliveryService: String? = null,
    flightService: String? = null,
    checkinReminder: Boolean? = null,
    leaveReminder: Boolean? = null,
    leaveMinutes: Int? = null,
    budgets: Map<String, Int>? = null,
    lookbackDays: Int? = null,
    pickupReminder: Boolean? = null,
    returnReminder: Boolean? = null,
    showTrackedSeparately: Boolean? = null,
    rideReminder: Boolean? = null,
    returnWindowReminder: Boolean? = null,
    priceWatch: Boolean? = null,
    productPictures: Boolean? = null,
    liveUpdates: Boolean? = null,
    liveDeliveries: Boolean? = null,
    liveFlights: Boolean? = null,
    liveRides: Boolean? = null,
): TrackingStatus = client.request("tracking.set", buildJsonObject {
    productPictures?.let { put("product_pictures", it) }
    liveUpdates?.let { put("live_updates", it) }
    liveDeliveries?.let { put("live_deliveries", it) }
    liveFlights?.let { put("live_flights", it) }
    liveRides?.let { put("live_rides", it) }
    rideReminder?.let { put("ride_reminder", it) }
    returnWindowReminder?.let { put("return_window_reminder", it) }
    priceWatch?.let { put("price_watch", it) }
    showTrackedSeparately?.let { put("show_tracked_separately", it) }
    pickupReminder?.let { put("pickup_reminder", it) }
    returnReminder?.let { put("return_reminder", it) }
    lookbackDays?.let { put("lookback_days", it) }
    enabled?.let { put("enabled", it) }
    deliveryService?.let { put("delivery_service", it) }
    flightService?.let { put("flight_service", it) }
    checkinReminder?.let { put("checkin_reminder", it) }
    leaveReminder?.let { put("leave_reminder", it) }
    leaveMinutes?.let { put("leave_minutes", it) }
    budgets?.let { b -> put("budgets", buildJsonObject { for ((k, v) in b) put(k, v) }) }
})

/** Stores a service's API key; an empty [key] deletes it. */
suspend fun Api.trackingSetKey(service: String, key: String): TrackingStatus =
    client.request("tracking.set_key", buildJsonObject { put("service", service); put("key", key) })

/** Runs the backfill again. */
suspend fun Api.trackingRescan(): TrackingStatus = client.request("tracking.rescan")

/** The status card of a tracking chat, or null when it has none. */
suspend fun Api.trackingCard(conversationId: Long): TrackingCard? =
    client.request("tracking.card", buildJsonObject { put("conversation_id", conversationId) })

/**
 * Marks a delivery Delivered as the user's own statement, when no message says it arrived, and
 * answers the new card (tracking.md "Delivery", Mark delivered).
 */
suspend fun Api.trackingMarkDelivered(conversationId: Long): TrackingCard? =
    client.request("tracking.mark_delivered", buildJsonObject { put("conversation_id", conversationId) })

/** Polls the chat's live-update service now, within the budget, and answers the new card. */
suspend fun Api.trackingRefresh(conversationId: Long): TrackingCard? =
    client.request("tracking.refresh", buildJsonObject { put("conversation_id", conversationId) })

// ---- pure helpers ----

/** Where a stage sits relative to the current one on a delivery's stage bar. */
enum class StageState { Done, Current, Upcoming }

/** The state of stage [index] when [current] is the current stage's index. */
fun stageState(index: Int, current: Int): StageState = when {
    index < current -> StageState.Done
    index == current -> StageState.Current
    else -> StageState.Upcoming
}

/** Every stage's state on the card's bar; empty when the card has no bar. */
fun stageStates(card: TrackingCard): List<StageState> =
    if (card.stages.isEmpty()) emptyList() else card.stages.indices.map { stageState(it, card.stage) }

/** The tone of a card's status label. */
enum class TrackingTone { Neutral, Good, Warn, Bad }

/** The tone the core names; anything unknown is neutral. */
fun trackingTone(tone: String): TrackingTone = when (tone.lowercase()) {
    "good" -> TrackingTone.Good
    "warn" -> TrackingTone.Warn
    "bad" -> TrackingTone.Bad
    else -> TrackingTone.Neutral
}

/** A tracking item's update, or null for any other item or an unreadable payload. */
fun Item.trackingUpdate(): TrackingUpdate? {
    if (kind != "tracking") return null
    val p = payload as? JsonObject ?: return null
    return runCatching { MostJson.decodeFromJsonElement<TrackingUpdate>(p) }.getOrNull()
}

/** The action that opens an update's source: "Open email", "Open text", or null without one. */
fun trackingSourceAction(u: TrackingUpdate): String? {
    if (u.sourceConversationId <= 0) return null
    return when (u.source) {
        "email" -> "Open email"
        "sms" -> "Open text"
        else -> null
    }
}

/** The backfill's last result, or what it is doing (tracking.md "Backfill"). */
fun trackingBackfillLine(b: TrackingBackfill): String = when (b.state) {
    "running" -> "Reading…"
    "pending" -> "Waiting to read…"
    "done" -> {
        val read = "Read ${plural(b.emails, "email")} and ${plural(b.texts, "text")}"
        val linked = if (b.linked > 0) ", ${b.linked} linked" else ""
        val lookback = if (b.lookbackMatched > 0) " · found ${b.lookbackMatched} older on the server, ${b.lookbackStored} new" else ""
        "$read: ${b.created} created$linked$lookback"
    }
    else -> "Not read yet"
}

private fun plural(n: Int, word: String) = "$n $word" + if (n == 1) "" else "s"

/** A service's usage this month: "3 / 50 this month". */
fun trackingUsageLine(s: TrackingService): String = "${s.used} / ${s.budget} this month"

/** The lead times offered for Leave for the airport, in minutes. */
val TrackingLeadMinutes = listOf(120, 180, 240)

/** The choices for a kind of live update: Off, then its services. */
fun trackingServiceChoices(status: TrackingStatus, forWhat: String): List<Pair<String, String>> {
    val known = status.services.filter { it.forWhat == forWhat }.map { it.id to it.name.ifBlank { it.id } }
    val fallback = if (forWhat == "flights") listOf("aviationstack" to "AviationStack", "aeroapi" to "AeroAPI")
    else listOf("aftership" to "AfterShip", "ship24" to "Ship24")
    return listOf("off" to "Off") + known.ifEmpty { fallback }
}

// ---- the chat's card ----

/** The tone's colour, readable in light and dark themes. */
@Composable
fun trackingToneColour(tone: TrackingTone): Color = when (tone) {
    TrackingTone.Good -> Color(0xFF43A047)
    TrackingTone.Warn -> Color(0xFFF57C00)
    TrackingTone.Bad -> MaterialTheme.colorScheme.error
    TrackingTone.Neutral -> MaterialTheme.colorScheme.primary
}

/** The card of a tracking chat, kept current, and its Refresh. */
class TrackingCardState internal constructor(private val api: Api, private val scope: CoroutineScope) {
    var card by mutableStateOf<TrackingCard?>(null)
        internal set
    var refreshing by mutableStateOf(false)
        private set

    /** Mark delivered, on the user's tap. */
    fun markDelivered(conversationId: Long, onError: (String?) -> Unit) {
        scope.launch {
            try {
                api.trackingMarkDelivered(conversationId)?.let { card = it }
                onError(null)
            } catch (e: Exception) {
                e.rethrowCancellation(); onError(e.message)
            }
        }
    }

    /** One live poll, on the user's tap. */
    fun refresh(conversationId: Long, onError: (String?) -> Unit) {
        refreshing = true
        scope.launch {
            try {
                api.trackingRefresh(conversationId)?.let { card = it }
                onError(null)
            } catch (e: Exception) {
                e.rethrowCancellation(); onError(e.message)
            }
            refreshing = false
        }
    }
}

/** The status card of [conv] while it is a tracking chat, read again on its changes and on tracking.changed. */
@Composable
fun rememberTrackingCard(api: Api, conv: Conversation?): TrackingCardState {
    val scope = rememberCoroutineScope()
    val state = remember(api, conv?.id) { TrackingCardState(api, scope) }
    val id = conv?.id
    val tracking = conv?.network == TrackingNetwork
    LaunchedEffect(state, tracking) {
        if (!tracking || id == null) return@LaunchedEffect
        val reload = Channel<Unit>(CONFLATED)
        launch { api.client.events.collect { if (it.type() == TrackingChangedEvent) reload.trySend(Unit) } }
        reload.trySend(Unit)
        reload.receiveAsFlow().collect {
            state.card = try { api.trackingCard(id) } catch (e: Exception) { e.rethrowCancellation(); state.card }
            delay(300)
        }
    }
    // A new item or title in the chat may change the card too.
    LaunchedEffect(state, tracking, conv?.lastActivityTs, conv?.title) {
        if (tracking && id != null && state.card != null) {
            state.card = try { api.trackingCard(id) } catch (e: Exception) { e.rethrowCancellation(); state.card }
        }
    }
    return state
}

/**
 * The header menu's Refresh, only while the chat's service can poll, and Mark delivered on a delivery
 * not yet delivered (tracking.md "What the user sees").
 */
@Composable
fun TrackingMenuItems(state: TrackingCardState, conv: Conversation?, dismiss: () -> Unit, onError: (String?) -> Unit) {
    if (conv?.network != TrackingNetwork) return
    val card = state.card ?: return
    if (card.canRefresh) DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Refresh), text = { Text("Refresh") }, enabled = !state.refreshing,
        onClick = { dismiss(); state.refresh(conv.id, onError) })
    if (card.canMarkDelivered) DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Check), text = { Text("Mark delivered") },
        onClick = { dismiss(); state.markDelivered(conv.id, onError) })
}

/**
 * The status card at the top of a tracking chat (tracking.md "Status card"): the status in its tone,
 * a delivery's stage bar, the rows with Copy, the legs, the links, the barcode, the trip and where
 * live updates come from. Tapping its head folds it to that one line.
 */
@Composable
fun TrackingStatusCard(card: TrackingCard, onOpenConversation: (Long) -> Unit, modifier: Modifier = Modifier, embedded: Boolean = false,
    /** Undoes an automatic grouping (tracking.md "Merging"); null hides Split. */
    onSplit: (() -> Unit)? = null) {
    var expanded by androidx.compose.runtime.saveable.rememberSaveable(card.conversationId) { mutableStateOf(true) }
    val tone = trackingTone(card.tone)
    Surface(modifier.fillMaxWidth().padding(horizontal = if (embedded) 0.dp else 8.dp, vertical = if (embedded) 0.dp else 4.dp),
        shape = RoundedCornerShape(12.dp), color = if (embedded) Color.Transparent else MaterialTheme.colorScheme.surfaceContainerHigh) {
        Column(Modifier.padding(horizontal = 12.dp, vertical = 8.dp)) {
            if (!embedded) Row(Modifier.fillMaxWidth().clickable { expanded = !expanded }, verticalAlignment = Alignment.CenterVertically) {
                Text(card.statusLabel.ifBlank { card.status.ifBlank { "Tracking" } }, color = trackingToneColour(tone),
                    fontWeight = FontWeight.SemiBold, style = MaterialTheme.typography.titleSmall, modifier = Modifier.weight(1f))
                Text(if (expanded) "▾" else "▸", color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            if (!expanded && !embedded) return@Column
            Column(if (embedded) Modifier else Modifier.heightIn(max = 360.dp).verticalScroll(rememberScrollState())) {
                if (card.groupedAutomatically && onSplit != null) Row(verticalAlignment = Alignment.CenterVertically) {
                    Text("Grouped automatically", style = MaterialTheme.typography.labelMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.weight(1f))
                    TextButton(onClick = onSplit) { Text("Split") }
                }
                if (card.stages.isNotEmpty()) TrackingStageBar(card.stages, card.stage, tone, Modifier.padding(vertical = 8.dp))
                for (s in card.segments) TrackingSegmentView(s, Modifier.padding(vertical = 6.dp))
                for (r in card.rows) TrackingRowView(r)
                if (card.kind == "order" && card.legs.isNotEmpty()) {
                    Text(orderParcelsHeading(card.legs.size), style = MaterialTheme.typography.labelLarge, modifier = Modifier.padding(top = 6.dp))
                    for (leg in card.legs) {
                        val (top, bottom) = tripLegLines(leg)
                        Row(Modifier.fillMaxWidth().clickable { onOpenConversation(leg.conversationId) }.padding(vertical = 6.dp),
                            verticalAlignment = Alignment.CenterVertically) {
                            Column(Modifier.weight(1f)) {
                                Text(top, style = MaterialTheme.typography.bodyMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                if (bottom.isNotBlank()) Text(bottom, style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            }
                            if (leg.status.isNotBlank()) Text(leg.status, style = MaterialTheme.typography.labelSmall,
                                color = trackingToneColour(trackingTone(leg.tone)), modifier = Modifier.padding(start = 8.dp))
                        }
                    }
                }
                if (card.orderConversationId != 0L) TextButton(onClick = { onOpenConversation(card.orderConversationId) }) {
                    Text("Part of an order")
                }
                // Read-only: the user answers in the email thread; nothing is sent automatically.
                if (card.replyConversationId != 0L) TextButton(onClick = { onOpenConversation(card.replyConversationId) }) {
                    Text("Reply by email")
                }
                if (card.links.isNotEmpty()) TrackingLinks(card.links) { Links.tap(it) }
                card.barcode?.takeIf { it.data.isNotBlank() && barcodeKind(it.format) != null }?.let {
                    BarcodeView(it.format, it.data, Modifier.padding(vertical = 8.dp))
                }
                if (card.trip.isNotEmpty()) {
                    Text(tripHeading(card.tripTitle), style = MaterialTheme.typography.labelLarge,
                        color = if (card.tripConversationId != 0L) MaterialTheme.colorScheme.primary else Color.Unspecified,
                        modifier = Modifier.padding(top = 6.dp).then(
                            if (card.tripConversationId != 0L) Modifier.clickable { onOpenConversation(card.tripConversationId) } else Modifier))
                    for (t in card.trip) {
                        Text(t.title.ifBlank { "Booking" }, color = MaterialTheme.colorScheme.primary, style = MaterialTheme.typography.bodyMedium,
                            modifier = Modifier.fillMaxWidth().clickable { onOpenConversation(t.conversationId) }.padding(vertical = 4.dp))
                    }
                }
                if (card.serviceNote.isNotBlank()) Text(card.serviceNote, style = MaterialTheme.typography.labelSmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 4.dp))
            }
        }
    }
}

/** The height of the stage bar's dot row; the line is drawn in it, whatever the labels below do. */
val StageBarDotRow = 16.dp

/**
 * The labels under the stage bar for a bar [widthDp] wide: the full words, two lines at most, or,
 * where a column is narrower than [StageBarNarrowColumnDp], the short forms ("Out", "Transit").
 */
fun stageBarLabels(labels: List<String>, widthDp: Float): List<String> {
    if (labels.isEmpty() || widthDp / labels.size >= StageBarNarrowColumnDp) return labels
    return labels.map { shortStageLabels[it] ?: it }
}

/** Below this column width (dp) the stage bar uses short labels. */
const val StageBarNarrowColumnDp = 44f

private val shortStageLabels = mapOf("Out for delivery" to "Out", "In transit" to "Transit", "Delivered" to "Done", "Ordered" to "Order", "Shipped" to "Sent")

/**
 * A delivery's stage bar: Ordered → Shipped → In transit → Out for delivery → Delivered. The dots
 * and the line sit in one fixed-height row, so a label wrapping to two lines (or a larger current
 * dot) never moves the line; the labels sit below, centred, two lines at most.
 */
@Composable
fun TrackingStageBar(stages: List<String>, current: Int, tone: TrackingTone, modifier: Modifier = Modifier) {
    val accent = trackingToneColour(tone)
    val done = MaterialTheme.colorScheme.primary
    val upcoming = MaterialTheme.colorScheme.outlineVariant
    BoxWithConstraints(modifier.fillMaxWidth()) {
        val labels = stageBarLabels(stages, maxWidth.value)
        Column(Modifier.fillMaxWidth()) {
            Row(Modifier.fillMaxWidth().height(StageBarDotRow)) {
                stages.forEachIndexed { i, _ ->
                    val st = stageState(i, current)
                    Box(Modifier.weight(1f).fillMaxHeight(), contentAlignment = Alignment.Center) {
                        // The line into this stage and out of it, centred in the fixed row.
                        Row(Modifier.fillMaxWidth().height(2.dp)) {
                            Box(Modifier.weight(1f).fillMaxHeight()
                                .background(if (i == 0) Color.Transparent else if (st != StageState.Upcoming) done else upcoming))
                            Box(Modifier.weight(1f).fillMaxHeight()
                                .background(if (i == stages.lastIndex) Color.Transparent else if (st == StageState.Done) done else upcoming))
                        }
                        val dot = if (st == StageState.Current) 14.dp else 10.dp
                        Box(
                            Modifier.size(dot).clip(CircleShape).then(
                                when (st) {
                                    StageState.Done -> Modifier.background(done)
                                    StageState.Current -> Modifier.background(accent)
                                    StageState.Upcoming -> Modifier.background(MaterialTheme.colorScheme.surfaceContainerHigh).border(1.5.dp, upcoming, CircleShape)
                                }
                            ),
                        )
                    }
                }
            }
            Row(Modifier.fillMaxWidth().padding(top = 2.dp)) {
                labels.forEachIndexed { i, label ->
                    val st = stageState(i, current)
                    Text(label, fontSize = 10.sp, lineHeight = 12.sp, maxLines = 2, minLines = 2, overflow = TextOverflow.Ellipsis,
                        textAlign = TextAlign.Center,
                        fontWeight = if (st == StageState.Current) FontWeight.SemiBold else FontWeight.Normal,
                        color = if (st == StageState.Upcoming) MaterialTheme.colorScheme.onSurfaceVariant else MaterialTheme.colorScheme.onSurface,
                        modifier = Modifier.weight(1f).padding(horizontal = 1.dp))
                }
            }
        }
    }
}

/** One leg: the two codes large, their names and details, and the times with their notes. */
@Composable
private fun TrackingSegmentView(s: TrackingSegment, modifier: Modifier = Modifier) {
    Column(modifier.fillMaxWidth()) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.Top) {
            Column(Modifier.weight(1f)) {
                Text(s.fromCode.ifBlank { s.fromName }, style = MaterialTheme.typography.headlineSmall, fontWeight = FontWeight.SemiBold)
                if (s.fromCode.isNotBlank() && s.fromName.isNotBlank()) Text(s.fromName, style = MaterialTheme.typography.bodySmall,
                    maxLines = 2, overflow = TextOverflow.Ellipsis)
                if (s.fromDetail.isNotBlank()) Text(s.fromDetail, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            Text("→", style = MaterialTheme.typography.headlineSmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(horizontal = 8.dp))
            Column(Modifier.weight(1f), horizontalAlignment = Alignment.End) {
                Text(s.toCode.ifBlank { s.toName }, style = MaterialTheme.typography.headlineSmall, fontWeight = FontWeight.SemiBold)
                if (s.toCode.isNotBlank() && s.toName.isNotBlank()) Text(s.toName, style = MaterialTheme.typography.bodySmall, textAlign = TextAlign.End,
                    maxLines = 2, overflow = TextOverflow.Ellipsis)
                if (s.toDetail.isNotBlank()) Text(s.toDetail, style = MaterialTheme.typography.labelSmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant, textAlign = TextAlign.End)
            }
        }
        if (s.depart.isNotBlank() || s.arrive.isNotBlank()) Row(Modifier.fillMaxWidth().padding(top = 4.dp)) {
            Column(Modifier.weight(1f)) { SegmentTime("Departs", s.depart, s.departNote) }
            Column(Modifier.weight(1f), horizontalAlignment = Alignment.End) { SegmentTime("Arrives", s.arrive, s.arriveNote) }
        }
    }
}

@Composable
private fun SegmentTime(label: String, time: String, note: String) {
    if (time.isBlank()) return
    Text(label, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
    Text(time, style = MaterialTheme.typography.bodyMedium)
    if (note.isNotBlank()) Text(note, style = MaterialTheme.typography.labelSmall, color = trackingToneColour(TrackingTone.Warn))
}

/** A label and its value, with Copy for tracking numbers and booking codes. */
@Composable
internal fun TrackingRowView(r: TrackingRow) {
    val clipboard = LocalClipboardManager.current
    var copied by remember(r.value) { mutableStateOf(false) }
    LaunchedEffect(copied) { if (copied) { delay(1500); copied = false } }
    Row(Modifier.fillMaxWidth().heightIn(min = 32.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(r.label, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.width(120.dp).padding(end = 8.dp))
        Text(r.value, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(1f))
        if (r.copy && r.value.isNotBlank()) {
            IconButton(onClick = { clipboard.setText(AnnotatedString(r.value)); copied = true }, modifier = Modifier.size(32.dp)) {
                Icon(if (copied) Glyphs.Check else MenuGlyphs.Copy, contentDescription = "Copy ${r.label}", modifier = Modifier.size(18.dp))
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun TrackingLinks(links: List<TrackingLink>, onOpen: (String) -> Unit) {
    FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.padding(top = 6.dp)) {
        for (l in links.filter { it.url.isNotBlank() }) {
            OutlinedButton(onClick = { onOpen(l.url) }) { Text(l.label.ifBlank { "Open" }, maxLines = 1, overflow = TextOverflow.Ellipsis) }
        }
    }
}

/**
 * One update in a tracking chat: its one-liner, when, where it came from, "Not verified" for a
 * finding that failed the authentication gate, and Open email or Open text for its source.
 */
@Composable
fun TrackingUpdateRow(item: Item, onOpenConversation: (Long) -> Unit) {
    val u = remember(item.id, item.payload) { item.trackingUpdate() } ?: TrackingUpdate()
    val action = trackingSourceAction(u)
    val open = if (action != null) Modifier.clickable { onOpenConversation(u.sourceConversationId) } else Modifier
    Surface(Modifier.fillMaxWidth().padding(vertical = 2.dp), shape = RoundedCornerShape(12.dp),
        color = MaterialTheme.colorScheme.surfaceContainerLow) {
        Column(open.padding(horizontal = 12.dp, vertical = 8.dp)) {
            Row(verticalAlignment = Alignment.Top) {
                Text(item.summary.ifBlank { u.statusLabel.ifBlank { u.text } }, style = MaterialTheme.typography.bodyMedium,
                    modifier = Modifier.weight(1f))
                Text(friendlyTime(item.ts, MinuteClock.now), style = MaterialTheme.typography.labelSmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(start = 8.dp))
            }
            val from = listOf(u.sender, u.place).filter { it.isNotBlank() }.joinToString(" · ")
            if (from.isNotBlank()) Text(from, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (u.authenticated == false || action != null) Row(verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier.padding(top = 2.dp)) {
                if (u.authenticated == false) {
                    Text("Not verified", style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onErrorContainer,
                        modifier = Modifier.clip(RoundedCornerShape(6.dp)).background(MaterialTheme.colorScheme.errorContainer)
                            .padding(horizontal = 6.dp, vertical = 2.dp))
                }
                Spacer(Modifier.weight(1f))
                if (action != null) TextButton(onClick = { onOpenConversation(u.sourceConversationId) }) { Text(action) }
            }
        }
    }
}

// ---- settings ----

/** Tracking's settings on its account's page (tracking.md "What the user sees"). */
@Composable
fun TrackingSettingsSection(api: Api) {
    var st by remember { mutableStateOf<TrackingStatus?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api) {
        val reload = Channel<Unit>(CONFLATED)
        launch { api.client.events.collect { if (it.type() == TrackingChangedEvent) reload.trySend(Unit) } }
        reload.trySend(Unit)
        reload.receiveAsFlow().collect {
            try { st = api.trackingStatus(); error = null } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
            delay(500)
        }
    }
    fun run(block: suspend () -> TrackingStatus) {
        busy = true
        scope.launch {
            try { st = block(); error = null } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
            busy = false
        }
    }
    val s = st ?: TrackingStatus()
    val ready = st != null && !busy
    Column(Modifier.fillMaxWidth()) {
        SwitchLine("Track deliveries and flights", "Finds them in your emails and texts, on this phone. Nothing is sent anywhere.",
            s.enabled, ready) { on -> run { api.trackingSet(enabled = on) } }
        if (s.active > 0) Text("${s.active} active: ${s.deliveries} deliveries, ${s.flights} flights, ${s.other} other",
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)

        SubTitle("Read emails and texts, and search the mail servers, back")
        Row(Modifier.horizontalScroll(rememberScrollState())) {
            for ((days, label) in TrackingLookbackChoices) {
                Row(Modifier.selectable(selected = s.lookbackDays == days, enabled = ready, role = Role.RadioButton,
                    onClick = { run { api.trackingSet(lookbackDays = days) } }).padding(end = 12.dp, top = 2.dp, bottom = 2.dp),
                    verticalAlignment = Alignment.CenterVertically) {
                    RadioButton(selected = s.lookbackDays == days, onClick = null, enabled = ready)
                    Text(" $label")
                }
            }
        }
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(trackingBackfillLine(s.backfill), style = MaterialTheme.typography.bodySmall, modifier = Modifier.weight(1f))
            TextButton(enabled = ready && s.enabled && s.backfill.state != "running", onClick = { run { api.trackingRescan() } }) { Text("Scan again") }
        }
        Text("Past trips are kept as archived chats, under Past in the Tracking view.", style = MaterialTheme.typography.bodySmall)

        SubTitle("Reminders")
        SwitchLine("Check-in opens", "When a flight's online check-in opens.", s.checkinReminder, ready) { on ->
            run { api.trackingSet(checkinReminder = on) }
        }
        SwitchLine("Leave for the airport", "Before a flight departs.", s.leaveReminder, ready) { on ->
            run { api.trackingSet(leaveReminder = on) }
        }
        if (s.leaveReminder) Row(Modifier.horizontalScroll(rememberScrollState())) {
            for (m in TrackingLeadMinutes) {
                Row(Modifier.selectable(selected = s.leaveMinutes == m, enabled = ready, role = Role.RadioButton,
                    onClick = { run { api.trackingSet(leaveMinutes = m) } }).padding(end = 12.dp, top = 2.dp, bottom = 2.dp),
                    verticalAlignment = Alignment.CenterVertically) {
                    RadioButton(selected = s.leaveMinutes == m, onClick = null, enabled = ready)
                    Text(" ${m / 60} h before")
                }
            }
        }

        SubTitle("Inbox")
        SwitchLine("Show tracked emails separately in the inbox",
            "Off: the emails and texts of a delivery, flight or trip show as that one row, and stay in search.",
            s.showTrackedSeparately, ready) { on -> run { api.trackingSet(showTrackedSeparately = on) } }

        SwitchLine("Ride", "15 minutes before a scheduled taxi or ride.", s.rideReminder, ready) { on ->
            run { api.trackingSet(rideReminder = on) }
        }
        SwitchLine("Car pick-up", "Two hours before a rental's pick-up.", s.pickupReminder, ready) { on ->
            run { api.trackingSet(pickupReminder = on) }
        }
        SwitchLine("Car return", "Two hours before a rental's return.", s.returnReminder, ready) { on ->
            run { api.trackingSet(returnReminder = on) }
        }
        SwitchLine("Return window closing", "Three days before an order's return window closes.", s.returnWindowReminder, ready) { on ->
            run { api.trackingSet(returnWindowReminder = on) }
        }

        SubTitle("Shopping")
        SwitchLine("Price watch", "Keep Keepa and camelcamelcamel price-drop alerts as items.", s.priceWatch, ready) { on ->
            run { api.trackingSet(priceWatch = on) }
        }

        SubTitle("Live updates for deliveries")
        ServiceChoice(s, "deliveries", s.deliveryService, ready, api, ::run) { id -> run { api.trackingSet(deliveryService = id) } }
        SubTitle("Live updates for flights")
        ServiceChoice(s, "flights", s.flightService, ready, api, ::run) { id -> run { api.trackingSet(flightService = id) } }
        Text("Live updates use your own key and are off by default. Each check counts against the service's monthly quota.",
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 6.dp))
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 4.dp)) }
    }
}

@Composable
private fun SubTitle(text: String) {
    Text(text, style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 12.dp, bottom = 2.dp))
}

@Composable
private fun SwitchLine(title: String, note: String, checked: Boolean, enabled: Boolean, onChange: (Boolean) -> Unit) {
    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(vertical = 4.dp)) {
        Column(Modifier.weight(1f)) {
            Text(title)
            Text(note, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Switch(checked = checked, enabled = enabled, onCheckedChange = onChange)
    }
}

/** Off or a service for one kind of live update, and the chosen service's key, usage and budget. */
@Composable
private fun ServiceChoice(
    s: TrackingStatus, forWhat: String, chosen: String, enabled: Boolean, api: Api,
    run: (suspend () -> TrackingStatus) -> Unit, onPick: (String) -> Unit,
) {
    for ((id, name) in trackingServiceChoices(s, forWhat)) {
        Row(Modifier.fillMaxWidth().selectable(selected = chosen == id, enabled = enabled, role = Role.RadioButton,
            onClick = { if (chosen != id) onPick(id) }).padding(vertical = 2.dp), verticalAlignment = Alignment.CenterVertically) {
            RadioButton(selected = chosen == id, onClick = null, enabled = enabled)
            Spacer(Modifier.width(8.dp))
            Text(name)
        }
    }
    val svc = s.services.firstOrNull { it.id == chosen } ?: return
    ServiceDetails(svc, enabled, api, run)
}

@Composable
private fun ServiceDetails(svc: TrackingService, enabled: Boolean, api: Api, run: (suspend () -> TrackingStatus) -> Unit) {
    var key by remember(svc.id) { mutableStateOf("") }
    var budget by remember(svc.id, svc.budget) { mutableStateOf(svc.budget.toString()) }
    Column(Modifier.fillMaxWidth().padding(start = 12.dp, top = 4.dp)) {
        HorizontalDivider()
        Text(if (svc.hasKey) "Key saved" else "No key yet", style = MaterialTheme.typography.labelLarge, modifier = Modifier.padding(top = 6.dp))
        Row(verticalAlignment = Alignment.CenterVertically) {
            OutlinedTextField(key, { key = it.trim() }, singleLine = true, modifier = Modifier.weight(1f),
                label = { Text(if (svc.hasKey) "Replace ${svc.name} key" else "${svc.name} key") },
                visualTransformation = PasswordVisualTransformation(),
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password))
            TextButton(enabled = enabled && key.isNotBlank(), onClick = { val k = key; key = ""; run { api.trackingSetKey(svc.id, k) } }) { Text("Save") }
        }
        if (svc.hasKey) TextButton(enabled = enabled, onClick = { run { api.trackingSetKey(svc.id, "") } }) {
            Text("Remove key", color = MaterialTheme.colorScheme.error)
        }
        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(top = 4.dp)) {
            Text(trackingUsageLine(svc), style = MaterialTheme.typography.bodySmall, modifier = Modifier.weight(1f))
            OutlinedTextField(budget, { v -> budget = v.filter { it.isDigit() }.take(6) }, singleLine = true, modifier = Modifier.width(110.dp),
                label = { Text("Budget") }, keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number))
            val n = budget.toIntOrNull()
            TextButton(enabled = enabled && n != null && n != svc.budget, onClick = { run { api.trackingSet(budgets = mapOf(svc.id to (n ?: 0))) } }) {
                Text("Save")
            }
        }
        if (svc.error.isNotBlank()) Text(svc.error, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
        if (svc.httpOnly) Text("This plan is reached over plain HTTP: your key and the numbers it checks travel unencrypted.",
            color = trackingToneColour(TrackingTone.Warn), style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 2.dp))
        if (svc.free.isNotBlank()) Text(svc.free, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 2.dp))
        if (svc.keyHelp.isNotBlank()) Text(svc.keyHelp, style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 4.dp, bottom = 6.dp))
    }
}

/** The card's trip heading: "Part of Trip to Vienna, Aug 2026", or "Part of a trip". */
fun tripHeading(title: String): String = if (title.isBlank()) "Part of a trip" else "Part of $title"

/** The hub's past-trips section under Tracking: "Past (12)". */
fun pastTripsLabel(count: Int): String = "Past ($count)"

/** The lookback choices in the settings, in days (tracking.md "Lookback"). */
val TrackingLookbackChoices = listOf(180 to "6 months", 365 to "1 year", 730 to "2 years")

/** The label over a gathered email or text: "from Amazon email", with Not verified when it failed the gate. */
@Composable
fun TrackingViaLabel(via: ItemVia, onOpenConversation: (Long) -> Unit) {
    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth().padding(start = 4.dp, top = 6.dp)
        .then(if (via.conversationId != 0L) Modifier.clickable { onOpenConversation(via.conversationId) } else Modifier)) {
        Text(via.label, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        if (!via.authenticated) {
            Spacer(Modifier.width(6.dp))
            NotVerifiedChip()
        }
    }
}

@Composable
private fun NotVerifiedChip() {
    Text("Not verified", style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onErrorContainer,
        modifier = Modifier.clip(RoundedCornerShape(6.dp)).background(MaterialTheme.colorScheme.errorContainer)
            .padding(horizontal = 6.dp, vertical = 2.dp))
}

/** A leg's icon in the trip card. */
fun tripLegIcon(kind: String): String = when (kind) {
    "flight" -> "✈️"
    "lodging" -> "🏨"
    "car" -> "🚗"
    "ride" -> "🚕"
    "delivery" -> "📦"
    "train" -> "🚆"
    "bus" -> "🚌"
    else -> "•"
}

/** The heading over an order's parcels. */
fun orderParcelsHeading(n: Int): String = if (n == 1) "Parcel" else "$n parcels"

/** One itinerary row's text: "✈️ AC 856 YYZ→LHR", then "Sat 12 Dec 18:30 · QX7K2B". */
fun tripLegLines(leg: TripLeg): Pair<String, String> =
    (tripLegIcon(leg.kind) + " " + leg.what).trim() to listOf(leg.`when`, leg.code).filter { it.isNotBlank() }.joinToString(" · ")

/**
 * A trip's card (tracking.md "Trips"): its status and a compact itinerary, each leg opening its own
 * chat. Long-press a leg to take it out of the trip; Add an item joins another booking by hand.
 */
@OptIn(androidx.compose.foundation.ExperimentalFoundationApi::class)
@Composable
fun TripCard(api: Api, card: TrackingCard, onOpenConversation: (Long) -> Unit, onChanged: () -> Unit, onError: (String?) -> Unit,
    embedded: Boolean = false) {
    val scope = rememberCoroutineScope()
    var menuFor by remember { mutableStateOf<TripLeg?>(null) }
    var adding by remember { mutableStateOf<List<TrackingTripLink>?>(null) }
    fun act(block: suspend () -> Unit) {
        scope.launch {
            try { block(); onError(null); onChanged() } catch (e: Exception) { e.rethrowCancellation(); onError(e.message) }
        }
    }
    Surface(Modifier.fillMaxWidth().padding(horizontal = if (embedded) 0.dp else 8.dp, vertical = if (embedded) 0.dp else 4.dp),
        shape = RoundedCornerShape(12.dp), color = if (embedded) Color.Transparent else MaterialTheme.colorScheme.surfaceContainerHigh) {
        Column(Modifier.padding(horizontal = 12.dp, vertical = 8.dp).then(
            if (embedded) Modifier else Modifier.heightIn(max = 360.dp).verticalScroll(rememberScrollState()))) {
            if (!embedded) Text(card.statusLabel.ifBlank { "Trip" }, color = trackingToneColour(trackingTone(card.tone)), fontWeight = FontWeight.SemiBold,
                style = MaterialTheme.typography.titleSmall)
            for (leg in card.legs) {
                val (top, bottom) = tripLegLines(leg)
                Box {
                    Row(Modifier.fillMaxWidth().combinedClickable(onClick = { onOpenConversation(leg.conversationId) },
                        onLongClick = { menuFor = leg }).padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                        Column(Modifier.weight(1f)) {
                            Text(top, style = MaterialTheme.typography.bodyMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            if (bottom.isNotBlank()) Text(bottom, style = MaterialTheme.typography.bodySmall,
                                color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 2, overflow = TextOverflow.Ellipsis)
                        }
                        if (leg.status.isNotBlank()) Text(leg.status, style = MaterialTheme.typography.labelSmall,
                            color = trackingToneColour(trackingTone(leg.tone)), modifier = Modifier.padding(start = 8.dp))
                    }
                    DropdownMenu(expanded = menuFor == leg, onDismissRequest = { menuFor = null }) {
                        DropdownMenuItem(text = { Text("Open") }, onClick = { menuFor = null; onOpenConversation(leg.conversationId) })
                        DropdownMenuItem(text = { Text("Remove from trip") }, onClick = {
                            menuFor = null
                            act { api.tripSplit(leg.conversationId) }
                        })
                    }
                }
            }
            TextButton(onClick = { scope.launch { adding = runCatching { api.tripCandidates(card.conversationId) }.getOrElse { emptyList() } } }) {
                Text("Add an item…")
            }
        }
    }
    adding?.let { list ->
        AlertDialog(onDismissRequest = { adding = null }, title = { Text("Add to this trip") },
            text = {
                Column(Modifier.heightIn(max = 400.dp).verticalScroll(rememberScrollState())) {
                    if (list.isEmpty()) Text("No other flights, stays or rentals.")
                    for (l in list) Text(l.title.ifBlank { "Booking" }, modifier = Modifier.fillMaxWidth().clickable {
                        adding = null
                        act { api.tripJoin(l.conversationId, card.conversationId) }
                    }.padding(vertical = 8.dp))
                }
            },
            confirmButton = { TextButton(onClick = { adding = null }) { Text("Close") } })
    }
}

/** Takes an item chat out of its trip. */
suspend fun Api.tripSplit(conversationId: Long) {
    client.call("tracking.trip_split", buildJsonObject { put("conversation_id", conversationId) })
}

/** Adds an item chat to a trip by hand. */
suspend fun Api.tripJoin(conversationId: Long, tripConversationId: Long) {
    client.call("tracking.trip_join", buildJsonObject { put("conversation_id", conversationId); put("into_conversation_id", tripConversationId) })
}

/** The flights, stays and rentals that could be added to a trip. */
suspend fun Api.tripCandidates(tripConversationId: Long): List<TrackingTripLink> =
    client.request("tracking.trip_candidates", buildJsonObject { put("conversation_id", tripConversationId) })

/** How far the timeline keeps clear under the collapsed card, so its first message shows. */
val TrackingPillClearance = 64.dp

/**
 * The one line of a collapsed card (tracking.md "Collapsed and expanded"):
 * a delivery "store or item · stage · ETA", a flight "flight route · departure · status · gate or
 * delay", a trip "name · dates · next leg", anything else "name · when · status".
 */
fun collapsedLine(card: TrackingCard): String {
    val b = card.brief
    val parts = when (card.kind) {
        "delivery" -> listOf(b.lead, b.status, b.`when`)
        // The status is the chip on the second line (flightChip).
        "flight", "train", "bus" -> listOf(b.lead, b.`when`, b.extra)
        // The next leg is the chip on the second line.
        "trip" -> listOf(b.lead, b.`when`)
        "ride" -> listOf(b.lead, b.`when`, b.status, b.extra)
        else -> listOf(b.lead, b.`when`, b.status)
    }
    return parts.map { it.trim() }.filter { it.isNotEmpty() }.distinct().joinToString(" · ")
        .ifBlank { card.title.ifBlank { card.statusLabel } }
}

/** Whether the pinned card is open to its full details; it starts collapsed. */
class TrackingPillState(expanded: Boolean = false) {
    var expanded by mutableStateOf(expanded)
        private set

    fun toggle() { expanded = !expanded }

    /** Collapses; true when it was open, so Back is used up. */
    fun collapse(): Boolean = expanded.also { expanded = false }
}

/**
 * The card pinned over the top of a tracking chat or trip: a slim translucent pill of one line with
 * Copy and Track beside it, or, once tapped, the full card [full] at most half the screen high,
 * scrolling inside. Tapping its header, swiping up or Back collapses it.
 */
@Composable
fun TrackingPinnedCard(card: TrackingCard, state: TrackingPillState, modifier: Modifier = Modifier, full: @Composable () -> Unit) {
    val reduced = rememberReducedMotion()
    val clipboard = LocalClipboardManager.current
    val tone = trackingTone(card.tone)
    BoxWithConstraints(modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 6.dp)) {
        val maxOpen = maxHeight * 0.5f
        Surface(
            Modifier.fillMaxWidth().animateContentSize(if (reduced) snap() else spring())
                .pointerInput(state) {
                    var dragged = 0f
                    detectVerticalDragGestures(onDragStart = { dragged = 0f }, onDragEnd = { if (dragged < -24f) state.collapse() }) { _, dy -> dragged += dy }
                },
            shape = RoundedCornerShape(if (state.expanded) 16.dp else 24.dp),
            color = MaterialTheme.colorScheme.surfaceContainerHigh.copy(alpha = 0.94f),
            shadowElevation = 6.dp, tonalElevation = 3.dp,
        ) {
            Column {
                Row(Modifier.fillMaxWidth().heightIn(min = 44.dp).clickable { state.toggle() }.padding(start = 14.dp, end = 4.dp),
                    verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f).padding(vertical = 6.dp)) {
                        Text(collapsedLine(card), maxLines = 1, softWrap = false, overflow = TextOverflow.Ellipsis,
                            style = MaterialTheme.typography.bodyMedium, fontWeight = FontWeight.Medium)
                        PillSecondLine(card, tone)
                    }
                    if (card.brief.copyValue.isNotBlank()) IconButton(onClick = { clipboard.setText(AnnotatedString(card.brief.copyValue)) },
                        modifier = Modifier.size(36.dp)) {
                        Icon(MenuGlyphs.Copy, contentDescription = "Copy " + card.brief.copyLabel.lowercase(), modifier = Modifier.size(18.dp))
                    }
                    if (card.brief.trackUrl.isNotBlank()) IconButton(onClick = { Links.tap(card.brief.trackUrl) }, modifier = Modifier.size(36.dp)) {
                        Icon(Glyphs.OpenExternal, contentDescription = card.brief.trackLabel.ifBlank { "Track" }, modifier = Modifier.size(18.dp))
                    }
                    Text(if (state.expanded) "▴" else "▾", color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(horizontal = 6.dp))
                }
                if (state.expanded) Box(Modifier.heightIn(max = maxOpen).verticalScroll(rememberScrollState())) { full() }
            }
        }
    }
}

/** Splits a delivery grouped automatically back into the shop's and the carrier's. */
suspend fun Api.trackingSplitAuto(conversationId: Long) {
    client.call("tracking.split_auto", buildJsonObject { put("conversation_id", conversationId) })
}

/** A flight's quick-glance state in the collapsed card. */
enum class FlightState { Scheduled, CheckinOpen, Boarding, InTheAir, Landed, Delayed, Cancelled, GateChange }

/** The collapsed card's flight chip: its state, words and tone. */
data class FlightChip(val state: FlightState, val label: String, val tone: TrackingTone)

/**
 * The flight chip at [now] (tracking.md "Collapsed and expanded"): Cancelled (red), Landed, In the
 * air between departure and arrival, Boarding, Delayed +N min (amber), Gate change, Check-in open
 * inside the airline's window, else Scheduled.
 */
fun flightChip(card: TrackingCard, now: Long): FlightChip {
    val b = card.brief
    val status = card.status
    val inAir = b.departTs in 1..now && (b.arriveTs == 0L || now < b.arriveTs)
    return when {
        status == "cancelled" -> FlightChip(FlightState.Cancelled, "Cancelled", TrackingTone.Bad)
        status == "landed" || b.arriveTs in 1..now -> FlightChip(FlightState.Landed, "Landed", TrackingTone.Good)
        status == "departed" || inAir -> FlightChip(FlightState.InTheAir, "In the air", TrackingTone.Good)
        status == "boarding" -> FlightChip(FlightState.Boarding, "Boarding", TrackingTone.Good)
        status == "delayed" || b.delayMin >= 15 ->
            FlightChip(FlightState.Delayed, if (b.delayMin > 0) "Delayed +${b.delayMin} min" else "Delayed", TrackingTone.Warn)
        b.gateChanged -> FlightChip(FlightState.GateChange, "Gate change", TrackingTone.Warn)
        b.checkinHours > 0 && b.departTs > now && b.departTs - now <= b.checkinHours * 3_600_000L ->
            FlightChip(FlightState.CheckinOpen, "Check-in open", TrackingTone.Neutral)
        else -> FlightChip(FlightState.Scheduled, if (status == "on_time") "On time" else "Scheduled", TrackingTone.Neutral)
    }
}

/** How far a flight is along from departure to arrival at [now], 0 to 1; 0 without both times. */
fun flightProgress(b: TrackingBrief, now: Long): Float = when {
    b.departTs <= 0L || b.arriveTs <= b.departTs -> 0f
    now <= b.departTs -> 0f
    now >= b.arriveTs -> 1f
    else -> (now - b.departTs).toFloat() / (b.arriveTs - b.departTs)
}

/** Where stage [i] of [count] sits along the mini stage graph, 0 (first) to 1 (last). */
fun stageFraction(i: Int, count: Int): Float = if (count <= 1) 0f else i.coerceIn(0, count - 1).toFloat() / (count - 1)

/** The mini stage graph's height: the line and dots, fixed, whatever else the pill holds. */
val MiniStageGraphHeight = 10.dp

/**
 * A delivery's stages in miniature for the collapsed card: tiny dots joined by the line, the stages
 * reached filled, the current one larger in the tone's colour; no labels. Same fixed-row logic as the
 * full stage bar, so nothing it holds can shift the line.
 */
@Composable
fun MiniStageGraph(count: Int, current: Int, tone: TrackingTone, modifier: Modifier = Modifier) {
    val accent = trackingToneColour(tone)
    val done = MaterialTheme.colorScheme.primary
    val upcoming = MaterialTheme.colorScheme.outlineVariant
    Row(modifier.fillMaxWidth().height(MiniStageGraphHeight)) {
        for (i in 0 until count) {
            val st = stageState(i, current)
            Box(Modifier.weight(1f).fillMaxHeight(), contentAlignment = Alignment.Center) {
                Row(Modifier.fillMaxWidth().height(1.5.dp)) {
                    Box(Modifier.weight(1f).fillMaxHeight().background(if (i == 0) Color.Transparent else if (st != StageState.Upcoming) done else upcoming))
                    Box(Modifier.weight(1f).fillMaxHeight().background(if (i == count - 1) Color.Transparent else if (st == StageState.Done) done else upcoming))
                }
                val dot = if (st == StageState.Current) 8.dp else 5.dp
                Box(Modifier.size(dot).clip(CircleShape).then(
                    when (st) {
                        StageState.Done -> Modifier.background(done)
                        StageState.Current -> Modifier.background(accent)
                        StageState.Upcoming -> Modifier.background(MaterialTheme.colorScheme.surfaceContainerHigh).border(1.dp, upcoming, CircleShape)
                    }))
            }
        }
    }
}

/** A flight's mini progress line, departure to arrival, with the plane at [fraction] while in the air. */
@Composable
fun FlightProgressLine(fromCode: String, toCode: String, fraction: Float, inAir: Boolean, modifier: Modifier = Modifier) {
    val line = MaterialTheme.colorScheme.outlineVariant
    val done = MaterialTheme.colorScheme.primary
    Row(modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        if (fromCode.isNotBlank()) Text(fromCode, fontSize = 9.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
        BoxWithConstraints(Modifier.weight(1f).height(12.dp).padding(horizontal = 4.dp), contentAlignment = Alignment.CenterStart) {
            Box(Modifier.fillMaxWidth().height(1.5.dp).background(line))
            Box(Modifier.fillMaxWidth(fraction.coerceIn(0f, 1f)).height(1.5.dp).background(done))
            if (inAir) Text("✈", fontSize = 10.sp, color = done,
                modifier = Modifier.padding(start = (maxWidth - 10.dp) * fraction.coerceIn(0f, 1f)))
        }
        if (toCode.isNotBlank()) Text(toCode, fontSize = 9.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

/** A small coloured status chip. */
@Composable
fun TrackingChip(label: String, tone: TrackingTone, modifier: Modifier = Modifier) {
    val colour = trackingToneColour(tone)
    Text(label, fontSize = 10.sp, lineHeight = 12.sp, maxLines = 1, softWrap = false, overflow = TextOverflow.Ellipsis, color = colour,
        fontWeight = FontWeight.SemiBold,
        modifier = modifier.clip(RoundedCornerShape(6.dp)).background(colour.copy(alpha = 0.14f)).padding(horizontal = 6.dp, vertical = 1.dp))
}

/** The pill's second line: a delivery's mini stage graph, a flight's chip and progress line, a trip's next leg. */
@Composable
private fun PillSecondLine(card: TrackingCard, tone: TrackingTone) {
    val b = card.brief
    when (card.kind) {
        "delivery" -> if (card.stages.isNotEmpty() || b.stage >= 0)
            MiniStageGraph(card.stages.size.takeIf { it > 0 } ?: 5, b.stage, tone, Modifier.padding(top = 4.dp))
        "flight", "train", "bus" -> {
            val now = MinuteClock.now
            val chip = flightChip(card, now)
            Row(Modifier.padding(top = 3.dp), verticalAlignment = Alignment.CenterVertically) {
                TrackingChip(chip.label, chip.tone)
                val seg = card.segments.firstOrNull()
                FlightProgressLine(seg?.fromCode.orEmpty(), seg?.toCode.orEmpty(), flightProgress(b, now),
                    inAir = chip.state == FlightState.InTheAir, modifier = Modifier.weight(1f).padding(start = 6.dp))
            }
        }
        "trip" -> if (b.extra.isNotBlank()) TrackingChip(b.extra, TrackingTone.Neutral, Modifier.padding(top = 3.dp))
        else -> if (card.statusLabel.isNotBlank()) TrackingChip(card.statusLabel, tone, Modifier.padding(top = 3.dp))
    }
}
