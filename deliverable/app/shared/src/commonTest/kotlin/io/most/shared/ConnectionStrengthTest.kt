package io.most.shared

import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.compositeOver
import androidx.compose.ui.graphics.luminance
import kotlin.math.abs
import kotlin.math.exp
import kotlin.math.sqrt
import kotlin.random.Random
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/**
 * Connection strength (graph.md "Sizing"): a link's weight becomes a strength by rank, and the
 * Connection strength factor makes stronger links shorter and stiffer. People and links are made up.
 */
class ConnectionStrengthTest {
    @Test
    fun strengthsByRank() {
        // One huge chat does not squash the rest: by rank, 2 sits in the middle, not near 0.
        val s = linkStrengths(floatArrayOf(1f, 2f, 500f))
        assertEquals(0f, s[0]); assertEquals(0.5f, s[1]); assertEquals(1f, s[2])
        // Equal weights share their middle rank.
        val t = linkStrengths(floatArrayOf(3f, 1f, 1f, 1f, 2f))
        assertEquals(0.25f, t[1]); assertEquals(t[1], t[2]); assertEquals(t[1], t[3])
        assertEquals(0.75f, t[4]); assertEquals(1f, t[0])
        // All equal, one link or none: the middle.
        assertTrue(linkStrengths(floatArrayOf(2f, 2f, 2f)).all { it == 0.5f })
        assertEquals(0.5f, linkStrengths(floatArrayOf(7f))[0])
        assertEquals(0, linkStrengths(FloatArray(0)).size)
    }

    @Test
    fun springParameters() {
        // Off: every link is the same spring.
        for (s in listOf(0f, 0.3f, 1f)) {
            assertEquals(1f, springRest(s, 0f))
            assertEquals(BaseStiffness, springStiffness(s, 0f))
        }
        // On: a stronger link is shorter and stiffer, more so the higher the factor.
        for (k in listOf(0.5f, 1f, 2f, 3f)) {
            assertTrue(springRest(1f, k) < springRest(0.5f, k) && springRest(0.5f, k) < springRest(0f, k), "k=$k")
            assertTrue(springStiffness(1f, k) > springStiffness(0f, k), "k=$k")
        }
        assertEquals(0.75f, springRest(1f, 1f)); assertEquals(1.25f, springRest(0f, 1f))
        assertTrue(springRest(1f, 2f) < springRest(1f, 1f))
        // Kept within bounds however high the factor.
        assertEquals(MinRest, springRest(1f, 3f)); assertEquals(MaxRest, springRest(0f, 3f))
        assertEquals(MaxStiffness, springStiffness(1f, 3f))
    }

    @Test
    fun multiplierScalesRankBeforeTheSpringIsBounded() {
        val connection = 0.2f
        assertEquals(springRest(0.5f, connection), springRest(0.5f, connection, 1f))
        assertEquals(springStiffness(0.5f, connection), springStiffness(0.5f, connection, 1f))
        assertEquals(springRest(1f, connection), springRest(0.5f, connection, 2f))
        assertEquals(springStiffness(1f, connection), springStiffness(0.5f, connection, 2f))
        assertTrue(springRest(1f, connection, 2f) < springRest(1f, connection))
        assertTrue(springStiffness(1f, connection, 2f) > springStiffness(1f, connection))
        assertEquals(springRest(0f, connection, 0f), springRest(1f, connection, 0f))
        assertEquals(BaseStiffness, springStiffness(1f, connection, 0f))
        assertEquals(MinRest, springRest(1f, 3f, 3f))
        assertEquals(MaxStiffness, springStiffness(1f, 3f, 3f))
    }

