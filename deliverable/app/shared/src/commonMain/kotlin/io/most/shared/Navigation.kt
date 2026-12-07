package io.most.shared

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.SaveableStateHolder
import androidx.compose.runtime.saveable.Saver
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.layout
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.launch
import kotlinx.serialization.KSerializer
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json

/**
 * One screen on the back stack (views.md "Opening screens"). The [id] is unique within its stack,
 * so two equal screens on the stack (the same person twice) still keep separate state.
 */
@Serializable
data class StackEntry(val id: Long, val screen: Screen)

/** The app's back stack: the hub at the bottom, the shown screen on top. */
class BackStack private constructor(initial: List<StackEntry>, private var nextId: Long) {
    constructor(vararg screens: Screen) : this(emptyList(), 0L) {
        screens.forEach { push(it) }
    }

    /** Bottom first; observable, so the host animates every change. */
    val entries = mutableStateListOf<StackEntry>().apply { addAll(initial) }
    val screens: List<Screen> get() = entries.map { it.screen }
    val top: StackEntry get() = entries.last()
    val size: Int get() = entries.size

    fun push(screen: Screen) {
        entries.add(StackEntry(nextId++, screen))
    }

    /** Picking a different conversation beside the Hub replaces its detail stack. */
    internal fun openHubConversation(screen: Screen, split: Boolean) {
        if (split) popToRoot()
        push(screen)
    }

    /** Closes the top screen; the bottom one stays. */
    fun pop(): Boolean {
        if (entries.size <= 1) return false
        entries.removeAt(entries.lastIndex)
        return true
    }

    /** Puts [screen] in the top screen's place. */
    fun replace(screen: Screen) {
        entries.removeAt(entries.lastIndex)
        push(screen)
    }

    /** Open the full chat. From a chat's own profile, replace the filtered chat with the full view. */
    fun openChatFromProfile(personId: Long) {
        val previous = entries.getOrNull(entries.size - 2)?.screen as? Screen.Person
        if (previous?.personId == personId) pop()
        replace(Screen.Person(personId))
    }

    fun popToRoot() {
        while (entries.size > 1) entries.removeAt(entries.lastIndex)
    }

    /** The stack as text, so it survives Android stopping the app (views.md "Opening screens"). */
    fun save(): String = json.encodeToString(SavedStack.serializer(), SavedStack(entries.toList(), nextId))

    @Serializable
    private class SavedStack(val entries: List<StackEntry>, val nextId: Long)

    companion object {
        private val json = Json { ignoreUnknownKeys = true }

        /** The stack [save] wrote, or null when the text does not read back as one. */
        fun restore(saved: String): BackStack? = try {
            val s = json.decodeFromString(SavedStack.serializer(), saved)
            if (s.entries.isEmpty() || s.entries.map { it.id }.toSet().size != s.entries.size) null
            else BackStack(s.entries, maxOf(s.nextId, s.entries.maxOf { it.id } + 1))
        } catch (e: Exception) {
            null
        }

        val Saver: Saver<BackStack, String> = Saver(save = { it.save() }, restore = { restore(it) })
    }
}

/** How the top of the stack changed. */
enum class NavDirection(
    /** How open the front screen is at the start (1 = covering the one below). */
    val from: Float,
    /** And at the end. */
    val to: Float,
) {
    /** A screen opened on top: it slides in from the right. */
    Push(0f, 1f),

    /** The top screen closed: it slides out to the right, uncovering the one below. */
    Pop(1f, 0f),

    /** A screen took the top one's place: it slides in like [Push]. */
    Replace(0f, 1f),
}

/** A change between two screens: [front] slides over [back]. */
data class NavTransition(val back: StackEntry, val front: StackEntry, val direction: NavDirection)

/** How the top changed from [before] to [after]; null when the same screen is on top. */
fun navDirection(before: List<StackEntry>, after: List<StackEntry>): NavDirection? {
    val was = before.lastOrNull() ?: return null
    val now = after.lastOrNull() ?: return null
    return when {
        was.id == now.id -> null
        before.any { it.id == now.id } -> NavDirection.Pop
        after.any { it.id == was.id } -> NavDirection.Push
        else -> NavDirection.Replace
    }
}

