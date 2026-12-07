package io.most.shared

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculateCentroid
import androidx.compose.foundation.gestures.calculatePan
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.first
import kotlin.math.PI
import kotlin.math.cos
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt
import kotlin.math.sin
import kotlin.math.sqrt

// A live, draggable picture of people and their links (graph.md "Graph page" and "Connections"):
// people push each other apart, links pull them together like springs, and the picture settles.
// Dragging a person pulls their links along and wakes the picture up again.

/**
 * One person on a force graph. [group] picks their colour (their circle); [weight] their size. [me]
 * marks the user's larger You node (graph.md "Show me"), with links pulling at [MeAttraction]
 * of the usual stiffness.
 */
data class ForceNode(val id: Long, val name: String, val avatar: String = "", val group: Long = 0, val weight: Float = 1f,
    val me: Boolean = false)

/** A link between two people, [weight] its strength (thicker and shorter when stronger). */
data class ForceLink(val a: Long, val b: Long, val weight: Float = 1f)

/**
 * The forces and sizes of a picture (graph.md "Sizing"): a face's [radius] (the least connected;
 * the most connected 1.3 times it, a selected person 1.5 times), the links' [linkLength], the push
 * between people ([charge]), the pull of everyone to the middle ([gravity]), the pull of each
 * circle as a whole to the middle ([clusterPull]), the gap kept between faces ([padding]), the share
 * of speed kept per step ([friction]), how fast the picture cools ([cooling]) and how much a link's
 * strength sets its length and stiffness ([connection], 0 for all links alike).
 */
data class ForceParams(
    val radius: Float,
    val linkLength: Float,
    val charge: Float,
    val gravity: Float,
    val clusterPull: Float,
    val padding: Float,
    val friction: Float,
    val cooling: Float,
    val connection: Float = DefaultConnection,
    /** The You node's links' share of a link's usual stiffness (graph.md "Show me"). */
    val meAttraction: Float = MeAttraction,
    val linkStrengthMultiplier: Float = DefaultLinkStrengthMultiplier,
) {
    /** Steps from a fresh start until the picture stops. */
    val settleTicks: Int get() = kotlin.math.ceil(kotlin.math.ln(ForceSim.AlphaMin.toDouble()) / kotlin.math.ln(1.0 - cooling)).toInt()

    companion object {
        /** The automatic connection strength used by profile graphs (graph.md "Sizing"). */
        const val DefaultConnection = 1f
        const val DefaultLinkStrengthMultiplier = 1f

        /** The main Graph page's automatic values, shared by its drawing and Advanced sliders. */
        fun forNetwork(n: Int): ForceParams = auto(n).copy(
            radius = 48f,
            linkLength = 63f,
            charge = 300f,
            gravity = 0.15f,
            clusterPull = 0f,
            connection = 0.65f,
            linkStrengthMultiplier = 5f,
        )

        /**
         * Automatic sizing for a graph with [n] people (graph.md "Sizing"), with g = log10 n:
         * radius 34 − 3.5·g (22 to 32), link length 2.8 radii, push 0.2 link lengths squared,
         * gravity 0.03 + 0.015·g, circle pull 0.006·g (at most 0.016), padding 6, friction 0.82,
         * cooling 0.011. The Graph page applies its own defaults through [forNetwork].
         */
        fun auto(n: Int): ForceParams {
            val g = kotlin.math.log10(max(n, 1).toFloat())
            val radius = (34f - 3.5f * g).coerceIn(22f, 32f)
            val link = 2.8f * radius
            return ForceParams(radius = radius, linkLength = link, charge = 0.2f * link * link, gravity = 0.03f + 0.015f * g,
                clusterPull = min(0.016f, 0.006f * g), padding = 6f, friction = 0.82f, cooling = 0.011f)
        }
    }
}

/** Avatar loading does not change the forces or restart the current layout. */
internal fun forceLayoutNodes(nodes: List<ForceNode>): List<ForceNode> = nodes.map { it.copy(avatar = "") }

/**
 * The simulation: positions and speeds in world units, around (0, 0). [pinnedId] stays fixed at
 * the centre (a profile's person). Plain arrays; the push between people uses a Barnes–Hut quadtree
 * and the no-overlap rule a grid, so a step costs about n·log n and a few thousand people stay
 * smooth (graph.md "Graph page"). [params] start from [ForceParams.auto] for the number of people.
 */