    @Test
    fun multiplierReachesTheExistingSimulation() {
        val nodes = listOf(ForceNode(1, "A"), ForceNode(2, "B"), ForceNode(3, "C"))
        val links = listOf(ForceLink(1, 2, 0.5f), ForceLink(1, 3, 4f))
        val auto = ForceParams.forNetwork(nodes.size)
        val original = ForceSim(nodes, links, params = auto)
        val adjusted = ForceSim(nodes, links, params = auto)
        assertTrue(adjusted.applyParams(auto.copy(linkStrengthMultiplier = 2f)))
        original.tick()
        adjusted.tick()
        assertTrue(!original.x.contentEquals(adjusted.x) || !original.y.contentEquals(adjusted.y))
        assertTrue(original.linkS.contentEquals(adjusted.linkS))
        assertTrue(original.linkW.contentEquals(adjusted.linkW))
        assertTrue(original.linkA.contentEquals(adjusted.linkA))
        assertTrue(original.linkB.contentEquals(adjusted.linkB))
    }

    @Test
    fun multiplierPersistsAndResetsIndependently() {
        val auto = ForceParams.forNetwork(100)
        val legacy = ForceOverrides.decode("strength=0.8;spacing=1.5")
        assertEquals(5f, legacy.applyTo(auto).linkStrengthMultiplier)
        val changed = legacy.with(ForceKnob.LinkStrength, 6.5f)
        assertEquals("6.5×", ForceKnob.LinkStrength.format(changed.applyTo(auto).linkStrengthMultiplier))
        assertEquals(changed, ForceOverrides.decode(changed.encode()))
        assertEquals(0.8f, changed.applyTo(auto).connection)
        assertEquals(1.5f, changed.effectiveSpacing)
        assertEquals(3f, ForceOverrides.decode("link_multiplier=3.0").applyTo(auto).linkStrengthMultiplier)
        assertEquals(10f, ForceOverrides.decode("link_multiplier=12.0").applyTo(auto).linkStrengthMultiplier)
        assertEquals(0f, ForceOverrides.decode("link_multiplier=-1.0").applyTo(auto).linkStrengthMultiplier)
        assertEquals(5f, ForceOverrides.decode("link_multiplier=NaN").applyTo(auto).linkStrengthMultiplier)
        assertEquals(auto, ForceOverrides().applyTo(auto))
    }

    @Test
    fun weakLinksKeepContrastInLightAndDarkThemes() {
        fun contrast(line: Color, surface: Color): Float {
            val rendered = line.compositeOver(surface).luminance()
            val background = surface.luminance()
            return (maxOf(rendered, background) + 0.05f) / (minOf(rendered, background) + 0.05f)
        }

        for (dark in listOf(false, true)) {
            val theme = mostColorScheme(dark)
            val weak = graphLinkColour(theme.onSurface, userLink = false, sameCircle = false, emphasis = 0f)
            val strong = graphLinkColour(theme.onSurface, userLink = false, sameCircle = false, emphasis = 1f)
            assertTrue(contrast(weak, theme.surface) > 1.2f)
            assertTrue(contrast(strong, theme.surface) > contrast(weak, theme.surface))
            val you = graphLinkColour(theme.onSurface, userLink = true, sameCircle = false, emphasis = 0f)
            assertTrue(contrast(you, theme.surface) > 1.1f)
            for (group in 0L..9L) {
                val weakCircle = graphLinkColour(forceGroupColour(group), userLink = false, sameCircle = true, emphasis = 0f)
                assertTrue(contrast(weakCircle, theme.surface) > 1.2f, "circle $group dark $dark")
            }
        }
    }

    @Test
    fun sliderKeptInPrefs() {
        val auto = ForceParams.auto(100)
        assertEquals(ForceParams.DefaultConnection, auto.connection)
        val o = ForceOverrides().with(ForceKnob.Connection, 2.5f)
        assertEquals(2.5f, o.applyTo(auto).connection)
        assertEquals(o, ForceOverrides.decode(o.encode()))
        assertTrue(o.encode().contains("strength=2.5"))
        assertEquals(3f, ForceOverrides().with(ForceKnob.Connection, 9f).applyTo(auto).connection)
        assertEquals(0f, ForceOverrides().with(ForceKnob.Connection, -1f).applyTo(auto).connection)
    }

