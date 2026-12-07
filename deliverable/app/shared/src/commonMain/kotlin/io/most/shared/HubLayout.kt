package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.Alignment
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.animation.core.Spring
import androidx.compose.animation.core.animate
import androidx.compose.animation.core.spring
import androidx.compose.foundation.gestures.Orientation
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.gestures.draggable
import androidx.compose.foundation.gestures.rememberDraggableState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.nestedscroll.NestedScrollConnection
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.input.pointer.util.VelocityTracker
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.Velocity
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.json.JsonObject
import kotlin.math.abs
import kotlin.math.roundToInt

/** How far a released panel must be dragged, as a fraction of its size, to complete the motion. */
private const val SnapFraction = 0.5f
/** A release faster than this completes the motion in the flick's direction whatever the distance. */
private val SnapVelocity = 400.dp
/** A horizontal swipe must be at least this many times wider than tall to move the rail. */
private const val HorizontalLock = 1.5f

/** The channel rail's stops (views.md "Channel rail"): closed, the icon rail, and the wider drawer with names. */
enum class RailStage { Closed, Icons, Labels }

/**
 * Where a released two-stage drawer settles (views.md "Channel rail"). [position] is its revealed
 * width in px, [stops] the px of closed, icons and labels (closed is left out where the rail can't
 * close, so the first stop is the lowest). A flick faster than [flickPx] goes on to the next stop in
 * its direction; otherwise the nearest stop wins.
 */
fun railSnap(position: Float, velocityPx: Float, flickPx: Float, icons: Float, labels: Float, canClose: Boolean = true): RailStage {
    val stops = buildList {
        if (canClose) add(RailStage.Closed to 0f)
        add(RailStage.Icons to icons)
        add(RailStage.Labels to labels)
    }
    return when {
        velocityPx > flickPx -> stops.firstOrNull { it.second > position + 0.5f }?.first ?: stops.last().first
        velocityPx < -flickPx -> stops.lastOrNull { it.second < position - 0.5f }?.first ?: stops.first().first
        else -> stops.minBy { abs(it.second - position) }.first
    }
}

/** Positive release velocity reveals search. At exactly halfway, a slow release hides it. */
internal fun shouldShowSearch(fraction: Float, velocityPx: Float, flickPx: Float): Boolean = when {
    velocityPx > flickPx -> true
    velocityPx < -flickPx -> false
    else -> fraction > SnapFraction
}

/**
 * A panel that follows the finger between hidden (0) and shown (1) and springs to one of the two on
 * release (views.md "Channel rail", "Search and filters"). The search area and the rail each have one.
 */