class ForceSim(nodes: List<ForceNode>, links: List<ForceLink>, val pinnedId: Long? = null, from: ForceSim? = null,
    params: ForceParams? = null, fromVisiblePosition: ((Int) -> Offset)? = null) {
    var nodes = nodes
        private set
    val n = nodes.size
    val x = FloatArray(n)
    val y = FloatArray(n)
    /** Where everyone was before the last step, for drawing between steps. */
    val px = FloatArray(n)
    val py = FloatArray(n)
    private val vx = FloatArray(n)
    private val vy = FloatArray(n)
    private val index = HashMap<Long, Int>(n * 2).also { m -> nodes.forEachIndexed { i, node -> m[node.id] = i } }
    val linkA: IntArray
    val linkB: IntArray
    val linkW: FloatArray
    /**
     * Each link's strength from 0 to 1 by rank ([linkStrengths]), which sets its spring. The user's
     * links are ranked among themselves, so the links between people keep their own ranks.
     */
    val linkS: FloatArray
    /** Whether a link is one of the user's (it touches the You node). */
    val linkMine: BooleanArray
    /** The You node's index, or -1. */
    val meIndex: Int = nodes.indexOfFirst { it.me }
    /** Each person's links, the user's not counted (so adding the user leaves everyone's springs alone). */
    private val degree = IntArray(n)
    private var meDegree = 0
    /** Each person's circle as 0..groups-1, for the circle pull. */
    private val groupOf = IntArray(n)
    private var groups = 0
    private val gx = FloatArray(n)
    private val gy = FloatArray(n)
    private val gn = IntArray(n)
    /** The person being dragged, held where the finger is. */
    var held: Int = -1
    var heldX = 0f
    var heldY = 0f
    /** How lively the picture is; it cools towards 0 and stops below [AlphaMin]. */
    var alpha = 1f
    /** Link length and push, 1 by default (the Spacing slider). */
    var spacing = 1f
    /** The sizes and forces; [applyParams] changes them live. */
    var params: ForceParams = params ?: ForceParams.auto(n)
        private set
    /** Barnes–Hut's opening angle: a cell further than its size / theta pushes as one. */
    var theta = 0.9f
    private val fx = FloatArray(n)
    private val fy = FloatArray(n)
    /** Whether this picture continues an earlier one (a filter change) rather than starting a tangle. */
    var warm = false
        private set

    init {
        val ls = links.mapNotNull { l -> val a = index[l.a]; val b = index[l.b]; if (a == null || b == null || a == b) null else Triple(a, b, l.weight) }
        linkA = IntArray(ls.size) { ls[it].first }
        linkB = IntArray(ls.size) { ls[it].second }
        linkMine = BooleanArray(ls.size) { meIndex >= 0 && (ls[it].first == meIndex || ls[it].second == meIndex) }
        // Widths and strengths: the user's links and the people's, each among their own.
        linkW = FloatArray(ls.size)
        linkS = FloatArray(ls.size)
        for (mine in listOf(false, true)) {
            val ks = ls.indices.filter { linkMine[it] == mine }
            if (ks.isEmpty()) continue
            val maxW = ks.maxOf { ls[it].third }.coerceAtLeast(0.01f)
            val ranks = linkStrengths(FloatArray(ks.size) { ls[ks[it]].third })
            ks.forEachIndexed { j, k -> linkW[k] = (ls[k].third / maxW).coerceIn(0.05f, 1f); linkS[k] = ranks[j] }
        }
        for (i in ls.indices) {
            if (linkMine[i]) meDegree++ else { degree[linkA[i]]++; degree[linkB[i]]++ }
        }
        indexCircles()
        // Everyone starts at a random place in a disc, a tangle the picture visibly untangles into
        // its circles (graph.md "Graph page"). The same people always start the same way.
        val rnd = kotlin.random.Random(nodes.fold(n.toLong()) { h, node -> h * 31 + node.id }.toInt())
        val disc = this.params.linkLength * 0.4f * sqrt(n.toFloat()) + 20f
        for (i in 0 until n) {
            val r = disc * sqrt(rnd.nextFloat())
            val a = rnd.nextFloat() * 2f * PI.toFloat()
            x[i] = r * cos(a)
            y[i] = r * sin(a)
        }
        // A changed set of people (a filter) starts from the last picture: people who stay keep
        // their places, newcomers start next to someone they are linked to, and the picture settles
        // gently instead of tangling again (graph.md "Filters apply live").
        if (from != null) {
            val known = BooleanArray(n)
            for (i in 0 until n) {
                val j = from.indexOf(nodes[i].id)
                if (j >= 0) {
                    val visible = fromVisiblePosition?.invoke(j)
                    x[i] = visible?.x ?: from.x[j]
                    y[i] = visible?.y ?: from.y[j]
                    if (visible != null) {
                        vx[i] = from.vx[j]
                        vy[i] = from.vy[j]
                    }
                    known[i] = true
                }
            }
            if (known.any { it }) {
                val l = this.params.linkLength
                for (k in linkA.indices) for ((a, b) in listOf(linkA[k] to linkB[k], linkB[k] to linkA[k])) {
                    if (!known[a] && known[b]) {
                        x[a] = x[b] + (rnd.nextFloat() - 0.5f) * l; y[a] = y[b] + (rnd.nextFloat() - 0.5f) * l
                        known[a] = true
                    }
                }
                spacing = from.spacing
                alpha = WarmAlpha
                warm = true
            }
        }
        if (pinnedId != null && (fromVisiblePosition == null || (from?.indexOf(pinnedId) ?: -1) < 0)) {
            index[pinnedId]?.let { x[it] = 0f; y[it] = 0f }
        }
        x.copyInto(px); y.copyInto(py)
    }

    private fun indexCircles() {
        val groupIds = HashMap<Long, Int>()
        gn.fill(0)
        for (i in nodes.indices) {
            val group = groupIds.getOrPut(nodes[i].group) { groupIds.size }
            groupOf[i] = group
            gn[group]++
        }
        groups = groupIds.size
    }

    /** Applies new circle forces and colours while retaining the people, springs, and poses. */
    internal fun applyCircles(updated: List<ForceNode>, drawn: ForceGraphDrawnLayout): Boolean {
        if (nodes == updated) return false
        for (i in nodes.indices) {
            val position = drawn.position(i)
            x[i] = position.x
            y[i] = position.y
        }
        x.copyInto(px)
        y.copyInto(py)
        nodes = updated
        indexCircles()
        reheat(WarmAlpha)
        return true
    }

    /**
     * Sets the Spacing slider's value: link length and push are read from it on every step, and a
     * change wakes the picture gently so it visibly spreads or tightens. Reports whether it changed.
     */
    fun applySpacing(value: Float, reheatTo: Float = SpacingReheat): Boolean {
        if (value == spacing) return false
        spacing = value
        reheat(reheatTo)
        return true
    }

    /** Sets the sizes and forces (the Advanced sliders), waking the picture gently. Reports whether they changed. */
    fun applyParams(p: ForceParams, reheatTo: Float = SpacingReheat): Boolean {
        if (p == params) return false
        params = p
        reheat(reheatTo)
        return true
    }

    fun indexOf(id: Long): Int = index[id] ?: -1

    /**
     * A profile's person is held at the centre. It follows the finger while dragged and returns
     * to the centre on release.
     */
    fun pinned(i: Int): Boolean = pinnedId != null && nodes[i].id == pinnedId

    /** A person's face radius in world units (not selected); the You node's is [MeScale] times the base. */
    fun radiusOf(i: Int): Float = nodeRadius(nodes[i], false, params.radius)

    /** A person's position a fraction [t] (0..1) of the way through the last step. */
    fun drawX(i: Int, t: Float): Float = px[i] + (x[i] - px[i]) * t
    fun drawY(i: Int, t: Float): Float = py[i] + (y[i] - py[i]) * t

    val active: Boolean get() = alpha > AlphaMin || held >= 0

    /** Wakes the picture up, as when a person is grabbed. */
    fun reheat(to: Float = 0.3f) { alpha = max(alpha, to) }

    /** One step of the simulation. */
    fun tick() {
        val p = params
        x.copyInto(px); y.copyInto(py)
        // Links pull towards their rest length; with Connection strength on, a stronger link is
        // shorter and stiffer.
        for (k in linkA.indices) {
            val a = linkA[k]
            val b = linkB[k]
            val dx = x[b] + vx[b] - x[a] - vx[a]
            val dy = y[b] + vy[b] - y[a] - vy[a]
            val d = sqrt(dx * dx + dy * dy).coerceAtLeast(0.01f)
            val rest = p.linkLength * spacing * springRest(linkS[k], p.connection, p.linkStrengthMultiplier)
            val stiffness = springStiffness(linkS[k], p.connection, p.linkStrengthMultiplier)
            val f: Float
            val bias: Float
            if (linkMine[k]) {
                // The user's links pull softly, as a person's link would with their own links,
                // and move the user little: they are linked to almost everyone.
                val other = if (a == meIndex) b else a
                f = (d - rest) / d * alpha * stiffness * p.meAttraction / degree[other].coerceAtLeast(1)
                val da = if (a == meIndex) meDegree else degree[a] + 1
                val db = if (b == meIndex) meDegree else degree[b] + 1
                bias = da.toFloat() / (da + db)
            } else {
                f = (d - rest) / d * alpha * stiffness / min(degree[a], degree[b]).coerceAtLeast(1)
                bias = degree[a].toFloat() / (degree[a] + degree[b])
            }
            vx[b] -= dx * f * bias; vy[b] -= dy * f * bias
            vx[a] += dx * f * (1 - bias); vy[a] += dy * f * (1 - bias)
        }
        // Everyone pushes everyone apart, gently with distance; distant groups push as one.
        repulsion(x, y, p.charge * spacing * spacing * alpha, theta, fx, fy)
        for (i in 0 until n) { vx[i] += fx[i]; vy[i] += fy[i] }
        // A soft pull to the middle keeps separate circles on screen; each circle is also pulled to
        // the middle as a whole (its centre, not its people one by one), so circles sit close
        // together without squashing their insides.
        gx.fill(0f); gy.fill(0f)
        for (i in 0 until n) { gx[groupOf[i]] += x[i]; gy[groupOf[i]] += y[i] }
        for (g in 0 until groups) { gx[g] /= gn[g]; gy[g] /= gn[g] }
        for (i in 0 until n) {
            val g = groupOf[i]
            vx[i] -= (x[i] * p.gravity + gx[g] * p.clusterPull) * alpha
            vy[i] -= (y[i] * p.gravity + gy[g] * p.clusterPull) * alpha
        }
        for (i in 0 until n) {
            when {
                i == held -> { x[i] = heldX; y[i] = heldY; vx[i] = 0f; vy[i] = 0f }
                pinned(i) -> { x[i] = 0f; y[i] = 0f; vx[i] = 0f; vy[i] = 0f }
                else -> {
                    vx[i] *= p.friction; vy[i] *= p.friction
                    // A speed limit keeps the first steps of a tangle from flinging people away.
                    val sp2 = vx[i] * vx[i] + vy[i] * vy[i]
                    if (sp2 > MaxSpeed * MaxSpeed) { val k = MaxSpeed / sqrt(sp2); vx[i] *= k; vy[i] *= k }
                    x[i] += vx[i]; y[i] += vy[i]
                }
            }
        }
        alpha += (if (held >= 0) 0.3f - alpha else -alpha) * p.cooling
        // No two faces overlap: pairs closer than their radii and the padding are pushed apart. Once
        // the picture stops, a few more passes make sure of it at rest.
        collide(if (alpha <= AlphaMin && held < 0) 12 else 1)
    }

    private val collisionGrid by lazy { CollisionGrid(n) }

    /** Pushes apart faces closer than their radii plus the padding, [passes] times, with a grid of cells. */
    fun collide(passes: Int) {
        if (n < 2) return
        val pad = params.padding
        var maxR = 0f
        for (i in 0 until n) maxR = max(maxR, radiusOf(i))
        val cell = 2 * maxR + pad
        repeat(passes) {
            val grid = collisionGrid
            grid.clear()
            // Prepend in reverse so candidates are visited in ascending node order.
            for (i in n - 1 downTo 0) {
                grid.add(i, kotlin.math.floor(x[i] / cell).toInt(), kotlin.math.floor(y[i] / cell).toInt())
            }
            var moved = false
            for (i in 0 until n) {
                val cx = kotlin.math.floor(x[i] / cell).toInt()
                val cy = kotlin.math.floor(y[i] / cell).toInt()
                val ri = radiusOf(i)
                for (ox in -1..1) for (oy in -1..1) {
                    var candidate = grid.first(cx + ox, cy + oy)
                    while (candidate >= 0) {
                        val j = candidate
                        candidate = grid.next[j]
                        if (j <= i) continue
                        var dx = x[j] - x[i]
                        var dy = y[j] - y[i]
                        val need = ri + radiusOf(j) + pad
                        var d2 = dx * dx + dy * dy
                        if (d2 >= need * need) continue
                        if (d2 < 1e-4f) { dx = (j - i) * 0.01f + 0.5f; dy = 0.5f; d2 = dx * dx + dy * dy }
                        val d = sqrt(d2)
                        val push = (need - d) / d
                        val fixedI = i == held || pinned(i)
                        val fixedJ = j == held || pinned(j)
                        val si = if (fixedI) 0f else if (fixedJ) 1f else 0.5f
                        val sj = if (fixedJ) 0f else if (fixedI) 1f else 0.5f
                        x[i] -= dx * push * si; y[i] -= dy * push * si
                        x[j] += dx * push * sj; y[j] += dy * push * sj
                        moved = true
                    }
                }
            }
            if (!moved) return
        }
    }

    /** Runs the picture until it settles, for tests and reduced motion. */
    fun settle(maxTicks: Int = params.settleTicks + 20) { var t = 0; while (alpha > AlphaMin && t++ < maxTicks) tick() }

    /** Warm-up before the picture is shown: none for most pictures, a few steps for very big ones. */
    fun warmUp(ticks: Int = warmUpTicks(n)) { repeat(ticks) { if (alpha > WarmUpStop) tick() } }

    /** The bounds of everyone: min x, min y, max x, max y. */
    fun bounds(): FloatArray {
        if (n == 0) return floatArrayOf(-1f, -1f, 1f, 1f)
        var a = Float.MAX_VALUE; var b = Float.MAX_VALUE; var c = -Float.MAX_VALUE; var d = -Float.MAX_VALUE
        for (i in 0 until n) { a = min(a, x[i]); b = min(b, y[i]); c = max(c, x[i]); d = max(d, y[i]) }
        return floatArrayOf(a, b, c, d)
    }

    companion object {
        /** How lively a picture continuing an earlier one starts. */
        const val WarmAlpha = 0.35f
        /** How lively a Spacing or Advanced change makes the picture. */
        const val SpacingReheat = 0.3f
        const val AlphaMin = 0.004f
        /** The most a person moves in one step, in world units. */
        const val MaxSpeed = 40f
        /** Steps from a fresh start until the picture stops with the automatic cooling (about 500). */
        val SettleTicks: Int get() = ForceParams.auto(100).settleTicks
        /** Warm-up stops here at the latest. */
        const val WarmUpStop = 0.8f
        /**
         * Frames per step while the picture first untangles: each step is spread over 2.5 frames,
         * drawn in between, so the untangle takes about 20 seconds at 60 fps without stutter. Later
         * settles (after a drag) take one step a frame.
         */
        const val FramesPerTick = 2.5f
        /** How long the first untangle shows, in seconds at 60 frames a second. */
        val SettleSeconds: Float get() = SettleTicks * FramesPerTick / 60f

        /** No hidden warm-up, so the tangle is seen untangling; very big pictures get a few steps. */
        fun warmUpTicks(n: Int): Int = if (n <= 1500) 0 else 20
    }
}