/** The transition between the shown stack [before] and the stack [after], or null with no change. */
fun navTransition(before: List<StackEntry>, after: List<StackEntry>): NavTransition? =
    when (val d = navDirection(before, after)) {
        null -> null
        NavDirection.Pop -> NavTransition(back = after.last(), front = before.last(), direction = d)
        else -> NavTransition(back = before.last(), front = after.last(), direction = d)
    }

/**
 * The entries composed right now: the hub, covered Maps and Graphs, and the two screens of a running
 * transition or the top screen. Bottom first, in drawing order.
 */
fun composedEntries(stack: List<StackEntry>, transition: NavTransition?): List<StackEntry> {
    val shown = if (transition != null) listOf(transition.back, transition.front) else listOfNotNull(stack.lastOrNull())
    // Retain the viewport and data for each covered Map or Graph on the stack.
    val covered = stack.filter { entry ->
        (entry.screen is Screen.GraphMap || entry.screen is Screen.GraphNetwork) && shown.none { it.id == entry.id }
    }
    return (listOfNotNull(stack.firstOrNull()) + covered + shown).distinctBy { it.id }
}

/** How the two screens of a transition draw, at [open] (0 = front gone, 1 = front covering). */
data class NavLayers(
    /** The front screen's shift right, as a fraction of the width. */
    val frontShift: Float,
    val frontAlpha: Float,
    /** The back screen's shift (negative: left), as a fraction of the width. */
    val backShift: Float,
    /** The black veil over the back screen. */
    val backDim: Float,
)

/** How far the screen below moves left while covered. */
const val NavBackShift = 0.25f

/** How dark the screen below gets while covered. */
const val NavBackDim = 0.3f

/** The layers at [open]: a slide from the right, or with [reducedMotion] a cross-fade in place. */
fun navLayers(open: Float, reducedMotion: Boolean): NavLayers {
    val o = open.coerceIn(0f, 1f)
    return if (reducedMotion) NavLayers(frontShift = 0f, frontAlpha = o, backShift = 0f, backDim = 0f)
    else NavLayers(frontShift = 1f - o, frontAlpha = 1f, backShift = -NavBackShift * o, backDim = NavBackDim * o)
}

private val saverJson = Json { ignoreUnknownKeys = true }

/** Saves a serializable value with a screen's state, as text. */
fun <T> jsonSaver(serializer: KSerializer<T>): Saver<T, String> = Saver(
    save = { saverJson.encodeToString(serializer, it) },
    restore = { try { saverJson.decodeFromString(serializer, it) } catch (e: Exception) { null } },
)

/** True for the screen on top of the stack, the one Back acts on; false under it. */
val LocalScreenActive = compositionLocalOf { true }

internal val LocalPersistentHubRail = compositionLocalOf { false }
internal val LocalConversationBackVisible = compositionLocalOf { true }

internal fun showConversationBack(split: Boolean, previous: Screen?): Boolean =
    !split || previous != Screen.Hub

private val HubPaneMinimum = 300.dp
private val DetailPaneMinimum = 360.dp
private val HubPaneMaximum = 520.dp

/** The Hub including its existing rail still needs a readable list beside the destination. */
internal fun hubPaneWidth(width: Dp, desktop: Boolean = false): Dp? {
    val minimum = if (desktop) DesktopExpandedRailWidth + DesktopMinimumInboxWidth else HubPaneMinimum
    if (width < minimum + DetailPaneMinimum) return null
    return (width * 0.42f).coerceIn(minimum, minOf(HubPaneMaximum, width - DetailPaneMinimum))
}

