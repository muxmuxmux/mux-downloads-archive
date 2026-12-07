package io.most.shared

import kotlin.math.exp
import kotlin.math.sqrt
import kotlin.random.Random
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/**
 * Show me (graph.md "Show me"): the user as one You node, linked to the people drawn, its links
 * pulling softly. People and links are made up.
 */
class ShowMeTest {
    private fun node(id: Long, circle: Long = 1, strength: Double = 1.0) =
        GraphNetworkNode(person = GraphPerson(id, "P$id"), circle = circle, strength = strength)

    private val net = GraphNetwork(
        state = "on",
        nodes = listOf(node(2), node(3), node(4)),
        links = listOf(GraphNetworkLink(2, 3, 2.0), GraphNetworkLink(3, 4, 1.0)),
        me = GraphMe(GraphPerson(1, "Alice", "blob:alice"), listOf(
            GraphNetworkLink(1, 2, 3.5), GraphNetworkLink(1, 3, 0.5), GraphNetworkLink(1, 9, 2.0),
        )),
    )

    @Test
    fun theNodeOnlyWhenOn() {
        val (offNodes, offLinks) = forceDataOf(net)
        assertEquals(listOf(2L, 3L, 4L), offNodes.map { it.id })
        assertEquals(2, offLinks.size)
        assertTrue(offNodes.none { it.me })
        assertEquals(forceDataOf(net) , forceDataOf(net, showMe = false))
        val (nodes, links) = forceDataOf(net, showMe = true)
        val you = nodes.single { it.me }
        assertEquals(1L, you.id); assertEquals("blob:alice", you.avatar); assertEquals(MeGroup, you.group)
        assertEquals("You", nodeLabel(you))
        // The people and their own links are untouched.
        assertEquals(offNodes, nodes.filter { !it.me }); assertEquals(offLinks, links.take(2))
        // No user at all without one from the core.
        assertTrue(forceDataOf(net.copy(me = null), showMe = true).first.none { it.me })
    }

    @Test
    fun linksAndWeights() {
        val (_, links) = forceDataOf(net, showMe = true)
        val mine = links.filter { it.a == 1L }
        // Only to people drawn (9 is not), with their weights.
        assertEquals(listOf(ForceLink(1, 2, 3.5f), ForceLink(1, 3, 0.5f)), mine)
        // The minimum link strength hides the user's weaker links too.
        assertEquals(listOf(ForceLink(1, 2, 3.5f)), forceDataOf(net, showMe = true, minStrength = 1).second.filter { it.a == 1L })
        // Filters narrow the people first; the user links to whoever is left.
        val shown = applyNetworkFilters(net, NetworkFilters(maxPeople = 1))
        val (n2, l2) = forceDataOf(shown, showMe = true)
        assertEquals(2, n2.size)
        assertTrue(l2.all { it.b in n2.map { n -> n.id } })
    }

    @Test
    fun noDuplicateSelf() {
        // The core never sends a self person as a person; if one came anyway, it is not drawn twice.
        val withSelf = net.copy(nodes = net.nodes + node(1))
        assertEquals(1, forceDataOf(withSelf, showMe = true).first.count { it.id == 1L })
        assertTrue(forceDataOf(withSelf, showMe = true).first.none { it.me })
        // A link to a person repeated: one link.
        val twice = net.copy(me = net.me!!.copy(links = net.me!!.links + GraphNetworkLink(1, 2, 3.5)))
        val (nodes, links) = forceDataOf(twice, showMe = true)
        assertEquals(1, nodes.count { it.me })
        assertEquals(1, links.count { it.a == 1L && it.b == 2L })
    }