/**
 * The push between people: each pair pushes apart along the line between them, weaker with distance
 * (strength / d² times the offset), however far apart; the pull to the middle keeps the picture together.
 * Barnes–Hut: people are put in a quadtree, and a cell whose size over its distance is under
 * [theta] pushes as its mass at its centre. Results go to [outX], [outY]; theta 0 is exact.
 */
fun repulsion(x: FloatArray, y: FloatArray, strength: Float, theta: Float, outX: FloatArray, outY: FloatArray) {
    val n = x.size
    outX.fill(0f); outY.fill(0f)
    if (n < 2) return
    val tree = QuadTree(x, y)
    val theta2 = theta * theta
    val stack = IntArray(1024)
    for (i in 0 until n) {
        val xi = x[i]; val yi = y[i]
        var top = 0
        stack[top++] = 0
        var ax = 0f; var ay = 0f
        while (top > 0) {
            val c = stack[--top]
            val m = tree.mass[c]
            if (m == 0) continue
            val body = tree.body[c]
            var dx = tree.cx[c] - xi
            var dy = tree.cy[c] - yi
            var d2 = dx * dx + dy * dy
            val size = tree.size[c]
            if (body >= 0 && m == 1) {
                if (body == i) continue
                if (d2 < 1f) { dx = (i - body) * 0.01f + 0.5f; dy = 0.5f; d2 = dx * dx + dy * dy }
                val f = strength / d2
                ax -= dx * f; ay -= dy * f
                continue
            }
            if (size * size < theta2 * d2 && !tree.contains(c, xi, yi)) {
                // Far enough: the cell pushes as one.
                val f = strength * m / d2
                ax -= dx * f; ay -= dy * f
                continue
            }
            for (q in 0 until 4) {
                val ch = tree.child[c * 4 + q]
                if (ch >= 0) {
                    if (top >= stack.size) continue
                    stack[top++] = ch
                }
            }
            // People at one point (a leaf with several) push each other gently apart.
            if (body >= 0 && m > 1) {
                for (j in tree.leafBodies(c)) {
                    if (j == i) continue
                    var ddx = x[j] - xi; var ddy = y[j] - yi
                    var dd2 = ddx * ddx + ddy * ddy
                    if (dd2 < 1f) { ddx = (i - j) * 0.01f + 0.5f; ddy = 0.5f; dd2 = ddx * ddx + ddy * ddy }
                    val f = strength / dd2
                    ax -= ddx * f; ay -= ddy * f
                }
            }
        }
        outX[i] = ax; outY[i] = ay
    }
}