class SnapReveal(
    initiallyOpen: Boolean = false,
    private val stiffness: Float = Spring.StiffnessMediumLow,
) {
    /** 0 hidden … 1 shown, following the finger or the settling spring. */
    var fraction by mutableFloatStateOf(if (initiallyOpen) 1f else 0f)
        private set
    /** Where the panel is headed or has settled; what is persisted and what Back looks at. */
    var open by mutableStateOf(initiallyOpen)
        private set
    /** The panel's size in px along the drag axis, set by its layout. */
    var extent by mutableFloatStateOf(0f)
    /** Called after a user gesture or a toggle decides the panel's state. */
    var onSettle: ((Boolean) -> Unit)? = null
    private var job: Job? = null

    val isPartial: Boolean get() = fraction > 0f && fraction < 1f
    internal val needsSettle: Boolean get() = fraction != (if (open) 1f else 0f)
    internal var hasUnreleasedDrag by mutableStateOf(false)
        private set

    /** Moves by [deltaPx] (clamped); returns the px actually moved. */
    fun dragBy(deltaPx: Float): Float {
        if (extent <= 0f) return 0f
        job?.cancel(); job = null
        val before = fraction
        fraction = (fraction + deltaPx / extent).coerceIn(0f, 1f)
        if (fraction != before) hasUnreleasedDrag = true
        return (fraction - before) * extent
    }

    /** Springs to the state the release implies: a fast flick wins, otherwise the nearer end. */
    fun settle(scope: CoroutineScope, velocityPx: Float, flickPx: Float) {
        val target = when {
            velocityPx > flickPx -> true
            velocityPx < -flickPx -> false
            else -> fraction >= SnapFraction
        }
        animateTo(scope, target, velocityPx)
    }

    fun animateTo(
        scope: CoroutineScope,
        show: Boolean,
        velocityPx: Float = 0f,
        onFinished: () -> Unit = {},
    ) {
        hasUnreleasedDrag = false
        job?.cancel(); job = null
        val changed = open != show
        open = show
        if (changed) onSettle?.invoke(show)
        val target = if (show) 1f else 0f
        if (fraction == target) {
            onFinished()
            return
        }
        val v = if (extent > 0f) velocityPx / extent else 0f
        job = scope.launch {
            animate(fraction, target, v, spring(dampingRatio = Spring.DampingRatioNoBouncy, stiffness = stiffness)) { value, _ ->
                fraction = value.coerceIn(0f, 1f)
            }
            fraction = target
            onFinished()
        }
    }

    /** Jumps without animation, e.g. when the remembered state is restored. Does not call [onSettle]. */
    fun snapTo(show: Boolean) {
        job?.cancel(); job = null
        hasUnreleasedDrag = false
        open = show
        fraction = if (show) 1f else 0f
    }
}

/**
 * The hub's state that the app itself acts on (views.md "Search and filters"): the query, filters,
 * channel, search area and rail, which a notification or Settings can change while another screen
 * is on top. The rail's open state and the channel are also global preferences (data-model.md
 * "Preferences"). The scroll position and everything else stay with the hub screen, which stays
 * alive under the other screens (views.md "Opening screens").
 */
class HubChrome(private val api: Api, private val scope: CoroutineScope) {
    val rail = SnapReveal()
    val search = SnapReveal(stiffness = Spring.StiffnessMedium)
    var filter by mutableStateOf(HubFilter())
    /** Search mode, the query and the type chip (views.md "Search and filters"). */
    val searchSession = SearchSession()
    var channel by mutableStateOf<RailChannel?>(null)
        private set
    /** A selection change resets scrolling. Loading or updating the selected entry leaves it alone. */
    internal var railScopeRevision by mutableIntStateOf(0)
        private set
    /** The remembered channel's key until the accounts and labels it names are loaded. */
    var pendingChannel: String? = null
        private set
    /** The rail's order, visibility and grouping (views.md "Channel rail"), a global preference. */
    var railLayout by mutableStateOf(RailLayout())
        private set
    private val railLayoutWrites = Mutex()
    /** The rail's edit mode; not remembered. */
    var railEdit by mutableStateOf(RailEdit())
    /** The keys of the rail's expanded groups (views.md "Channel rail"), a global preference. */
    var railExpanded by mutableStateOf(emptySet<String>())
        private set
    var calendarView by mutableStateOf(CalendarView.Schedule)
        private set
    private val calendarViewWrite = Mutex()
    /** True once the remembered preferences were read (or failed to). */
    var loaded by mutableStateOf(false)
        private set

    /** The rail's second stage, the wider drawer with names (views.md "Channel rail"). */
    val railLabels = SnapReveal()

    /** The rail's stage now. */
    val railStage: RailStage get() = when {
        !rail.open -> RailStage.Closed
        railLabels.open -> RailStage.Labels
        else -> RailStage.Icons
    }

    init {
        rail.onSettle = { open -> save(RAIL_OPEN, if (open) "1" else "") }
        railLabels.onSettle = { open -> save(RAIL_LABELS, if (open) "1" else "") }
    }

    /** Closes the drawer fully, from either stage: a tap on the scrim, or Back at labels. */
    fun closeRail(scope: CoroutineScope, permanent: Boolean) {
        if (!permanent) rail.animateTo(scope, false)
        railLabels.animateTo(scope, false)
    }

