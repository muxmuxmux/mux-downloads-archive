package io.most.shared

import kotlinx.serialization.Serializable
import kotlin.math.roundToInt

// Android Live Updates (tracking.md "Android Live Updates"): the core lists the candidates with
// tracking.live; these pure functions decide, at the current time, which of them gets an ongoing
// notification and what it shows. The Android app draws the result.

/** One Live Update candidate, as tracking.live words it. */
@Serializable
data class LiveEntry(
    val conversationId: Long = 0,
    /** delivery, flight or ride. */
    val kind: String = "",
    val title: String = "",
    val lead: String = "",
    /** The chat's picture, as its hub row shows it: the Live Update's large icon. */
    val avatar: String = "",
    val status: String = "",
    val statusLabel: String = "",
    /** When the status was reached (ms), else when the item last changed. */
    val statusTs: Long = 0,
    /** The latest update's line, for an exception. */
    val line: String = "",
    // Deliveries.
    val stage: Int = -1,
    val carrier: String = "",
    /** The expected day, local "2026-12-09" (the last day of a range). */
    val expectedDay: String = "",
    /** The clock time it is expected by ("18:00"), when the window has one. */
    val expectedBy: String = "",
    // Flights.
    val fromCode: String = "",
    val toCode: String = "",
    val terminal: String = "",
    val gate: String = "",
    val gateChanged: Boolean = false,
    val delayMin: Int = 0,
    val departTs: Long = 0,
    /** Local wall-clock time at the airport, "2026-12-12T18:30". */
    val departLocal: String = "",
    val arriveTs: Long = 0,
    val arriveLocal: String = "",
    val landed: Boolean = false,
    val checkinHours: Int = 0,
    val checkinKnown: Boolean = false,
    // Rides.
    val service: String = "",
    val pickupTs: Long = 0,
    val pickupLocal: String = "",
    val pickup: String = "",
    // Actions.
    val copyValue: String = "",
    val copyLabel: String = "",
    val trackUrl: String = "",
    /** The chat's profile is off at the time: no Live Update. */
    val muted: Boolean = false,
)

/** The tracking.live answer: the switches and the candidates. */
@Serializable
data class TrackingLive(
    val liveUpdates: Boolean = true,
    val liveDeliveries: Boolean = true,
    val liveFlights: Boolean = true,
    val liveRides: Boolean = false,
    val entries: List<LiveEntry> = emptyList(),
) {
    val switches: LiveSwitches get() = LiveSwitches(liveUpdates, liveDeliveries, liveFlights, liveRides)
}

/** The Live Update switches of Settings → Notifications; deliveries and flights on, rides off. */
data class LiveSwitches(
    val master: Boolean = true,
    val deliveries: Boolean = true,
    val flights: Boolean = true,
    val rides: Boolean = false,
) {
    fun on(kind: String): Boolean = master && when (kind) {
        "delivery" -> deliveries
        "flight" -> flights
        "ride" -> rides
        else -> false
    }
}

/** The switches as tracking.status carries them. */
val TrackingStatus.liveSwitches: LiveSwitches get() = LiveSwitches(liveUpdates, liveDeliveries, liveFlights, liveRides)

suspend fun Api.trackingLive(): TrackingLive = client.request("tracking.live")

/**
 * The current time as a Live Update needs it: the instant, the phone's day, that day's end and its
 * start (local midnight; a day is not always 24 hours long).
 */
data class LiveClock(val now: Long, val today: String, val endOfToday: Long, val startOfToday: Long = endOfToday - 86_400_000L)

/** The progress bar's tracker icon. */
enum class LiveTracker { Truck, Plane, Car }

/** What a Live Update's colour says: on track, delayed, or a problem (an exception, a cancellation). */
enum class LiveTone { Normal, Delay, Problem }