/** The exact all-pairs push, for tests (same law as [repulsion]). */
fun repulsionBrute(x: FloatArray, y: FloatArray, strength: Float, outX: FloatArray, outY: FloatArray) {
    val n = x.size
    outX.fill(0f); outY.fill(0f)
    for (i in 0 until n) for (j in 0 until n) {
        if (i == j) continue
        var dx = x[j] - x[i]
        var dy = y[j] - y[i]
        var d2 = dx * dx + dy * dy
        if (d2 < 1f) { dx = (i - j) * 0.01f + 0.5f; dy = 0.5f; d2 = dx * dx + dy * dy }
        val f = strength / d2
        outX[i] -= dx * f; outY[i] -= dy * f
    }
}

/**
 * A quadtree over points, in flat arrays: each cell has its centre of mass, mass (people), size,
 * four children (-1 for none) and, for a leaf, its first person (body) with the rest chained.
 */
class QuadTree(private val px: FloatArray, private val py: FloatArray) {
    private var cap = max(8, px.size * 2 + 8)
    var cx = FloatArray(cap); var cy = FloatArray(cap); var mass = IntArray(cap); var size = FloatArray(cap)
    var child = IntArray(cap * 4) { -1 }; var body = IntArray(cap) { -1 }
    private var x0 = FloatArray(cap); private var y0 = FloatArray(cap)
    private val next = IntArray(px.size) { -1 }
    private var count = 0

    init {
        var minX = Float.MAX_VALUE; var minY = Float.MAX_VALUE; var maxX = -Float.MAX_VALUE; var maxY = -Float.MAX_VALUE
        for (i in px.indices) { minX = min(minX, px[i]); minY = min(minY, py[i]); maxX = max(maxX, px[i]); maxY = max(maxY, py[i]) }
        val s = max(max(maxX - minX, maxY - minY), 1f) * 1.0001f
        newCell(minX, minY, s)
        for (i in px.indices) insert(i)
        finish(0)
    }

    private fun newCell(x: Float, y: Float, s: Float): Int {
        if (count == cap) grow()
        val c = count++
        x0[c] = x; y0[c] = y; size[c] = s; mass[c] = 0; body[c] = -1; cx[c] = 0f; cy[c] = 0f
        for (q in 0 until 4) child[c * 4 + q] = -1
        return c
    }

    private fun grow() {
        cap *= 2
        cx = cx.copyOf(cap); cy = cy.copyOf(cap); mass = mass.copyOf(cap); size = size.copyOf(cap)
        x0 = x0.copyOf(cap); y0 = y0.copyOf(cap)
        body = body.copyOf(cap).also { for (k in count until cap) it[k] = -1 }
        child = child.copyOf(cap * 4).also { for (k in count * 4 until cap * 4) it[k] = -1 }
    }

    private fun quadrant(c: Int, x: Float, y: Float): Int {
        val h = size[c] / 2
        return (if (x >= x0[c] + h) 1 else 0) + (if (y >= y0[c] + h) 2 else 0)
    }

    private fun insert(i: Int) {
        var c = 0
        var depth = 0
        while (true) {
            mass[c]++
            cx[c] += px[i]; cy[c] += py[i]
            val leaf = child[c * 4] < 0 && child[c * 4 + 1] < 0 && child[c * 4 + 2] < 0 && child[c * 4 + 3] < 0
            if (leaf) {
                if (body[c] < 0) { body[c] = i; return }
                // Too deep (people at one point): chain them in this leaf.
                if (depth > 40 || size[c] < 1e-3f) { next[i] = next[body[c]]; next[body[c]] = i; return }
                // Split: push the leaf's people down one level.
                var b = body[c]
                body[c] = -1
                while (b >= 0) {
                    val nb = next[b]; next[b] = -1
                    val q = quadrant(c, px[b], py[b])
                    val h = size[c] / 2
                    var ch = child[c * 4 + q]
                    if (ch < 0) { ch = newCell(x0[c] + (q and 1) * h, y0[c] + (q shr 1) * h, h); child[c * 4 + q] = ch }
                    // The pushed-down person: a fresh leaf, or chained if two land together.
                    mass[ch]++; cx[ch] += px[b]; cy[ch] += py[b]
                    if (body[ch] < 0) body[ch] = b else { next[b] = next[body[ch]]; next[body[ch]] = b }
                    b = nb
                }
            }
            val q = quadrant(c, px[i], py[i])
            val h = size[c] / 2
            var ch = child[c * 4 + q]
            if (ch < 0) { ch = newCell(x0[c] + (q and 1) * h, y0[c] + (q shr 1) * h, h); child[c * 4 + q] = ch }
            c = ch
            depth++
        }
    }

    /** Turns sums into centres of mass; a child that holds several chained people keeps them as a leaf. */
    private fun finish(c: Int) {
        if (mass[c] > 0) { cx[c] /= mass[c]; cy[c] /= mass[c] }
        for (q in 0 until 4) { val ch = child[c * 4 + q]; if (ch >= 0) finish(ch) }
    }

    /** Whether a cell's square holds a point (a cell holding the person itself never pushes as one). */
    fun contains(c: Int, x: Float, y: Float): Boolean = x >= x0[c] && y >= y0[c] && x <= x0[c] + size[c] && y <= y0[c] + size[c]

    /** The people chained in a leaf. */
    fun leafBodies(c: Int): List<Int> {
        val out = ArrayList<Int>()
        var b = body[c]
        while (b >= 0) { out.add(b); b = next[b] }
        return out
    }
}

/** The colours circles are drawn in; the same circle is always the same colour. */
/** Reusable spatial buckets with at most one occupied slot per node. */
private class CollisionGrid(nodes: Int) {
    // Round twice the node count up to a power of two for masked probing below half load.
    private val capacity = 1 shl (Int.SIZE_BITS - (nodes * 2 - 1).countLeadingZeroBits())
    private val xs = IntArray(capacity)
    private val ys = IntArray(capacity)
    private val heads = IntArray(capacity)
    val next = IntArray(nodes)

    fun clear() = heads.fill(-1)

    fun add(node: Int, x: Int, y: Int) {
        val i = slot(x, y)
        xs[i] = x
        ys[i] = y
        next[node] = heads[i]
        heads[i] = node
    }

    fun first(x: Int, y: Int): Int = heads[slot(x, y)]

    private fun slot(x: Int, y: Int): Int {
        val mask = capacity - 1
        var i = ((x * 73856093) xor (y * 19349663)) and mask
        while (heads[i] >= 0 && (xs[i] != x || ys[i] != y)) i = (i + 1) and mask
        return i
    }
}

private val GroupColours = listOf(
    Color(0xFF1E88E5), Color(0xFFE53935), Color(0xFF43A047), Color(0xFFFB8C00), Color(0xFF8E24AA),
    Color(0xFF00ACC1), Color(0xFFD81B60), Color(0xFF7CB342), Color(0xFF5E35B1), Color(0xFF6D4C41),
)

fun forceGroupColour(group: Long): Color = GroupColours[(((group % GroupColours.size) + GroupColours.size) % GroupColours.size).toInt()]

internal fun graphLinkColour(colour: Color, userLink: Boolean, sameCircle: Boolean, emphasis: Float): Color {
    val minimumAlpha = when {
        userLink -> 0.1f
        sameCircle -> 0.45f
        else -> 0.18f
    }
    return colour.copy(alpha = minimumAlpha * (1f + 0.35f * emphasis))
}

/**
 * The force graph's camera and its requests, hoisted so the page's controls can fit everything,
 * focus a person, or change spacing.
 */