    /** In a running picture: off, strong and weak links settle alike; on, strong ties sit closer. */
    @Test
    fun strongTiesSitCloser() {
        val g = shape(120, communities = 3, seed = 5)
        val off = run(g, 0f, 0)
        val on = run(g, 2f, 0)
        assertTrue(off.strongWeak > 0.8f, "off ${off.strongWeak}")
        assertTrue(on.strongWeak < off.strongWeak - 0.15f, "on ${on.strongWeak} off ${off.strongWeak}")
        assertEquals(0, on.overlaps)
    }

    /**
     * The experiment behind the default (graph.md "Sizing"): realistic shapes for k in
     * {0, 0.5, 1, 2, 3}, printing the strong to weak link length ratio, community separation, steps to
     * settle and overlaps, over three starts each.
     */
    @Test
    fun experiment() {
        for ((label, g) in listOf("fictional 40" to shape(40, 2, 1), "realistic 300" to shape(300, 3, 2), "realistic 600" to shape(600, 4, 3))) {
            for (k in listOf(0f, 0.5f, 1f, 2f, 3f)) {
                val rs = (0 until 3).map { run(g, k, it) }
                val sep = rs.map { it.separation }
                val mean = sep.average()
                val spread = sqrt(sep.sumOf { (it - mean) * (it - mean) } / sep.size)
                println("EXP $label k=$k strongWeak=${f(rs.map { it.strongWeak.toDouble() }.average())} " +
                    "separation=${f(mean)}±${f(spread)} ticks=${rs.map { it.ticks }} overlaps=${rs.sumOf { it.overlaps }}")
                assertTrue(rs.all { it.overlaps == 0 && it.finite }, "$label k=$k")
            }
        }
    }

    @Test
    fun fixedPictureLeavesDragsToThePage() {
        val c = ForceGraphController()
        c.pannable = false
        assertFalse(c.backgroundGesture(Offset(0f, 40f), 1.2f, Offset(10f, 10f), Offset(100f, 100f), 40f))
        assertEquals(1f, c.scale); assertEquals(Offset.Zero, c.pan); assertTrue(c.follow)
        val d = ForceGraphController()
        assertTrue(d.backgroundGesture(Offset(0f, 40f), 1f, Offset(10f, 10f), Offset(100f, 100f), 40f))
        assertEquals(Offset(0f, 40f), d.pan); assertFalse(d.follow)
    }

    private fun f(v: Double) = ((v * 100).toInt() / 100.0).toString()

    private class Shape(val nodes: List<ForceNode>, val links: List<ForceLink>, val community: Map<Long, Int>)

    private class Result(val strongWeak: Float, val separation: Double, val ticks: Int, val overlaps: Int, val finite: Boolean)

    /**
     * [n] made-up people in [communities] circles of uneven size, a few hubs, heavy-tailed weights:
     * inside a circle mostly 1 (one shared group) with some much stronger ties and one huge chat,
     * across circles weak (0.5, one email) with a few medium ones.
     */
    private fun shape(n: Int, communities: Int, seed: Int): Shape {
        val r = Random(seed)
        val comm = (1L..n.toLong()).associateWith { (r.nextFloat() * r.nextFloat() * communities * 1.6f).toInt().coerceAtMost(communities - 1) }
        val by = comm.entries.groupBy({ it.value }, { it.key })
        val links = HashMap<Pair<Long, Long>, Float>()
        fun add(a: Long, b: Long, w: Float) { if (a != b) links[minOf(a, b) to maxOf(a, b)] = w }
        fun weightIn(): Float = if (r.nextFloat() < 0.6f) 1f else (1f + exp(r.nextFloat() * 3f) - 1f)
        for ((_, ms) in by) {
            for (m in ms) repeat(3) { add(m, ms[r.nextInt(ms.size)], weightIn()) }
            // A hub knows a good share of their circle.
            val hub = ms.first()
            for (m in ms) if (r.nextFloat() < 0.3f) add(hub, m, weightIn())
        }
        repeat(n / 8) {
            val a = r.nextLong(1, n + 1L); val b = r.nextLong(1, n + 1L)
            if (comm[a] != comm[b]) add(a, b, if (r.nextFloat() < 0.8f) 0.5f else 1.5f)
        }
        val (a, b) = links.keys.first { comm[it.first] == comm[it.second] }
        links[a to b] = 120f
        val deg = HashMap<Long, Int>()
        for ((x, y) in links.keys) { deg[x] = (deg[x] ?: 0) + 1; deg[y] = (deg[y] ?: 0) + 1 }
        val maxDeg = deg.values.maxOrNull() ?: 1
        val nodes = (1L..n.toLong()).map { ForceNode(it, "P$it", group = comm[it]!!.toLong(), weight = (deg[it] ?: 0).toFloat() / maxDeg) }
        return Shape(nodes, links.map { (k, w) -> ForceLink(k.first, k.second, w) }, comm)
    }