    internal suspend fun load() {
        try {
            val p = api.prefs()
            rail.snapTo(p[RAIL_OPEN] == "1")
            railLabels.snapTo(p[RAIL_LABELS] == "1")
            pendingChannel = p[CHANNEL]?.ifBlank { null }?.let(::migrateRailKey)
            railLayout = RailLayout.decode(p[RAIL_LAYOUT])
            railExpanded = decodeRailExpanded(p[RAIL_EXPANDED])
            calendarView = CalendarView.fromSetting(p[CALENDAR_VIEW])
        } catch (e: Exception) {
            e.rethrowCancellation()
        } finally {
            loaded = true
        }
    }

    internal fun applyExchangedPreferences(event: JsonObject) {
        event.exchangedPreference(CALENDAR_VIEW)?.let { calendarView = CalendarView.fromSetting(it) }
        event.exchangedPreference(RAIL_LABELS)?.let {
            val show = it == "1"
            if (railLabels.open != show) railLabels.snapTo(show)
        }
    }

    fun pick(c: RailChannel?, rememberChannel: Boolean = true) {
        if ((channel?.key ?: pendingChannel) != c?.key) {
            railScopeRevision++
            search.snapTo(searchSession.searching || filter != HubFilter())
        }
        pendingChannel = null
        channel = c
        if (rememberChannel) save(CHANNEL, c?.key ?: "")
    }

    fun selectCalendarView(view: CalendarView) {
        if (calendarView == view) return
        calendarView = view
        scope.launch {
            calendarViewWrite.withLock {
                try { api.setPref(key = CALENDAR_VIEW, value = view.settingKey) }
                catch (e: Exception) { e.rethrowCancellation() }
            }
        }
    }

    /** Saves the rail's layout preferences. */
    fun saveRailLayout(l: RailLayout) {
        if (l == railLayout) return
        railLayout = l
        scope.launch {
            railLayoutWrites.withLock {
                if (l == railLayout) writePref(RAIL_LAYOUT, l.encode())
            }
        }
    }

    /** Saves which of the rail's groups are expanded. */
    fun saveRailExpanded(keys: Set<String>) {
        if (keys == railExpanded) return
        railExpanded = keys
        save(RAIL_EXPANDED, encodeRailExpanded(keys))
    }

    /**
     * Swaps the selected channel for its current version with the same key (a group whose members
     * changed), without saving: the key, which is what is remembered, is the same.
     */
    fun refreshSelected(current: List<RailChannel>) {
        val c = channel ?: return
        val now = current.firstOrNull { it.key == c.key } ?: return
        if (now != c) channel = now
    }

    /** Resolves the remembered channel against the current channels; true when the channel changed. */
    fun resolvePending(channels: List<RailChannel>): Boolean {
        val key = pendingChannel ?: return false
        pendingChannel = null
        val c = channels.firstOrNull { it.key == key } ?: return false
        channel = c
        return true
    }

    private fun save(key: String, value: String) {
        scope.launch { writePref(key, value) }
    }

    private suspend fun writePref(key: String, value: String) {
        try { api.setPref(0, key, value) } catch (e: Exception) { e.rethrowCancellation() }
    }

    companion object {
        const val RAIL_OPEN = "hub.rail_open"
        const val RAIL_LABELS = "hub.rail_labels"
        const val CHANNEL = "hub.channel"
        const val RAIL_LAYOUT = "hub.rail_layout"
        const val RAIL_EXPANDED = "hub.rail_expanded"
        internal const val CALENDAR_VIEW = "calendar.view"
    }
}

/** The hub's state, held by the app so it survives navigating away from the hub. */
@Composable
fun rememberHubChrome(api: Api): HubChrome {
    val scope = rememberCoroutineScope()
    val chrome = remember(api) { HubChrome(api, scope) }
    LaunchedEffect(chrome) {
        launch(start = CoroutineStart.UNDISPATCHED) { api.client.events.collect(chrome::applyExchangedPreferences) }
        chrome.load()
    }
    return chrome
}