/**
 * The bar's colour for [tone], ARGB (tracking.md "What it shows", the bar's look): one mid tone per
 * bar with at least 3:1 contrast against both light and dark notification backgrounds, so Android's
 * own contrast check leaves it as it is in either theme. Without one, One UI draws the bar in its
 * neutral near-black or near-white.
 */
fun liveColor(tone: LiveTone): Int = when (tone) {
    LiveTone.Normal -> 0xFF2E8A78.toInt()
    LiveTone.Delay -> 0xFFB86E00.toInt()
    LiveTone.Problem -> 0xFFD9473E.toInt()
}

/**
 * What one Live Update shows. [ongoing] is false for an end state, which Android withdraws at
 * [endsAt]. [chip] is the status-bar chip's text (null: Android's own, from the time); [countdownTo]
 * makes the chip and the notification a chronometer counting down to it.
 */
data class LiveSpec(
    val conversationId: Long,
    val kind: String,
    val title: String,
    val text: String,
    val chip: String?,
    val progress: Int,
    val segments: List<Int>,
    val tracker: LiveTracker,
    val ongoing: Boolean,
    val endsAt: Long,
    val countdownTo: Long = 0,
    /** The time Android counts the chip down to when there is no [chip] text. */
    val whenTs: Long = 0,
    val copyValue: String = "",
    val copyLabel: String = "",
    val trackUrl: String = "",
    /** The lock screen's public title, naming only the kind. */
    val publicTitle: String = "",
    /** The chat's picture (the product pictures, the store's logo), the large icon; "" for none. */
    val avatar: String = "",
    /** The bar's colour, see [liveColor]. */
    val tone: LiveTone = LiveTone.Normal,
    /** Offers Mark delivered: an ongoing delivery update (tracking.md "Delivery", Mark delivered). */
    val markDelivered: Boolean = false,
)

/** The progress bar's length (Android's ProgressStyle takes the sum of its segments). */
const val LIVE_MAX = 100

/** How long an end state (Delivered, an exception, a cancellation) shows. */
const val LIVE_END_STATE_MS = 10 * 60_000L

/** Boarding is estimated this long before departure. */
const val BOARDING_LEAD_MIN = 30

/** A flight's update stays this long after landing. */
const val LIVE_AFTER_LANDING_MS = 30 * 60_000L

/** Without a known check-in window, a flight's update starts this long before departure. */
const val LIVE_UNKNOWN_CHECKIN_MS = 4 * 3_600_000L

/** A ride's countdown starts this long before pick-up. */
const val LIVE_RIDE_LEAD_MS = 60 * 60_000L

/** The delivery stages the bar runs through: Ordered, Shipped, In transit, Out for delivery, Delivered. */
const val DELIVERY_STAGES = 5

/**
 * The delivery bar: four equal segments between the five stages. The gaps between them mark the
 * stages; there are no points, which Android draws as squares too heavy for the bar.
 */
fun deliverySegments(): List<Int> = List(DELIVERY_STAGES - 1) { LIVE_MAX / (DELIVERY_STAGES - 1) }

/** Where the truck sits for stage [stage] (0 Ordered to 4 Delivered); 0 off the bar. */
fun deliveryProgress(stage: Int): Int =
    if (stage < 0) 0 else stage.coerceAtMost(DELIVERY_STAGES - 1) * LIVE_MAX / (DELIVERY_STAGES - 1)

/** How far a flight is from [depart] to [arrive] at [now], 0 to 1, estimated from the times alone. */
fun flightFraction(depart: Long, arrive: Long, now: Long): Float = when {
    depart <= 0L || arrive <= depart -> if (arrive in 1..now) 1f else 0f
    now <= depart -> 0f
    now >= arrive -> 1f
    else -> (now - depart).toFloat() / (arrive - depart)
}

/** "18:30" of a local "2026-12-12T18:30"; "" without a time. */
fun clockOf(local: String): String = if (local.length >= 16 && local[10] == 'T') local.substring(11, 16) else ""