class ForceGraphController {
    var scale by mutableStateOf(1f)
    var pan by mutableStateOf(Offset.Zero)
    internal var sim: ForceSim? = null
    internal var viewSize: Size = Size.Zero
    /** The space the filter panel takes at the bottom and at the end, which fitting keeps clear of. */
    var insetBottom = 0f
    var insetEnd = 0f
    /**
     * The closest fitting goes (pixels per world unit): about 0.8 dp, so a few people are not blown
     * up to fill the page (graph.md "Sizing"). The view sets it from the screen's density.
     */
    var maxFitScale = 4f

    /**
     * Whether the camera keeps the whole picture in view while it settles; the user's own pan or
     * zoom turns it off.
     */
    var follow = true

    /**
     * Whether a drag on the background pans and a pinch zooms. Off (a profile's small graph), the
     * camera only ever fits the picture and background drags are left to the page's scroll.
     */
    var pannable = true

    /**
     * A background drag or pinch: zooms by [zoom] around [centroid] and pans by [pan] ([moved] is the
     * drag so far; [centre] the view's centre). Reports whether it was used, so a gesture a fixed
     * picture does not use can go to the page around it.
     */
    fun backgroundGesture(pan: Offset, zoom: Float, centroid: Offset, centre: Offset, moved: Float): Boolean {
        if (!pannable) return false
        if (moved >= 12f || zoom != 1f) follow = false
        val ns = (scale * zoom).coerceIn(0.05f, 4f)
        // Zoom around the fingers, then follow the pan.
        if (centroid != Offset.Unspecified) this.pan = (this.pan + centre - centroid) * (ns / scale) - centre + centroid
        scale = ns
        this.pan += pan
        return true
    }

    /** Shows everyone: the picture's bounds fit the view, with a margin. */
    fun fitAll() {
        follow = true
        easeToFit(1f)
    }

    val canZoomIn: Boolean get() = scale < 4f
    val canZoomOut: Boolean get() = scale > 0.05f

    fun zoom(inward: Boolean) {
        val centre = Offset(viewSize.width / 2f, viewSize.height / 2f)
        val visibleCentre = centre - Offset(insetEnd / 2f, insetBottom / 2f)
        backgroundGesture(Offset.Zero, if (inward) 1.35f else 1f / 1.35f, visibleCentre, centre, 0f)
    }

    /** Moves the camera [t] of the way to showing everyone. */
    internal fun easeToFit(t: Float) {
        val s = sim ?: return
        if (viewSize.width <= 0f) return
        val b = s.bounds()
        val w = (b[2] - b[0]).coerceAtLeast(1f) + 80f
        val h = (b[3] - b[1]).coerceAtLeast(1f) + 80f
        val freeW = (viewSize.width - insetEnd).coerceAtLeast(viewSize.width * 0.2f)
        val freeH = (viewSize.height - insetBottom).coerceAtLeast(viewSize.height * 0.2f)
        val ts = min(freeW / w, freeH / h).coerceIn(0.05f, maxFitScale)
        // Centred in the free part: the view's centre plus pan lands on the middle of the free area.
        val tp = Offset(-(b[0] + b[2]) / 2f * ts - (viewSize.width - freeW) / 2f, -(b[1] + b[3]) / 2f * ts - (viewSize.height - freeH) / 2f)
        scale += (ts - scale) * t
        pan += (tp - pan) * t
    }

    /** Moves the picture to a person and zooms in on them. */
    fun focus(id: Long, zoom: Float = 1.6f) {
        val s = sim ?: return
        val i = s.indexOf(id)
        if (i < 0) return
        follow = false
        scale = max(scale, zoom)
        pan = Offset(-s.x[i] * scale, -s.y[i] * scale)
    }
}

/**
 * Links' strengths from 0 to 1 by the rank of their [weights] (graph.md "Sizing"): the weakest 0,
 * the strongest 1, equal weights sharing their middle rank, so one huge chat does not push every
 * other link to the weak end as dividing by the largest would. All equal (or one link) is 0.5.
 */
fun linkStrengths(weights: FloatArray): FloatArray {
    val m = weights.size
    val out = FloatArray(m) { 0.5f }
    if (m < 2) return out
    val order = (0 until m).sortedBy { weights[it] }
    var i = 0
    while (i < m) {
        var j = i
        while (j + 1 < m && weights[order[j + 1]] == weights[order[i]]) j++
        val s = ((i + j) / 2f) / (m - 1)
        for (r in i..j) out[order[r]] = s
        i = j + 1
    }
    return out
}

/**
 * The spring's length and stiffness use [s], the link's rank, scaled by [multiplier] after
 * ranking. [k] controls how the scaled strength affects the spring.
 */
fun springRest(s: Float, k: Float, multiplier: Float = ForceParams.DefaultLinkStrengthMultiplier): Float =
    (1f - k * 0.25f * (2f * (multiplier * s.coerceIn(0f, 1f)) - 1f)).coerceIn(MinRest, MaxRest)

fun springStiffness(s: Float, k: Float, multiplier: Float = ForceParams.DefaultLinkStrengthMultiplier): Float =
    (BaseStiffness * (1f + k.coerceAtLeast(0f) * (multiplier * s.coerceIn(0f, 1f)))).coerceAtMost(MaxStiffness)

/**
 * The You node's links pull with this share of a link's usual stiffness (graph.md "Show me"), so
 * the circles around the user stay apart; chosen by experiment (MeAttractionTest).
 */
const val MeAttraction = 0.3f

/** The You node's face, as a share of the base radius: a little larger than the most connected (1.3125). */
const val MeScale = 1.45f

const val MinRest = 0.45f
const val MaxRest = 1.75f
const val BaseStiffness = 0.25f
const val MaxStiffness = 0.9f

/** The people a selection keeps prominent: the person and everyone linked to them (first level). */
fun neighbourhood(links: List<ForceLink>, id: Long?): Set<Long> {
    if (id == null) return emptySet()
    val out = HashSet<Long>()
    out.add(id)
    for (l in links) {
        if (l.a == id) out.add(l.b)
        if (l.b == id) out.add(l.a)
    }
    return out
}

/** A person's drawn radius in world units: 26 by default, up to 34 the more connected; 40 when picked. */
fun forceRadius(weight: Float, picked: Boolean, base: Float = 32f): Float =
    if (picked) base * 1.5f else base * (1f + 0.3125f * weight.coerceIn(0f, 1f))

/** A node's drawn radius: as [forceRadius], the You node [MeScale] times the base (1.6 times when picked). */
fun nodeRadius(node: ForceNode, picked: Boolean, base: Float): Float =
    if (node.me) base * (if (picked) 1.6f else MeScale) else forceRadius(node.weight, picked, base)

/**
 * The zoom from which a person's name shows (graph.md "Graph page"): the most connected from 0.45,
 * the least from 0.8, so names fill in as the user zooms closer.
 */
fun nameScaleFor(weight: Float): Float = 0.8f - 0.35f * weight.coerceIn(0f, 1f)

fun nameShown(weight: Float, scale: Float): Boolean = scale >= nameScaleFor(weight)

/** Circle names give context at overview zoom, before all person names are visible. */
internal fun circleLabelsEnabled(hideNames: Boolean, scale: Float): Boolean =
    !hideNames && !nameShown(0f, scale)

private data class CircleLabelAnchor(val id: Long, val position: Offset, val visibleMembers: Int)