/** How far a swipe left must pull the hub, past the closed rail, to switch profile. */
val ProfileSwipeDistance = 96.dp

/**
 * The hook for switching profile by swiping left with the rail closed (views.md "Channel rail").
 * [onSwitch] gets +1 for the next profile. [indicator] fills the strip the hub uncovers on the right
 * while the finger pulls, with the pull's progress from 0 to 1 (1 = released here switches).
 */
class ProfileSwipe(
    val onSwitch: (direction: Int) -> Unit,
    val indicator: @Composable (progress: Float) -> Unit = { DefaultProfileIndicator(it) },
)

/** A round arrow that grows and darkens as the pull approaches the switch point. */
@Composable
fun DefaultProfileIndicator(progress: Float) {
    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
        val done = progress >= 1f
        Box(
            Modifier.size(40.dp).graphicsLayer {
                val s = 0.6f + 0.4f * progress.coerceIn(0f, 1f)
                scaleX = s; scaleY = s; alpha = progress.coerceIn(0f, 1f)
            }.clip(CircleShape)
                .background(if (done) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.surfaceVariant),
            contentAlignment = Alignment.Center,
        ) {
            Icon(Glyphs.Back, contentDescription = "Next profile",
                tint = if (done) MaterialTheme.colorScheme.onPrimary else MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.size(20.dp).graphicsLayer { rotationZ = 180f })
        }
    }
}

/**
 * The hub page with the channel rail as a left column (views.md "Channel rail"). The rail slides in
 * with the finger and narrows [content] to the space beside it; [permanent] shows it always. With the
 * rail closed (or permanent), a swipe left pulls the hub aside for [profileSwipe] when there is one.
 */