/** The clock [minutes] before a local time, "09:10", wrapping past midnight; "" without a time. */
fun clockBefore(local: String, minutes: Int): String {
    val c = clockOf(local)
    val h = c.substringBefore(':').toIntOrNull() ?: return ""
    val m = c.substringAfter(':').toIntOrNull() ?: return ""
    val t = ((h * 60 + m - minutes) % 1440 + 1440) % 1440
    return "${(t / 60).toString().padStart(2, '0')}:${(t % 60).toString().padStart(2, '0')}"
}

/** A clock without its leading zero, "9:10", so the chip fits. */
fun shortClock(clock: String): String = if (clock.length == 5 && clock[0] == '0') clock.substring(1) else clock

/** When a flight's Live Update starts and ends; null without a departure instant. */
fun flightWindow(e: LiveEntry): Pair<Long, Long>? {
    if (e.departTs <= 0) return null
    val lead = if (e.checkinKnown) (if (e.checkinHours > 0) e.checkinHours else 24) * 3_600_000L else LIVE_UNKNOWN_CHECKIN_MS
    val end = (if (e.arriveTs > e.departTs) e.arriveTs else e.departTs) + LIVE_AFTER_LANDING_MS
    return e.departTs - lead to end
}

/** When a scheduled ride's countdown starts and ends; null when it is not a scheduled ride. */
fun rideWindow(e: LiveEntry): Pair<Long, Long>? =
    if (e.status != "scheduled" || e.pickupTs <= 0) null else e.pickupTs - LIVE_RIDE_LEAD_MS to e.pickupTs

/**
 * Whether a delivery is on its day at [clock]: Out for delivery since today, or expected today. An
 * Out for delivery from an earlier day no longer counts, so a parcel whose delivered message never
 * comes ends quietly at midnight instead of lingering overnight.
 */
fun deliveryOnItsDay(e: LiveEntry, clock: LiveClock): Boolean {
    if (e.status in DELIVERY_END_STATES) return false
    if (e.status == "out_for_delivery" && (e.statusTs <= 0 || e.statusTs >= clock.startOfToday)) return true
    return e.expectedDay.isNotEmpty() && e.expectedDay == clock.today
}

private val DELIVERY_END_STATES = setOf("delivered", "exception", "cancelled")

/**
 * The Live Update of [e] at [clock] under [switches], or null for none. [showing] says its ongoing
 * Live Update is up now: only then does an end state (Delivered, an exception, a cancelled flight)
 * show, for [LIVE_END_STATE_MS].
 */
fun liveUpdateFor(e: LiveEntry, clock: LiveClock, switches: LiveSwitches, showing: Boolean): LiveSpec? {
    if (!switches.on(e.kind) || e.muted) return null
    return when (e.kind) {
        "delivery" -> deliveryUpdate(e, clock, showing)
        "flight" -> flightUpdate(e, clock, showing)
        "ride" -> rideUpdate(e, clock)
        else -> null
    }
}

private fun deliveryUpdate(e: LiveEntry, clock: LiveClock, showing: Boolean): LiveSpec? {
    val base = LiveSpec(e.conversationId, e.kind, e.lead.ifBlank { e.title }, "", null, deliveryProgress(e.stage),
        deliverySegments(), LiveTracker.Truck, ongoing = true, endsAt = 0,
        copyValue = e.copyValue, copyLabel = e.copyLabel, trackUrl = e.trackUrl, publicTitle = "Delivery today", avatar = e.avatar)
    if (e.status in DELIVERY_END_STATES) {
        if (!showing) return null
        val text = when (e.status) {
            "delivered" -> "Delivered"
            "cancelled" -> "Cancelled"
            else -> e.line.ifBlank { e.statusLabel.ifBlank { "Delivery exception" } }
        }
        return base.copy(text = listOf(text, e.carrier).filter { it.isNotBlank() }.joinToString(" · "),
            chip = null, progress = if (e.status == "delivered") LIVE_MAX else base.progress,
            ongoing = false, endsAt = clock.now + LIVE_END_STATE_MS, trackUrl = if (e.status == "delivered") "" else e.trackUrl,
            tone = if (e.status == "delivered") LiveTone.Normal else LiveTone.Problem)
    }
    if (!deliveryOnItsDay(e, clock)) return null
    val out = e.status == "out_for_delivery"
    val stageText = if (out) "Out for delivery" else listOf("Arriving today", e.statusLabel).filter { it.isNotBlank() }.joinToString(" · ")
    val chip = if (e.expectedDay == clock.today && e.expectedBy.isNotBlank()) e.expectedBy else "Today"
    return base.copy(text = listOf(stageText, e.carrier).filter { it.isNotBlank() }.joinToString(" · "), chip = chip, endsAt = clock.endOfToday,
        markDelivered = true)
}