@Composable
private fun EmptyConversationPane(modifier: Modifier = Modifier) {
    Box(modifier, contentAlignment = Alignment.Center) {
        Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Icon(MuxLogo, contentDescription = null, tint = Color.Unspecified, modifier = Modifier.size(34.dp).alpha(0.48f))
            Text("Select a conversation", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

/** Each of [entries] in its own saved state, keyed by its id, so its state comes back with it. */
@Composable
fun NavEntries(entries: List<StackEntry>, holder: SaveableStateHolder, content: @Composable (StackEntry) -> Unit) {
    for (e in entries) key(e.id) {
        holder.SaveableStateProvider(e.id) { content(e) }
    }
}

/** A back stack starting with [start], saved with the app's state so it survives Android stopping the app. */
@Composable
fun rememberBackStack(vararg start: Screen): BackStack =
    rememberSaveable(saver = BackStack.Saver) { BackStack(*start) }

/** How long a slide may stay part-way with no back gesture moving it before it is snapped to its end. */
const val NavSettleTimeoutMs = 1000L

/** How long a back gesture may go without reporting progress before it counts as lost and settles. */
const val NavGestureStaleMs = 4000L

/**
 * The slide between the screens of [stack] (views.md "Opening screens"): the stack as last shown at
 * rest, the back gesture's preview of a pop, and how open the front screen is.
 *
 * Every path comes to rest. A change of the stack always ends with [settled] equal to the stack it
 * played to, also when its animation is interrupted or its coroutine cancelled. A cancelled gesture
 * settles the screen back in place. A back gesture moves the screens only while no change of the
 * stack is playing, so it can never take over a slide that is still running. [watch] snaps anything
 * still part-way after [NavSettleTimeoutMs] (or after a gesture that went silent for
 * [NavGestureStaleMs]) to its end.
 */
@Stable
class NavMotion(private val stack: BackStack) {
    /** The stack as last shown at rest; a difference from the live stack is a change still to show. */
    var settled by mutableStateOf(stack.entries.toList())
        private set

    /** The back gesture's preview of a pop, before it commits. */
    var gesture by mutableStateOf<NavTransition?>(null)
        private set

    /** True from a back gesture's first progress until it is committed or cancelled. */
    var gestureActive by mutableStateOf(false)
        private set

    /** Counts the gesture's progress events, so the watchdog restarts its wait on each one. */
    private var gestureTick by mutableStateOf(0L)

    /** The transition [open] describes; another one starts from its own start. */
    private var animating by mutableStateOf<NavTransition?>(null)

    /** How open the front screen of the transition on screen is (1 = covering the one below). */
    val open = Animatable(1f)

    /** Called with the ids of the entries that left the stack, once their slide is over. */
    var onGone: (Set<Long>) -> Unit = {}

    private fun live(): List<StackEntry> = stack.entries.toList()

    /** The change of the stack still to be shown, if any. */
    fun pending(): NavTransition? = navTransition(settled, live())

    /** The transition on screen: a change of the stack, or else the back gesture's preview. */
    fun transition(): NavTransition? = pending() ?: gesture

    /** How open the front screen of the transition on screen is. */
    fun openNow(): Float {
        val t = transition() ?: return 1f
        return if (t == animating) open.value else t.direction.from
    }

    /** Plays the stack's changes as they happen, each from the shown stack to the live one. Returns only when cancelled. */
    suspend fun run() {
        snapshotFlow { pending() }.collectLatest { t -> if (t != null) play(t, live()) }
    }

    /** Slides [t] to the stack [after], then rests there however the slide ends. */
    suspend fun play(t: NavTransition, after: List<StackEntry>) {
        try {
            if (animating != t) {
                open.snapTo(t.direction.from)
                animating = t
            }
            open.animateTo(t.direction.to, tween(if (t.direction == NavDirection.Pop) 250 else 300, easing = FastOutSlowInEasing))
        } finally {
            // Only state changes here, no suspending and no move of [open]: whatever interrupted the
            // slide keeps [open], and at rest [open] is not read.
            val now = live()
            // Done, interrupted by another change of [open], or the host left: the stack is still
            // [after], so rest there.
            if (now == after) settleAt(after)
            // A newer change of the stack took over and plays from the stack shown at rest. An entry
            // opened and closed again meanwhile was never shown at rest: forget it here.
            else (after.ids() - now.ids() - settled.ids()).takeIf { it.isNotEmpty() }?.let(onGone)
        }
    }

    private fun List<StackEntry>.ids(): Set<Long> = map { it.id }.toSet()

    /** Shows [after] at rest. A next transition snaps [open] to its own start. */
    private fun settleAt(after: List<StackEntry>) {
        val gone = settled.ids() - after.ids()
        settled = after
        animating = null
        gesture = null
        if (gone.isNotEmpty()) onGone(gone)
    }

    /** The back gesture moved to [progress] (0 = just started, 1 = all the way). */
    suspend fun gestureProgress(progress: Float) {
        gestureActive = true
        gestureTick++
        // A change of the stack is still sliding: the gesture leaves it alone.
        if (pending() != null) return
        val entries = live()
        if (entries.size < 2) return
        val g = gesture?.takeIf { it.front.id == entries.last().id }
            ?: NavTransition(entries[entries.size - 2], entries.last(), NavDirection.Pop).also { gesture = it }
        animating = g
        open.snapTo(1f - progress.coerceIn(0f, 1f))
    }

    /** The back gesture was let go without Back: the screen settles back in place. */
    suspend fun gestureCancelled() {
        gestureActive = false
        val g = gesture ?: return
        try {
            if (animating == g && pending() == null) open.animateTo(1f, tween(150))
        } finally {
            // Unless a new gesture took over, rest in place, whatever stopped the animation.
            if (!gestureActive && gesture == g) restInPlace()
        }
    }

    /** The back gesture completed Back: the top screen closes and its slide plays out. */
    fun gestureCommitted() {
        gestureActive = false
        // Nothing left to close (a second Back while the last screen was already closing): the
        // preview, if any, settles back in place.
        if (!stack.pop()) restInPlace()
    }

    /** The top screen in place, with no gesture preview. */
    private fun restInPlace() {
        if (pending() != null) return // a change of the stack plays and settles by itself
        animating = null
        gesture = null
    }

    /** Snaps whatever is part-way to its end: the live stack shown, the top screen in place. */
    fun settleNow() {
        gestureActive = false
        if (pending() != null) settleAt(live()) else restInPlace()
    }

    /**
     * The watchdog: a transition still part-way after [NavSettleTimeoutMs] with no gesture moving
     * it, or whose gesture went silent for [NavGestureStaleMs], snaps to its end; a silent gesture
     * also stops counting as active. Returns only when cancelled.
     */
    suspend fun watch() {
        snapshotFlow { Triple(transition(), gestureActive, gestureTick) }.collectLatest { (t, active, _) ->
            if (t == null && !active) return@collectLatest
            delay(if (active) NavGestureStaleMs else NavSettleTimeoutMs)
            settleNow()
        }
    }
}

/**
 * Shows [stack] (views.md "Opening screens"): the top screen, and during a change the two screens
 * sliding. Each entry keeps its saved state while it is on the stack. The hub and covered Maps and Graphs
 * stay composed underneath, measured but not drawn. Back, and on Android 14 the back gesture, pops.
 */
@Composable
fun NavHost(stack: BackStack, modifier: Modifier = Modifier, content: @Composable (Screen) -> Unit) {
    val holder = rememberSaveableStateHolder()
    val readOpenings = rememberSaveable(saver = ReadOpenings.Saver) { ReadOpenings() }
    val reducedMotion = rememberReducedMotion()
    val scope = rememberCoroutineScope()
    val motion = remember(stack) { NavMotion(stack) }
    motion.onGone = { gone -> gone.forEach { holder.removeState(it) } }
    val transition by remember(motion) { derivedStateOf { motion.transition() } }

    LaunchedEffect(motion) { motion.run() }
    LaunchedEffect(motion) { motion.watch() }

    PlatformPredictiveBackHandler(
        enabled = stack.size > 1,
        onProgress = { p -> scope.launch { motion.gestureProgress(p) } },
        onCancel = { scope.launch { motion.gestureCancelled() } },
        onBack = { scope.launch { motion.gestureCommitted() } },
    )

    fun openNow(): Float = motion.openNow()

    val topId = stack.top.id
    BoxWithConstraints(modifier.fillMaxSize().background(MaterialTheme.colorScheme.background)) {
        val desktop = platformCapabilities.resizableRail
        val splitWidth = hubPaneWidth(maxWidth, desktop)
        if (desktop && splitWidth != null && stack.top.screen == Screen.Hub) {
            EmptyConversationPane(Modifier.fillMaxSize().padding(start = splitWidth))
        }
        NavEntries(composedEntries(stack.entries, transition), holder) { e ->
            val background = MaterialTheme.colorScheme.background
            val hub = e.screen == Screen.Hub
            Box(
                Modifier.fillMaxSize()
                    // Measured always, placed (and so drawn and touchable) only while shown.
                    .layout { m, c ->
                        if (splitWidth == null) {
                            val p = m.measure(c)
                            layout(p.width, p.height) {
                                val t = transition
                                val shown = if (t != null) e.id == t.back.id || e.id == t.front.id else e.id == stack.top.id
                                if (shown) p.place(0, 0)
                            }
                        } else {
                            val hubWidth = splitWidth.roundToPx()
                            val width = if (hub) hubWidth else c.maxWidth - hubWidth
                            val pane = m.measure(c.copy(minWidth = width, maxWidth = width))
                            layout(c.maxWidth, pane.height) {
                                if (hub || e.id == stack.top.id) pane.placeRelative(if (hub) 0 else hubWidth, 0)
                            }
                        }
                    }
                    .then(if (splitWidth != null) Modifier.clipToBounds() else Modifier)
                    .graphicsLayer {
                        val t = if (splitWidth == null) transition else null
                        if (t == null) {
                            translationX = 0f; alpha = 1f
                        } else {
                            val l = navLayers(openNow(), reducedMotion)
                            if (e.id == t.front.id) {
                                translationX = l.frontShift * size.width; alpha = l.frontAlpha
                            } else {
                                translationX = l.backShift * size.width; alpha = 1f
                            }
                        }
                    }
                    .drawWithContent {
                        drawContent()
                        val t = if (splitWidth == null) transition else null
                        if (t != null && e.id == t.back.id) {
                            val dim = navLayers(openNow(), reducedMotion).backDim
                            if (dim > 0f) drawRect(Color.Black.copy(alpha = dim))
                        }
                    }
                    .background(background),
            ) {
                val active = e.id == topId
                val focusManager = LocalFocusManager.current
                // A screen covered while it stays on the stack (the hub) lets go of focus and the
                // keyboard. Composed before the screen, so a newly opened screen can take focus after.
                LaunchedEffect(active) {
                    if (!active && stack.entries.any { it.id == e.id }) focusManager.clearFocus(force = true)
                }
                val reading = remember(e.id, readOpenings) { ReadOpening(readOpenings, e.id) }
                CompositionLocalProvider(
                    LocalScreenActive provides active,
                    LocalReadOpening provides reading,
                    LocalPersistentHubRail provides (splitWidth != null),
                    LocalConversationBackVisible provides showConversationBack(
                        splitWidth != null,
                        stack.entries.getOrNull(stack.entries.indexOf(e) - 1)?.screen,
                    ),
                ) {
                    NavScreen(e.screen, content)
                }
            }
        }
        if (splitWidth != null) {
            Box(Modifier.fillMaxHeight().width(1.dp).offset(x = splitWidth - 1.dp)
                .background(MaterialTheme.colorScheme.outlineVariant))
        }
    }
}

/** One screen; its own restart scope, so a push does not recompose the screens under it. */
@Composable
private fun NavScreen(screen: Screen, content: @Composable (Screen) -> Unit) {
    content(screen)
}