@Composable
fun HubRailLayout(
    state: SnapReveal,
    permanent: Boolean,
    railWidth: Dp,
    rail: @Composable () -> Unit,
    profileSwipe: ProfileSwipe? = null,
    /** [PointerEventPass.Initial] claims horizontal swipes before children with their own (the timeline). */
    pass: PointerEventPass = PointerEventPass.Main,
    /** False keeps the rail from being swiped open (closing still works). */
    swipeEnabled: Boolean = true,
    /**
     * The second stage (views.md "Channel rail"): 0 at icons, 1 at the wider drawer with names, which
     * slides over [content] behind a scrim. Null keeps the rail to one stage.
     */
    labels: SnapReveal? = null,
    labelsWidth: Dp = railWidth,
    /** Widens the editor without changing the remembered labels stage. */
    onDismissRailEditor: (() -> Unit)? = null,
    /** A persistent desktop sidebar switches widths through its own control. */
    railGestures: Boolean = true,
    content: @Composable () -> Unit,
) {
    val scope = rememberCoroutineScope()
    val density = LocalDensity.current
    val widthPx = with(density) { railWidth.toPx() }
    val flickPx = with(density) { SnapVelocity.toPx() }
    val peekPx = with(density) { ProfileSwipeDistance.toPx() }
    // The profile pull: 0 at rest, 1 when the hub is pulled the full switch distance to the left.
    val peek = remember { SnapReveal() }
    BoxWithConstraints(Modifier.fillMaxSize()) {
    // The drawer never covers the whole window: the last rail's width of the hub stays in view.
    val fullPx = with(density) { labelsWidth.coerceAtMost(maxWidth - railWidth).toPx() }
    val extraPx = (fullPx - widthPx).coerceAtLeast(0f)
    val drawer = labels?.takeIf { extraPx > 0f }
    val editingRail = onDismissRailEditor != null
    SideEffect { state.extent = widthPx; peek.extent = peekPx; labels?.extent = extraPx }
    val profile by rememberUpdatedState(profileSwipe)
    // The two stages as one revealed width: the icon rail slides in, then the drawer widens.
    fun position(): Float = (if (permanent) 1f else state.fraction) * widthPx + (drawer?.fraction ?: 0f) * extraPx
    fun dragDrawer(d: Float) {
        val l = drawer ?: return
        if (d > 0f) {
            val rest = if (permanent || state.fraction >= 1f) d else d - state.dragBy(d)
            if (rest > 0f) l.dragBy(rest)
        } else {
            val rest = d - l.dragBy(d)
            if (rest < 0f && !permanent) state.dragBy(rest)
        }
    }
    fun settleDrawer(v: Float) {
        val l = drawer ?: return
        val stage = railSnap(position(), v, flickPx, widthPx, widthPx + extraPx, canClose = !permanent)
        if (!permanent) state.animateTo(scope, stage != RailStage.Closed, v)
        l.animateTo(scope, stage == RailStage.Labels, v)
    }
    val gestures = if (editingRail || !railGestures) Modifier else Modifier.pointerInput(state, widthPx, permanent, pass, swipeEnabled, drawer, extraPx) {
        val tracker = VelocityTracker()
        awaitEachGesture {
            val down = awaitFirstDown(requireUnconsumed = false, pass = pass)
            tracker.resetTracking()
            tracker.addPosition(down.uptimeMillis, down.position)
            var dx = 0f
            var dy = 0f
            // What the locked swipe moves: the rail, the profile pull, or nothing yet.
            var target: SnapReveal? = null
            while (true) {
                val event = awaitPointerEvent(pass)
                val change = event.changes.firstOrNull { it.id == down.id } ?: break
                if (!change.pressed) {
                    val t = target
                    if (t != null) {
                        tracker.addPosition(change.uptimeMillis, change.position)
                        val v = tracker.calculateVelocity().x
                        if (t === peek) {
                            // Released at the switch point or flicked left: switch, then the hub springs back.
                            if (peek.fraction >= 1f || (v < -flickPx && peek.fraction > 0.3f)) profile?.onSwitch?.invoke(1)
                            peek.animateTo(scope, false, -v)
                        } else if (t === drawer) {
                            settleDrawer(v)
                        } else {
                            t.settle(scope, v, flickPx)
                        }
                    }
                    break
                }
                if (target == null) {
                    // A child that claimed the gesture first (list scroll, chip row, long-press) owns it.
                    if (change.isConsumed) break
                    val d = change.positionChange()
                    dx += d.x; dy += d.y
                    tracker.addPosition(change.uptimeMillis, change.position)
                    if (abs(dx) <= viewConfiguration.touchSlop && abs(dy) <= viewConfiguration.touchSlop) continue
                    if (abs(dx) <= abs(dy) * HorizontalLock) break
                    target = when {
                        // With two stages, one swipe moves through both: icons, then the drawer.
                        drawer != null && dx > 0f && swipeEnabled && drawer.fraction < 1f -> drawer
                        drawer != null && dx < 0f && (drawer.fraction > 0f || (!permanent && state.fraction > 0f)) -> drawer
                        !permanent && swipeEnabled && dx > 0f && state.fraction < 1f -> state
                        !permanent && dx < 0f && state.fraction > 0f -> state
                        dx < 0f && (permanent || state.fraction == 0f) && profile != null -> peek
                        else -> null
                    }
                    if (target == null) break
                    change.consume()
                } else {
                    val d = change.positionChange().x
                    change.consume()
                    tracker.addPosition(change.uptimeMillis, change.position)
                    if (target === peek) peek.dragBy(-d) else if (target === drawer) dragDrawer(d) else state.dragBy(d)
                }
            }
        }
    }
    val indicator: @Composable () -> Unit = { profileSwipe?.indicator?.invoke(peek.fraction) }
    // At labels the uncovered hub is dimmed; tapping it closes the drawer fully (views.md "Channel rail").
    val scrim: @Composable () -> Unit = {
        val f = if (editingRail) 1f else drawer?.fraction ?: 0f
        if (f > 0f) Box(Modifier.fillMaxSize().graphicsLayer { alpha = f }.background(MaterialTheme.colorScheme.scrim.copy(alpha = 0.32f))
            .pointerInput(drawer, permanent, onDismissRailEditor) {
                // Only a tap closes: a swipe on the scrim is the drawer's, and steps it down a stage.
                awaitEachGesture {
                    val down = awaitFirstDown(requireUnconsumed = false)
                    while (true) {
                        val c = awaitPointerEvent().changes.firstOrNull { it.id == down.id } ?: break
                        if ((c.position - down.position).getDistance() > viewConfiguration.touchSlop) break
                        if (!c.pressed) {
                            if (onDismissRailEditor != null) onDismissRailEditor()
                            else {
                                if (!permanent) state.animateTo(scope, false)
                                drawer?.animateTo(scope, false)
                            }
                            break
                        }
                    }
                }
            })
    }
    Layout(
        contents = listOf(rail, content, indicator, scrim),
        modifier = gestures.clipToBounds(),
    ) { measurables, constraints ->
        val (railMeasurables, contentMeasurables, indicatorMeasurables, scrimMeasurables) = measurables
        val w = constraints.maxWidth
        val h = constraints.maxHeight
        val railPx = widthPx.roundToInt().coerceAtMost(w)
        val offset = if (permanent) railPx else (state.fraction * railPx).roundToInt()
        val pull = (peek.fraction * peekPx).roundToInt()
        val fixedH = if (constraints.hasBoundedHeight) Constraints.fixedHeight(h) else Constraints()
        // The drawer's width: the icon rail plus the share of the second stage revealed.
        val labelFraction = if (editingRail) 1f else drawer?.fraction ?: 0f
        val drawnPx = (railPx + labelFraction * extraPx).roundToInt().coerceAtMost(w)
        val railPlaceables = if (offset > 0) railMeasurables.map {
            it.measure(Constraints(drawnPx, drawnPx, fixedH.minHeight, fixedH.maxHeight))
        } else emptyList()
        val scrimPlaceables = if (drawnPx > railPx && offset > 0) scrimMeasurables.map {
            it.measure(Constraints(w - offset, w - offset, fixedH.minHeight, fixedH.maxHeight))
        } else emptyList()
        val contentW = (w - offset).coerceAtLeast(0)
        val contentPlaceables = contentMeasurables.map {
            it.measure(Constraints(contentW, contentW, fixedH.minHeight, fixedH.maxHeight))
        }
        val indicatorPlaceables = if (pull > 0) indicatorMeasurables.map {
            it.measure(Constraints(pull, pull, fixedH.minHeight, fixedH.maxHeight))
        } else emptyList()
        layout(w, h) {
            // The profile pull slides the hub (not the rail) left without re-measuring it.
            contentPlaceables.forEach { it.placeRelative(offset - pull, 0) }
            indicatorPlaceables.forEach { it.placeRelative(w - pull, 0) }
            scrimPlaceables.forEach { it.placeRelative(offset, 0) }
            // Drawn last: at labels the drawer slides over the hub.
            railPlaceables.forEach { it.placeRelative(offset - railPx, 0) }
        }
    }
    }
}