private fun flightUpdate(e: LiveEntry, clock: LiveClock, showing: Boolean): LiveSpec? {
    val base = LiveSpec(e.conversationId, e.kind, e.lead.ifBlank { e.title }, "", null, 0, listOf(LIVE_MAX),
        LiveTracker.Plane, ongoing = true, endsAt = 0, copyValue = e.copyValue, copyLabel = e.copyLabel, publicTitle = "Flight", avatar = e.avatar)
    if (e.status == "cancelled") {
        if (!showing) return null
        return base.copy(text = "Cancelled", chip = null, ongoing = false, endsAt = clock.now + LIVE_END_STATE_MS, tone = LiveTone.Problem)
    }
    val (start, end) = flightWindow(e) ?: return null
    if (clock.now < start || clock.now >= end) return null
    val arrive = if (e.arriveTs > e.departTs) e.arriveTs else 0L
    val landed = e.landed || arrive in 1..clock.now
    val inAir = !landed && (e.status == "departed" || clock.now >= e.departTs)
    val arrClock = clockOf(e.arriveLocal)
    return when {
        landed -> base.copy(text = listOf("Landed", arrClock).filter { it.isNotBlank() }.joinToString(" · "),
            chip = "Landed", progress = LIVE_MAX, endsAt = end)
        inAir -> {
            val route = if (e.fromCode.isNotBlank() && e.toCode.isNotBlank()) "${e.fromCode}→${e.toCode}" else ""
            val lands = if (arrClock.isNotBlank()) "lands $arrClock" else ""
            base.copy(text = listOf("In the air", route, lands).filter { it.isNotBlank() }.joinToString(" · "),
                chip = arrClock.ifBlank { null }, progress = (flightFraction(e.departTs, arrive, clock.now) * LIVE_MAX).roundToInt(),
                endsAt = end, whenTs = arrive)
        }
        else -> {
            val boards = clockBefore(e.departLocal, BOARDING_LEAD_MIN)
            val status = when {
                e.delayMin >= 15 -> listOf("Delayed ${e.delayMin} min", clockOf(e.departLocal).let { if (it.isBlank()) "" else "departs $it" })
                    .filter { it.isNotBlank() }.joinToString(" · ")
                e.status == "delayed" -> "Delayed"
                e.status == "boarding" -> "Boarding"
                e.status == "on_time" -> "On time"
                else -> "Scheduled"
            }
            val parts = mutableListOf(status)
            if (e.terminal.isNotBlank()) parts += "Terminal ${e.terminal}"
            if (e.gate.isNotBlank()) parts += if (e.gateChanged) "Gate changed to ${e.gate}" else "Gate ${e.gate}"
            if (boards.isNotBlank()) parts += "Boards $boards"
            val chip = when {
                e.gate.isNotBlank() && boards.isNotBlank() -> "${e.gate} ${shortClock(boards)}"
                boards.isNotBlank() -> shortClock(boards)
                e.gate.isNotBlank() -> e.gate
                else -> null
            }
            base.copy(text = parts.joinToString(" · "), chip = chip, endsAt = end, whenTs = e.departTs,
                tone = if (e.delayMin >= 15 || e.status == "delayed") LiveTone.Delay else LiveTone.Normal)
        }
    }
}