    /** Settles [g] with factor [k] from start [start] (people's ids shifted so they start elsewhere). */
    private fun run(g: Shape, k: Float, start: Int): Result {
        val shift = start * 100_000L
        val nodes = g.nodes.map { it.copy(id = it.id + shift) }
        val links = g.links.map { ForceLink(it.a + shift, it.b + shift, it.weight) }
        val s = ForceSim(nodes, links, params = ForceParams.auto(nodes.size).copy(connection = k))
        var ticks = 0
        while (s.active && ticks < 3000) { s.tick(); ticks++ }
        fun d(i: Int, j: Int): Float { val dx = s.x[i] - s.x[j]; val dy = s.y[i] - s.y[j]; return sqrt(dx * dx + dy * dy) }
        // Strong (top quarter by strength) to weak (bottom quarter) link length.
        val idx = s.linkS.indices.sortedBy { s.linkS[it] }
        val q = maxOf(1, idx.size / 4)
        fun meanLen(ks: List<Int>) = ks.map { d(s.linkA[it], s.linkB[it]) }.average().toFloat()
        val strongWeak = meanLen(idx.takeLast(q)) / meanLen(idx.take(q))
        // Separation: mean distance between circles' centres over the mean distance of people to their own centre.
        val cs = g.community.values.toSet().sorted()
        val cx = HashMap<Int, Float>(); val cy = HashMap<Int, Float>(); val cn = HashMap<Int, Int>()
        for (i in 0 until s.n) {
            val c = g.community[s.nodes[i].id - shift]!!
            cx[c] = (cx[c] ?: 0f) + s.x[i]; cy[c] = (cy[c] ?: 0f) + s.y[i]; cn[c] = (cn[c] ?: 0) + 1
        }
        for (c in cs) { cx[c] = cx[c]!! / cn[c]!!; cy[c] = cy[c]!! / cn[c]!! }
        var within = 0.0
        for (i in 0 until s.n) {
            val c = g.community[s.nodes[i].id - shift]!!
            within += sqrt(((s.x[i] - cx[c]!!) * (s.x[i] - cx[c]!!) + (s.y[i] - cy[c]!!) * (s.y[i] - cy[c]!!)).toDouble())
        }
        within /= s.n
        var between = 0.0; var pairs = 0
        for (a in cs) for (b in cs) if (a < b) {
            between += sqrt(((cx[a]!! - cx[b]!!) * (cx[a]!! - cx[b]!!) + (cy[a]!! - cy[b]!!) * (cy[a]!! - cy[b]!!)).toDouble()); pairs++
        }
        var overlaps = 0
        for (i in 0 until s.n) for (j in i + 1 until s.n) if (d(i, j) < s.radiusOf(i) + s.radiusOf(j) - 0.5f) overlaps++
        val finite = (0 until s.n).all { s.x[it].isFinite() && s.y[it].isFinite() } && abs(strongWeak) < 1e6
        return Result(strongWeak, between / pairs / within, ticks, overlaps, finite)
    }
}