/** Tries the nearest label positions around a circle, within the viewport and clear of other names. */
internal fun placeCircleLabel(anchor: Offset, labelSize: Size, bounds: Rect, occupied: List<Rect>): Rect? {
    if (labelSize.width > bounds.width || labelSize.height > bounds.height) return null
    val left = (anchor.x - labelSize.width / 2).coerceIn(bounds.left, bounds.right - labelSize.width)
    for (row in listOf(0, -1, 1, -2, 2)) {
        val top = (anchor.y - labelSize.height / 2 + row * (labelSize.height + 3f))
            .coerceIn(bounds.top, bounds.bottom - labelSize.height)
        val label = Rect(Offset(left, top), labelSize)
        if (occupied.none { it.overlaps(label.inflate(2f)) }) return label
    }
    return null
}

private const val MaxCircleLabels = 24

/** The hit targets from the most recent draw, in paint order. */
internal class CircleLabelHits {
    private val ids = LongArray(MaxCircleLabels)
    private val boxes = arrayOfNulls<Rect>(MaxCircleLabels)
    private var count = 0

    fun clear() { count = 0 }

    fun add(id: Long, box: Rect) {
        ids[count] = id
        boxes[count++] = box
    }

    fun at(point: Offset): Long? {
        for (i in count - 1 downTo 0) if (boxes[i]?.contains(point) == true) return ids[i]
        return null
    }
}

internal fun shownCirclePeople(nodes: List<ForceNode>, circleId: Long?): List<ForceNode> =
    if (circleId == null) emptyList() else nodes.filter { !it.me && it.group == circleId }

internal fun circleLinkHighlighted(members: Set<Long>, a: Long, b: Long): Boolean = a in members && b in members

internal fun ForceSim.personHit(world: Offset, scale: Float, selected: Long?): Int {
    var hit = -1
    var best = Float.MAX_VALUE
    for (i in 0 until n) {
        val dx = x[i] - world.x
        val dy = y[i] - world.y
        val d = sqrt(dx * dx + dy * dy)
        val node = nodes[i]
        val r = nodeRadius(node, node.id == pinnedId || node.id == selected, params.radius) + 10f / scale
        if (d <= r && d < best) { best = d; hit = i }
    }
    return hit
}

/** The name under a face: the first name, or "You" for the user's node. */
fun nodeLabel(node: ForceNode): String = if (node.me) "You" else node.name.substringBefore(' ').take(14)

/** A face's ring colour: its circle's, or the text colour [text] for the You node. */
fun ringColour(node: ForceNode, text: Color): Color = if (node.me) text else forceGroupColour(node.group)

/** The latest draw can be reused while applying a circle-only update. */
internal class ForceGraphDrawnLayout(
    val sim: ForceSim,
    val links: List<ForceLink>,
    val regroupVersion: Int,
) {
    private val x = FloatArray(sim.n)
    private val y = FloatArray(sim.n)

    fun record(phase: Float) {
        for (i in 0 until sim.n) {
            x[i] = sim.drawX(i, phase)
            y[i] = sim.drawY(i, phase)
        }
    }

    fun position(i: Int): Offset = Offset(x[i], y[i])

    fun continueWith(nodes: List<ForceNode>, links: List<ForceLink>, pinnedId: Long?, params: ForceParams): ForceSim {
        val sameSprings = sim.pinnedId == pinnedId && this.links == links && sim.nodes.size == nodes.size &&
            nodes.indices.all { i -> sim.nodes[i].let { it == nodes[i] || it.copy(group = nodes[i].group) == nodes[i] } }
        return if (sameSprings) sim else ForceSim(nodes, links, pinnedId, sim, params, ::position)
    }
}

/**
 * A live force graph. Drag a person to pull them and their links around; drag the background to
 * pan, pinch to zoom (not when [pannable] is off: the picture stays fitted and background drags go
 * to the page's scroll); tap a person for [onTap], the background for [onBackground]. With [highlightId]
 * set, that person and their first-level links stay prominent and the rest fades. A visible circle
 * label can take a tap via [onCircleTap], and [highlightCircle] keeps those members and internal
 * links prominent. Person names follow zoom, with extra names for person selection and search.
 * [hideNames] hides all names.
 */