/** A search dismissal must be upward and vertically dominant. */
internal fun isUpwardSearchDrag(delta: Offset, minDistance: Float): Boolean =
    -delta.y >= minDistance && -delta.y > abs(delta.x) * HorizontalLock

internal class SearchDismissSwipe(private val scope: CoroutineScope) {
    private var position by mutableFloatStateOf(0f)
    var extent by mutableFloatStateOf(0f)
    val distance: Float get() = position.coerceIn(0f, extent)
    private var dragging = false
    private var closing = false
    private var settling: Job? = null

    fun begin(): Float? {
        if (dragging || closing) return null
        settling?.cancel()
        dragging = true
        return distance
    }

    fun dragTo(value: Float) {
        if (dragging) position = value.coerceIn(0f, extent)
    }

    fun finish(completed: Boolean, onDismiss: () -> Unit) {
        if (!dragging) return
        dragging = false
        closing = completed
        settling = scope.launch {
            val target = if (completed) 1f else 0f
            val start = if (extent > 0f) distance / extent else target
            if (start != target) {
                animate(start, target, animationSpec = spring(dampingRatio = Spring.DampingRatioNoBouncy)) { value, _ ->
                    position = value.coerceIn(0f, 1f) * extent
                }
            }
            if (completed) onDismiss()
        }
    }