    @Test
    fun inTheSimulation() {
        val g = shape(120, 3, seed = 4)
        val plain = ForceSim(g.nodes, g.links)
        val (nodes, links) = withMe(g, Random(9))
        val s = ForceSim(nodes, links)
        // The people's links keep their strengths and widths.
        assertFalse(s.pinned(s.meIndex))
        assertEquals(-1, plain.meIndex)
        for (k in plain.linkA.indices) {
            assertEquals(plain.linkS[k], s.linkS[k]); assertEquals(plain.linkW[k], s.linkW[k])
            assertFalse(s.linkMine[k])
        }
        assertTrue((plain.linkA.size until s.linkA.size).all { s.linkMine[it] })
        assertEquals(MeScale * s.params.radius, s.radiusOf(s.meIndex))
        s.settle()
        // Nobody overlaps the settled You node.
        val mx = s.x[s.meIndex]; val my = s.y[s.meIndex]
        for (i in 0 until s.n) if (i != s.meIndex) {
            val dx = s.x[i] - mx; val dy = s.y[i] - my
            assertTrue(sqrt(dx * dx + dy * dy) >= s.radiusOf(i) + s.radiusOf(s.meIndex) - 0.5f)
        }
        // It moves from its release position under the graph's normal forces.
        s.held = s.meIndex; s.heldX = 300f; s.heldY = -200f; s.reheat(); s.tick()
        assertEquals(300f, s.x[s.meIndex]); assertEquals(-200f, s.y[s.meIndex])
        s.held = -1; s.tick()
        assertTrue(s.x[s.meIndex] > 250f && s.y[s.meIndex] < -150f)
        // It keeps its settled position when people or links change.
        val filtered = ForceSim(nodes, links.dropLast(3), from = s)
        assertEquals(s.x[s.meIndex], filtered.x[filtered.meIndex])
        assertEquals(s.y[s.meIndex], filtered.y[filtered.meIndex])
    }

    @Test
    fun keptInPrefs() {
        assertEquals("graph.me", ShowMePrefKey)
        // Off by default, with both explicit choices preserved.
        assertFalse(showMeOf(null)); assertTrue(showMeOf("1")); assertFalse(showMeOf("0"))
        assertNull(GraphNetwork().me)
        assertEquals(MeAttraction, ForceParams.auto(100).meAttraction)
    }

    /**
     * The experiment behind [MeAttraction] (graph.md "Show me"): the pictures of
     * ConnectionStrengthTest with the user linked to 85% of people, for factors 1 to 0.1, three
     * starts each, printing circle separation (without the user, and with), how close the user's
     * strongest quarter sits against the weakest, and where the user ends up.
     */
    @Test
    fun experiment() {
        for ((label, g) in listOf("fictional 40" to shape(40, 2, 1), "realistic 300" to shape(300, 3, 2), "realistic 600" to shape(600, 4, 3))) {
            val base = (0 until 3).map { run(g, null, it) }
            println("EXP-ME $label without separation=${f(base.map { it.separation }.average())}")
            for (k in listOf(1f, 0.5f, 0.3f, 0.2f, 0.1f)) {
                val rs = (0 until 3).map { run(g, k, it) }
                println("EXP-ME $label factor=$k separation=${f(rs.map { it.separation }.average())} " +
                    "strongWeak=${f(rs.map { it.strongWeak }.average())} youOff=${f(rs.map { it.youOff }.average())} " +
                    "ticks=${rs.map { it.ticks }} overlaps=${rs.sumOf { it.overlaps }}")
                assertTrue(rs.all { it.overlaps == 0 }, "$label factor=$k")
            }
        }
    }

    private fun f(v: Double) = ((v * 100).toInt() / 100.0).toString()

    private class Shape(val nodes: List<ForceNode>, val links: List<ForceLink>, val community: Map<Long, Int>)

    private class Result(val separation: Double, val strongWeak: Double, val youOff: Double, val ticks: Int, val overlaps: Int)

    /** The user (id 0) linked to 85% of [g]'s people, heavy-tailed weights (a few chats, most a group or two). */
    private fun withMe(g: Shape, r: Random, shift: Long = 0): Pair<List<ForceNode>, List<ForceLink>> {
        val you = ForceNode(shift, "Alice", group = MeGroup, weight = 1f, me = true)
        val mine = g.nodes.filter { r.nextFloat() < 0.85f }.map { ForceLink(shift, it.id, 0.5f + exp(r.nextFloat() * 2.5f) - 1f) }
        return (g.nodes + you) to (g.links + mine)
    }