@Composable
fun ForceGraphView(api: Api, nodes: List<ForceNode>, links: List<ForceLink>, modifier: Modifier = Modifier, pinnedId: Long? = null,
    highlightId: Long? = null, controller: ForceGraphController = remember { ForceGraphController() }, spacing: Float = 1f,
    hideNames: Boolean = false, matchIds: Set<Long>? = null, overrides: ForceOverrides = ForceOverrides(), pannable: Boolean = true,
    circleNames: Map<Long, String> = emptyMap(), auto: ForceParams = ForceParams.auto(nodes.size),
    highlightCircle: Set<Long> = emptySet(), onCircleTap: ((Long) -> Unit)? = null,
    onBackground: () -> Unit = {}, onReady: () -> Unit = {}, layoutProfile: String? = null,
    outlinedPeople: Set<Long> = emptySet(), outlinedPeopleWidth: Float = 2.5f, regroupVersion: Int? = null, onTap: (ForceNode) -> Unit) {
    // The Advanced sliders apply their changes on top of the view's automatic sizes and forces.
    val onCurrentReady by androidx.compose.runtime.rememberUpdatedState(onReady)
    val active = LocalScreenActive.current
    val currentActive by rememberUpdatedState(active)
    val params = remember(auto, overrides) { overrides.applyTo(auto) }
    // A new set of people (a filter change) continues from the last picture.
    val last = remember(api, layoutProfile) { arrayOfNulls<ForceSim>(1) }
    val layoutNodes = remember(nodes) { forceLayoutNodes(nodes) }
    val topology = remember(layoutNodes) { layoutNodes.map { it.copy(name = "") }.sortedBy { it.id } }
    val topologyLinks = remember(links) {
        links.map { if (it.a <= it.b) it else it.copy(a = it.b, b = it.a) }
            .sortedWith(compareBy(ForceLink::a, ForceLink::b, ForceLink::weight))
    }
    fun layoutKey(params: ForceParams, spacing: Float) = layoutProfile?.let {
        ForceLayoutKey(it, topology, topologyLinks, pinnedId, params, spacing)
    }
    val lastDrawn = remember(api, layoutProfile) { arrayOfNulls<ForceGraphDrawnLayout>(1) }
    val (sim, liveRegroup) = remember(api, layoutProfile, layoutNodes, links, pinnedId, regroupVersion) {
        val visible = lastDrawn[0]?.takeIf { it.regroupVersion != regroupVersion }
        val next = visible?.continueWith(layoutNodes, links, pinnedId, params) ?:
            ForceSim(layoutNodes, links, pinnedId, from = last[0], params = params)
        last[0] = next
        next to (visible != null)
    }
    val drawnLayout = remember(sim, links, regroupVersion) {
        regroupVersion?.let { ForceGraphDrawnLayout(sim, links, it) }
    }
    // Each simulation saves under its current membership fingerprint, even when it stays mounted.
    val cacheKey = remember(sim) { arrayOfNulls<ForceLayoutKey>(1) }
    val currentNodes by rememberUpdatedState(nodes)
    val onCurrentTap by rememberUpdatedState(onTap)
    val onCurrentCircleTap by rememberUpdatedState(onCircleTap)
    val onCurrentBackground by rememberUpdatedState(onBackground)
    val currentHighlightId by rememberUpdatedState(highlightId)
    val currentHideNames by rememberUpdatedState(hideNames)
    val circleHits = remember(sim) { CircleLabelHits() }
    var frame by remember { mutableIntStateOf(0) }
    var ready by remember(sim) { mutableStateOf(liveRegroup) }
    // Where drawing is within the current step (see ForceSim.FramesPerTick), and whether the first
    // untangle's slow pace still applies.
    var phase by remember(sim) { androidx.compose.runtime.mutableFloatStateOf(1f) }
    var slow by remember(sim) { mutableStateOf(true) }
    val pictures = remember(api) { mutableStateMapOf<String, ImageBitmap?>() }
    val avatarUris = remember(nodes) { nodes.sortedByDescending { it.weight }.map { it.avatar }.filter { it.isNotBlank() }.distinct() }
    val reducedMotion = rememberReducedMotion()
    val measurer = rememberTextMeasurer()
    val lineColour = androidx.compose.material3.MaterialTheme.colorScheme.onSurface
    val labelColour = androidx.compose.material3.MaterialTheme.colorScheme.onSurface
    val outlineColour = androidx.compose.material3.MaterialTheme.colorScheme.primary
    val surface = androidx.compose.material3.MaterialTheme.colorScheme.surface
    // Measured names, kept while the people and the theme stay the same.
    val labels = remember(nodes, labelColour) { HashMap<Long, androidx.compose.ui.text.TextLayoutResult>() }
    val circleLabelLayouts = remember(circleNames, measurer, labelColour) { HashMap<Long, androidx.compose.ui.text.TextLayoutResult>() }
    val namedMembers = remember(nodes, circleNames) {
        nodes.indices.filter { nodes[it].group in circleNames }.groupBy { nodes[it].group }
    }
    val prominent = remember(links, highlightId, matchIds, highlightCircle) {
        matchIds ?: highlightCircle.ifEmpty { neighbourhood(links, highlightId) }
    }
    val searching = matchIds != null
    controller.sim = sim
    controller.pannable = pannable
    controller.maxFitScale = androidx.compose.ui.platform.LocalDensity.current.density * 0.8f
    SideEffect {
        val visible = lastDrawn[0]
        if (liveRegroup && visible != null && visible.regroupVersion != regroupVersion) {
            controller.follow = false
            if (sim.applyCircles(layoutNodes, visible)) {
                phase = 1f
                slow = false
                frame++
            }
        }
        cacheKey[0] = layoutKey(sim.params, sim.spacing)
    }
    LaunchedEffect(sim, params) { sim.applyParams(params) }
    // Spacing is read by every step; a change wakes the picture gently (graph.md "Filters apply live").
    LaunchedEffect(sim, spacing) { if (ready) sim.applySpacing(spacing) else sim.spacing = spacing }
    LaunchedEffect(api, avatarUris, active) {
        if (!active) return@LaunchedEffect
        val wanted = avatarUris.toSet()
        pictures.keys.filter { it !in wanted }.forEach { pictures.remove(it) }
        for (uri in avatarUris) if (uri !in pictures) pictures[uri] = avatarBitmap(api, uri, 96)
    }
    DisposableEffect(sim, active) {
        onDispose {
            if (active && ready) {
                cacheKey[0]?.copy(params = sim.params, spacing = sim.spacing)?.let { GraphLayouts.save(api, it, sim, phase.coerceIn(0f, 1f)) }
            }
        }
    }
    LaunchedEffect(sim) {
        phase = 1f
        sim.spacing = spacing
        val restored = !liveRegroup && layoutKey(sim.params, sim.spacing)?.let { GraphLayouts.restore(api, it, sim) } == true
        val resumed = restored && sim.active
        slow = !liveRegroup && !restored && !reducedMotion && !sim.warm
        // The tangle is shown untangling (graph.md "Graph page"); the camera follows it so everyone
        // stays in view until the user moves it. With reduced motion it is laid out at once and
        // only moves when dragged. Once settled, nothing is drawn until something changes.
        suspend fun waitUntilActive() {
            if (!currentActive) snapshotFlow { currentActive }.first { it }
        }
        if (!liveRegroup && (!restored || (reducedMotion && resumed))) kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.Default) {
            val ticks = if (reducedMotion) sim.params.settleTicks + 20 else ForceSim.warmUpTicks(sim.n)
            val stop = if (reducedMotion) ForceSim.AlphaMin else ForceSim.WarmUpStop
            repeat(ticks) {
                ensureActive()
                if (sim.alpha <= stop) return@withContext
                waitUntilActive()
                sim.tick()
            }
        }
        ready = true
        waitUntilActive()
        withFrameNanos { }
        waitUntilActive()
        // A fresh picture is fitted at once; a continued one is followed as it settles.
        if (!liveRegroup) {
            if (!restored && sim.warm) controller.follow = true else controller.fitAll()
            onCurrentReady()
        }
        frame++
        var saved = restored && !resumed
        while (true) {
            waitUntilActive()
            withFrameNanos { }
            if (!currentActive) continue
            if (sim.active) {
                saved = false
                // The first untangle runs slowly, a step every FramesPerTick frames, drawn in
                // between; a grab or a later settle runs a step a frame.
                if (slow && sim.held >= 0) slow = false
                if (slow) {
                    phase += 1f / ForceSim.FramesPerTick
                    while (phase >= 1f) { sim.tick(); phase -= 1f }
                } else {
                    sim.tick(); phase = 1f
                }
                if (controller.follow && sim.held < 0) controller.easeToFit(0.08f)
                frame++
            } else {
                if (!saved) {
                    cacheKey[0]?.copy(params = sim.params, spacing = sim.spacing)?.let { GraphLayouts.save(api, it, sim) }
                    saved = true
                }
                if (phase < 1f) {
                    // Finish drawing the last step, then stop drawing.
                    phase = 1f; slow = false; frame++
                }
            }
        }
    }
    Canvas(modifier.pointerInput(sim, circleHits, active) {
        if (!active) return@pointerInput
        awaitEachGesture {
            val down = awaitFirstDown(requireUnconsumed = false)
            val centre = Offset(size.width / 2f, size.height / 2f)
            fun toWorld(p: Offset) = (p - centre - controller.pan) / controller.scale
            val circle = if (onCurrentCircleTap != null && circleLabelsEnabled(currentHideNames, controller.scale))
                circleHits.at(down.position) else null
            val hit = if (circle == null) sim.personHit(toWorld(down.position), controller.scale, currentHighlightId) else -1
            var moved = 0f
            if (hit >= 0) {
                sim.held = hit; sim.heldX = sim.x[hit]; sim.heldY = sim.y[hit]; sim.reheat()
                try {
                    while (true) {
                        val ev = awaitPointerEvent()
                        val ch = ev.changes.firstOrNull { it.id == down.id } ?: break
                        if (!ch.pressed) break
                        val d = ch.positionChange()
                        moved += d.getDistance()
                        val p = toWorld(ch.position)
                        sim.heldX = p.x; sim.heldY = p.y
                        ch.consume()
                    }
                } finally {
                    sim.held = -1
                }
                if (moved < 12f) onCurrentTap(currentNodes[hit])
            } else {
                var singlePointer = true
                while (true) {
                    val ev = awaitPointerEvent()
                    if (circle != null && ev.changes.any { it.id != down.id && (it.pressed || it.previousPressed) }) singlePointer = false
                    if (ev.changes.none { it.pressed }) {
                        if (circle != null && ev.changes.any { it.isConsumed || (it.position - down.position).getDistance() >= 12f }) {
                            singlePointer = false
                        }
                        break
                    }
                    // A fixed picture leaves the drag to the page (its scroll), which may take it.
                    if (ev.changes.any { it.isConsumed }) { moved = Float.MAX_VALUE; break }
                    val p = ev.calculatePan()
                    moved += p.getDistance()
                    if (controller.backgroundGesture(p, ev.calculateZoom(), ev.calculateCentroid(useCurrent = true), centre, moved)) {
                        ev.changes.forEach { it.consume() }
                    }
                }
                if (moved < 12f) {
                    if (circle == null) onCurrentBackground()
                    else if (singlePointer) onCurrentCircleTap?.invoke(circle)
                }
            }
        }
    }) {
        @Suppress("UNUSED_EXPRESSION") frame
        controller.viewSize = size
        circleHits.clear()
        if (!ready) return@Canvas
        val scale = controller.scale
        val centre = Offset(size.width / 2f, size.height / 2f) + controller.pan
        val t = phase.coerceIn(0f, 1f)
        if (drawnLayout != null) {
            drawnLayout.record(t)
            lastDrawn[0] = drawnLayout
        }
        fun at(i: Int): Offset {
            val position = drawnLayout?.position(i) ?: Offset(sim.drawX(i, t), sim.drawY(i, t))
            return centre + position * scale
        }
        val selecting = searching || prominent.isNotEmpty()
        val circleSelected = !searching && highlightCircle.isNotEmpty()
        val showProminentNames = searching || highlightId != null
        for (k in sim.linkA.indices) {
            val a = sim.linkA[k]
            val b = sim.linkB[k]
            val na = sim.nodes[a]; val nb = sim.nodes[b]
            val mine = selecting && !searching && (na.id == highlightId || nb.id == highlightId)
            val circleEdge = circleSelected && circleLinkHighlighted(highlightCircle, na.id, nb.id)
            val same = na.group == nb.group
            val emphasis = (sim.linkS[k] + sim.linkW[k]) * 0.5f
            // The user's links (Show me) are fainter than any other: they reach almost everyone.
            val baseColour = if (same && !sim.linkMine[k]) forceGroupColour(na.group) else lineColour
            var c = graphLinkColour(baseColour, sim.linkMine[k], same, emphasis)
            var width = (1.2f + 3.3f * emphasis) * scale.coerceIn(0.5f, 1.5f)
            if (mine) { c = ringColour(sim.nodes[sim.indexOf(highlightId!!)], lineColour).copy(alpha = 0.95f); width *= 2.2f }
            else if (circleEdge) { c = forceGroupColour(na.group).copy(alpha = 0.95f); width *= 2.2f }
            else if (selecting) c = c.copy(alpha = c.alpha * 0.2f)
            drawLine(c, at(a), at(b), strokeWidth = width)
        }
        // Names fill in with zoom, the most connected first, on a soft halo so they read over links.
        val halo = surface.copy(alpha = 0.78f)
        val occupied = if (circleLabelsEnabled(hideNames, scale) && namedMembers.isNotEmpty()) mutableListOf<Rect>() else null
        for (i in 0 until sim.n) {
            val node = sim.nodes[i]
            val big = node.id == pinnedId || (!searching && node.id == highlightId)
            val r = nodeRadius(node, big, sim.params.radius) * scale
            val p = at(i)
            if (p.x < -r || p.y < -r || p.x > size.width + r || p.y > size.height + r) continue
            val dim = if (selecting && node.id !in prominent) 0.2f else 1f
            val ring = ringColour(node, lineColour)
            if (node.me) {
                // The You node: a double ring in the text colour, set apart from every circle's.
                drawCircle(ring.copy(alpha = dim), r + 7f, p, style = Stroke(width = 2.5f))
                drawCircle(surface.copy(alpha = dim), r + 4.5f, p)
                drawCircle(ring.copy(alpha = dim), r + 3f, p)
            }
            drawCircle(surface.copy(alpha = dim), r + 2.5f, p)
            drawCircle(ring.copy(alpha = dim), r + 1.5f, p)
            val pic = pictures[nodes[i].avatar]
            if (pic != null) {
                val clip = Path().apply { addOval(androidx.compose.ui.geometry.Rect(p, r)) }
                clipPath(clip) {
                    drawImage(pic, srcOffset = IntOffset.Zero, srcSize = IntSize(pic.width, pic.height),
                        dstOffset = IntOffset((p.x - r).roundToInt(), (p.y - r).roundToInt()), dstSize = IntSize((2 * r).roundToInt(), (2 * r).roundToInt()),
                        alpha = dim)
                }
            } else {
                drawCircle(ring.copy(alpha = 0.85f * dim), r, p)
                if (r >= 7f) {
                    val t = measurer.measure(node.name.take(1).uppercase(), TextStyle(color = Color.White.copy(alpha = dim), fontSize = (r * 0.9f / density).sp))
                    drawText(t, topLeft = Offset(p.x - t.size.width / 2f, p.y - t.size.height / 2f))
                }
            }
            if (big) drawCircle(ring, r + 4f, p, style = Stroke(width = 2.5f))
            val outlined = node.id in outlinedPeople
            if (outlined) drawCircle(outlineColour, r + 6f, p, style = Stroke(width = outlinedPeopleWidth))
            val named = !hideNames && (big || (outlined && outlinedPeople.size <= 12) || (showProminentNames && node.id in prominent) ||
                ((!selecting || circleSelected) && nameShown(node.weight, scale)))
            if (named) {
                val label = labels.getOrPut(node.id) {
                    measurer.measure(nodeLabel(node), TextStyle(color = labelColour, fontSize = 11.sp, fontWeight = FontWeight.Medium))
                }
                val tl = Offset(p.x - label.size.width / 2f, p.y + r + 3f)
                val pad = 3f * density
                val labelBox = Rect(Offset(tl.x - pad, tl.y - pad / 2), Size(label.size.width + 2 * pad, label.size.height + pad))
                occupied?.add(labelBox)
                drawRoundRect(halo.copy(alpha = halo.alpha * dim), labelBox.topLeft, labelBox.size,
                    androidx.compose.ui.geometry.CornerRadius(label.size.height / 2f))
                drawText(label, topLeft = tl, alpha = dim)
            }
        }
        if (occupied != null) {
            val margin = 6f * density
            val viewport = Rect(margin, margin, size.width - margin, size.height - margin)
            val anchors = namedMembers.mapNotNull { (id, members) ->
                var sum = Offset.Zero
                var count = 0
                for (i in members) {
                    val point = at(i)
                    if (viewport.contains(point)) { sum += point; count++ }
                }
                if (count == 0) null else CircleLabelAnchor(id, sum / count.toFloat(), count)
            }.sortedWith(compareByDescending<CircleLabelAnchor> { it.visibleMembers }.thenBy { it.id })
            val pad = 4f * density
            val swatch = 10f * density
            // At most a screenful of labels. Count and circle ID keep their placement order stable.
            for (a in anchors.take(MaxCircleLabels)) {
                val text = circleLabelLayouts.getOrPut(a.id) {
                    measurer.measure(circleNames.getValue(a.id), TextStyle(color = labelColour, fontSize = 11.sp, fontWeight = FontWeight.SemiBold),
                        maxLines = 1, overflow = TextOverflow.Ellipsis, constraints = Constraints(maxWidth = (144f * density).roundToInt().coerceAtLeast(1)))
                }
                val labelSize = Size(text.size.width + 2 * pad + swatch, text.size.height + pad)
                val box = placeCircleLabel(a.position, labelSize, viewport, occupied) ?: continue
                occupied += box
                if (onCircleTap != null) circleHits.add(a.id, box)
                drawRoundRect(surface.copy(alpha = 0.94f), box.topLeft, box.size, androidx.compose.ui.geometry.CornerRadius(box.height / 2f))
                drawCircle(forceGroupColour(a.id), 2.5f * density, Offset(box.left + pad + 2.5f * density, box.center.y))
                drawText(text, topLeft = box.topLeft + Offset(pad + swatch, pad / 2))
            }
        }
    }
}