    fun reset() {
        settling?.cancel()
        settling = null
        dragging = false
        closing = false
        position = 0f
    }
}

/** Translate the drawn content inside the stationary pointer target. */
internal fun Modifier.moveWithSearchSwipe(swipe: SearchDismissSwipe?): Modifier =
    if (swipe == null) this else graphicsLayer { translationY = -swipe.distance }

/** The header and non-scrolling search views share one upward dismissal gesture. */
@Composable
internal fun Modifier.dismissSearchOnSwipe(swipe: SearchDismissSwipe?, onDismiss: () -> Unit): Modifier {
    if (swipe == null) return this
    val dismiss by rememberUpdatedState(onDismiss)
    return pointerInput(swipe) {
        val dismissDistance = 40.dp.toPx()
        val slop = viewConfiguration.touchSlop
        awaitEachGesture {
            val down = awaitFirstDown(requireUnconsumed = false)
            var dragStart: Float? = null
            var completed = false
            try {
                while (true) {
                    val change = awaitPointerEvent().changes.singleOrNull() ?: break
                    if (change.id != down.id || change.isConsumed) break
                    val delta = change.position - down.position
                    if (!change.pressed) {
                        if (dragStart != null) {
                            completed = isUpwardSearchDrag(delta, dismissDistance)
                            change.consume()
                        }
                        break
                    }
                    if (dragStart == null) {
                        if (abs(delta.x) <= slop && abs(delta.y) <= slop) continue
                        if (!isUpwardSearchDrag(delta, slop)) break
                        dragStart = swipe.begin() ?: break
                    }
                    swipe.dragTo(dragStart - delta.y)
                    change.consume()
                }
            } finally {
                if (dragStart != null) swipe.finish(completed) { dismiss() }
            }
        }
    }
}

/**
 * The search area above the list (views.md "Search and filters"): [header] is revealed by pulling the
 * list in [body] down from its top when [revealByPull], and hidden by pushing up. It snaps on release;
 * [pinned] keeps it shown. Without [revealByPull] the area only opens through [state] (the hub's
 * Search button), and a pull past the top is left to the parent (pull-to-refresh).
 */