    /** As ConnectionStrengthTest's shapes: [n] people in [communities] uneven circles with hubs. */
    private fun shape(n: Int, communities: Int, seed: Int): Shape {
        val r = Random(seed)
        val comm = (1L..n.toLong()).associateWith { (r.nextFloat() * r.nextFloat() * communities * 1.6f).toInt().coerceAtMost(communities - 1) }
        val by = comm.entries.groupBy({ it.value }, { it.key })
        val links = HashMap<Pair<Long, Long>, Float>()
        fun add(a: Long, b: Long, w: Float) { if (a != b) links[minOf(a, b) to maxOf(a, b)] = w }
        fun weightIn(): Float = if (r.nextFloat() < 0.6f) 1f else (1f + exp(r.nextFloat() * 3f) - 1f)
        for ((_, ms) in by) {
            for (m in ms) repeat(3) { add(m, ms[r.nextInt(ms.size)], weightIn()) }
            val hub = ms.first()
            for (m in ms) if (r.nextFloat() < 0.3f) add(hub, m, weightIn())
        }
        repeat(n / 8) {
            val a = r.nextLong(1, n + 1L); val b = r.nextLong(1, n + 1L)
            if (comm[a] != comm[b]) add(a, b, if (r.nextFloat() < 0.8f) 0.5f else 1.5f)
        }
        val deg = HashMap<Long, Int>()
        for ((x, y) in links.keys) { deg[x] = (deg[x] ?: 0) + 1; deg[y] = (deg[y] ?: 0) + 1 }
        val maxDeg = deg.values.maxOrNull() ?: 1
        val nodes = (1L..n.toLong()).map { ForceNode(it, "P$it", group = comm[it]!!.toLong(), weight = (deg[it] ?: 0).toFloat() / maxDeg) }
        return Shape(nodes, links.map { (k, w) -> ForceLink(k.first, k.second, w) }, comm)
    }

    /** Settles [g] with the user at factor [k] (null: without the user) from start [start]. */
    private fun run(g: Shape, k: Float?, start: Int): Result {
        val shift = start * 100_000L
        val sg = Shape(g.nodes.map { it.copy(id = it.id + shift) }, g.links.map { ForceLink(it.a + shift, it.b + shift, it.weight) },
            g.community.mapKeys { it.key + shift })
        val (nodes, links) = if (k == null) sg.nodes to sg.links else withMe(sg, Random(77 + start), shift)
        // Reproduce the center-pinned calibration recorded in graph.md.
        val s = ForceSim(nodes, links, pinnedId = nodes.firstOrNull { it.me }?.id,
            params = ForceParams.auto(sg.nodes.size).copy(meAttraction = k ?: MeAttraction))
        var ticks = 0
        while (s.active && ticks < 3000) { s.tick(); ticks++ }
        fun d(i: Int, j: Int): Float { val dx = s.x[i] - s.x[j]; val dy = s.y[i] - s.y[j]; return sqrt(dx * dx + dy * dy) }
        val people = (0 until s.n).filter { it != s.meIndex }
        val cs = sg.community.values.toSet().sorted()
        val cx = HashMap<Int, Float>(); val cy = HashMap<Int, Float>(); val cn = HashMap<Int, Int>()
        for (i in people) {
            val c = sg.community[s.nodes[i].id]!!
            cx[c] = (cx[c] ?: 0f) + s.x[i]; cy[c] = (cy[c] ?: 0f) + s.y[i]; cn[c] = (cn[c] ?: 0) + 1
        }
        for (c in cs) { cx[c] = cx[c]!! / cn[c]!!; cy[c] = cy[c]!! / cn[c]!! }
        var within = 0.0
        for (i in people) {
            val c = sg.community[s.nodes[i].id]!!
            within += sqrt(((s.x[i] - cx[c]!!) * (s.x[i] - cx[c]!!) + (s.y[i] - cy[c]!!) * (s.y[i] - cy[c]!!)).toDouble())
        }
        within /= people.size
        var between = 0.0; var pairs = 0
        for (a in cs) for (b in cs) if (a < b) {
            between += sqrt(((cx[a]!! - cx[b]!!) * (cx[a]!! - cx[b]!!) + (cy[a]!! - cy[b]!!) * (cy[a]!! - cy[b]!!)).toDouble()); pairs++
        }
        var strongWeak = 1.0
        var youOff = 0.0
        if (s.meIndex >= 0) {
            val mine = s.linkA.indices.filter { s.linkMine[it] }.sortedBy { s.linkS[it] }
            val q = maxOf(1, mine.size / 4)
            fun meanLen(ks: List<Int>) = ks.map { d(s.linkA[it], s.linkB[it]).toDouble() }.average()
            strongWeak = meanLen(mine.takeLast(q)) / meanLen(mine.take(q))
            // The user's distance from the people's centre, in link lengths.
            val mx = people.map { s.x[it] }.average(); val my = people.map { s.y[it] }.average()
            youOff = sqrt((s.x[s.meIndex] - mx) * (s.x[s.meIndex] - mx) + (s.y[s.meIndex] - my) * (s.y[s.meIndex] - my)) / s.params.linkLength
        }
        var overlaps = 0
        for (i in 0 until s.n) for (j in i + 1 until s.n) if (d(i, j) < s.radiusOf(i) + s.radiusOf(j) - 0.5f) overlaps++
        return Result(between / pairs / within, strongWeak, youOff, ticks, overlaps)
    }
}