private fun rideUpdate(e: LiveEntry, clock: LiveClock): LiveSpec? {
    val (start, end) = rideWindow(e) ?: return null
    if (clock.now < start || clock.now >= end) return null
    val at = clockOf(e.pickupLocal)
    val text = listOf(e.service, if (at.isNotBlank()) "pick-up $at" else "pick-up soon", e.pickup).filter { it.isNotBlank() }.joinToString(" · ")
    val progress = ((clock.now - start).toFloat() / (end - start) * LIVE_MAX).roundToInt().coerceIn(0, LIVE_MAX)
    return LiveSpec(e.conversationId, e.kind, e.lead.ifBlank { e.title }, text, null, progress, listOf(LIVE_MAX),
        LiveTracker.Car, ongoing = true, endsAt = end, countdownTo = e.pickupTs, whenTs = e.pickupTs,
        copyValue = e.copyValue, copyLabel = e.copyLabel, publicTitle = "Ride", avatar = e.avatar)
}

/** The Live Updates at [clock]: one per candidate that gets one, in the core's order. */
fun liveUpdates(
    live: TrackingLive, clock: LiveClock, showing: Set<Long>, categories: NotificationCategories = NotificationCategories(),
): List<LiveSpec> = live.entries.mapNotNull { entry ->
    val category = NoticeCategory.tracking(entry.kind)
    if (!categories.allows(category)) return@mapNotNull null
    liveUpdateFor(entry, clock, live.switches, entry.conversationId in showing)?.takeIf {
        it.ongoing || categories.allows(category, entry.statusTs)
    }
}

/** A notification already in the shade, as Android lists it: its channel, whether ongoing, its chat. */
data class LiveActive(val channel: String, val ongoing: Boolean, val conversationId: Long)

/**
 * The chats whose ongoing Live Update is up, read from the shade. After the process restarts (an
 * update, a crash) the app's own memory is empty while the notifications stay, so without this an
 * update left up would never get its end state or be withdrawn.
 */
fun liveShowingFrom(active: List<LiveActive>, channel: String): Set<Long> =
    active.filter { it.channel == channel && it.ongoing && it.conversationId != 0L }.map { it.conversationId }.toSet()

/**
 * The log line of one refresh, counts only (safety.md): the candidates by kind, how many show, and
 * why the rest do not, so "nothing shows" can be told apart from "nothing came".
 */
fun liveLogLine(live: TrackingLive, specs: List<LiveSpec>): String {
    val shown = specs.map { it.conversationId }.toSet()
    var off = 0; var muted = 0; var ended = 0; var outside = 0
    for (e in live.entries) {
        if (e.conversationId in shown) continue
        when {
            !live.switches.on(e.kind) -> off++
            e.muted -> muted++
            e.status in setOf("delivered", "exception", "cancelled") -> ended++
            else -> outside++
        }
    }
    fun n(kind: String) = live.entries.count { it.kind == kind }
    return "Live updates: ${live.entries.size} candidates (${n("delivery")} deliveries, ${n("flight")} flights, ${n("ride")} rides), " +
        "${specs.size} shown; not shown: $ended ended before one showed, $outside outside their window, $muted muted, $off switched off"
}

/** The Settings → Notifications promotion row's state (views.md "Notification settings"). */
enum class LivePromotion { Allowed, Blocked, NotAvailable }

/** The promotion row's value and note. */
fun livePromotionText(p: LivePromotion): Pair<String, String> = when (p) {
    LivePromotion.Allowed -> "Allowed" to "Pinned at the top, with a status-bar chip"
    LivePromotion.Blocked -> "Blocked" to "Shown as ordinary ongoing notifications"
    LivePromotion.NotAvailable -> "Not on this Android version" to "Shown as ordinary ongoing notifications"
}

/** The first Android release with ProgressStyle and promoted notifications (Android 16). */
const val LIVE_PROMOTION_SDK = 36