@Composable
internal fun PullDownReveal(
    state: SnapReveal,
    pinned: Boolean,
    modifier: Modifier = Modifier,
    onHidden: () -> Unit = {},
    onShown: () -> Unit = {},
    dismissSwipe: SearchDismissSwipe? = null,
    keepHeaderOnDismiss: Boolean = false,
    onSwipeDismiss: () -> Unit = {},
    revealByPull: Boolean = true,
    header: @Composable () -> Unit,
    body: @Composable () -> Unit,
) {
    val pullReveals by rememberUpdatedState(revealByPull)
    val scope = rememberCoroutineScope()
    val flickPx = with(LocalDensity.current) { SnapVelocity.toPx() }
    val isPinned by rememberUpdatedState(pinned)
    val hidden by rememberUpdatedState(onHidden)
    val shown by rememberUpdatedState(onShown)
    var pointerDown by remember(state) { mutableStateOf(false) }
    LaunchedEffect(state, pinned) { if (pinned) state.snapTo(true) }
    fun release(velocity: Float): Boolean {
        if (!state.hasUnreleasedDrag) return false
        if (isPinned) {
            state.snapTo(true)
            return false
        }
        val show = shouldShowSearch(state.fraction, velocity, flickPx)
        val moves = state.fraction != (if (show) 1f else 0f)
        if (!show) hidden()
        // Use release velocity for the decision; start the spring at rest so a slow
        // release against the target changes direction immediately.
        state.animateTo(scope, show) {
            if (show && !isPinned) shown()
        }
        return moves
    }

    val releaseAfterIdle by rememberUpdatedState { release(0f) }
    // Mouse wheel and trackpad events can move nested scrolling without a release or fling.
    // Wait for them to stop without interrupting a finger held on the screen.
    LaunchedEffect(state) {
        snapshotFlow {
            state.fraction.takeIf { state.hasUnreleasedDrag && !pointerDown && !isPinned }
        }.collectLatest { partial ->
            if (partial != null) {
                delay(80L)
                releaseAfterIdle()
            }
        }
    }
    val observePointer = Modifier.pointerInput(state) {
        awaitPointerEventScope {
            try {
                while (true) {
                    pointerDown = awaitPointerEvent(PointerEventPass.Initial).changes.any { it.pressed }
                }
            } finally {
                pointerDown = false
            }
        }
    }
    val connection = remember(state, flickPx) {
        object : NestedScrollConnection {
            override fun onPreScroll(available: Offset, source: NestedScrollSource): Offset {
                // Pushing up hides a shown area before the list scrolls.
                if (source != NestedScrollSource.UserInput || available.y >= 0f || isPinned || state.fraction <= 0f) return Offset.Zero
                return Offset(0f, state.dragBy(available.y))
            }

            override fun onPostScroll(consumed: Offset, available: Offset, source: NestedScrollSource): Offset {
                // Pulling down past the list's top reveals the area, following the finger.
                if (!pullReveals || source != NestedScrollSource.UserInput || available.y <= 0f || isPinned || state.fraction >= 1f) return Offset.Zero
                return Offset(0f, state.dragBy(available.y))
            }

            override suspend fun onPreFling(available: Velocity): Velocity {
                return if (release(available.y)) Velocity(0f, available.y) else Velocity.Zero
            }
        }
    }
    val dragHeader = if (pinned) Modifier.dismissSearchOnSwipe(dismissSwipe, onSwipeDismiss) else if (!revealByPull) Modifier else Modifier.draggable(
        rememberDraggableState { delta -> if (!isPinned) state.dragBy(delta) },
        Orientation.Vertical,
        onDragStopped = { v -> release(v) },
    )
    Layout(
        contents = listOf({ Box(dragHeader.moveWithSearchSwipe(dismissSwipe)) { header() } }, body),
        modifier = modifier.clipToBounds().then(observePointer).nestedScroll(connection),
    ) { (headerMeasurables, bodyMeasurables), constraints ->
        val w = constraints.maxWidth
        val h = constraints.maxHeight
        val loose = constraints.copy(minHeight = 0, maxHeight = Constraints.Infinity)
        val headerPlaceables = headerMeasurables.map { it.measure(loose) }
        val headerH = headerPlaceables.maxOfOrNull { it.height } ?: 0
        if (headerH > 0) state.extent = headerH.toFloat()
        val offset = if (isPinned) headerH else (state.fraction * headerH).roundToInt()
        val closedOffset = if (keepHeaderOnDismiss) headerH else 0
        dismissSwipe?.extent = (offset - closedOffset).coerceAtLeast(0).toFloat()
        val bodyH = if (constraints.hasBoundedHeight) (h - offset).coerceAtLeast(0) else Constraints.Infinity
        val bodyPlaceables = bodyMeasurables.map {
            it.measure(constraints.copy(minHeight = if (bodyH == Constraints.Infinity) 0 else bodyH, maxHeight = bodyH))
        }
        layout(w, h) {
            if (offset > 0) headerPlaceables.forEach { it.placeRelative(0, offset - headerH) }
            bodyPlaceables.forEach { it.placeRelative(0, offset) }
        }
    }
}

