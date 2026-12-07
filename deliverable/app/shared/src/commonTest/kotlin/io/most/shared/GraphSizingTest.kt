package io.most.shared

import kotlin.math.sqrt
import kotlin.random.Random
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/**
 * Sizes and forces that follow the number of people (graph.md "Sizing"): made-up pictures of about
 * 10, 50, 400 and 1000 people in circles settle with no two faces overlapping, circles held
 * together, and circles near each other rather than far apart.
 */
class GraphSizingTest {
    /** [n] people in circles of about 25 (at least 2 circles), well linked inside, a few links across. */
    private fun fixture(n: Int, seed: Int = 11): Pair<List<ForceNode>, List<ForceLink>> {
        val r = Random(seed)
        val circles = maxOf(2, n / 25)
        val nodes = (1L..n.toLong()).map { ForceNode(it, "P$it", group = it % circles, weight = r.nextFloat()) }
        val by = nodes.groupBy { it.group }
        val links = ArrayList<ForceLink>()
        for ((_, ms) in by) for (m in ms) repeat(3) {
            val o = ms[r.nextInt(ms.size)]
            if (o.id != m.id) links.add(ForceLink(m.id, o.id, 1f + r.nextInt(5)))
        }
        repeat(maxOf(1, n / 20)) { links.add(ForceLink(nodes[r.nextInt(n)].id, nodes[r.nextInt(n)].id, 1f)) }
        return nodes to links
    }

    private class Metrics(val minGapRatio: Float, val spread: Float, val apart: Float, val ticks: Int)

    private fun run(n: Int): Pair<ForceSim, Metrics> {
        val (nodes, links) = fixture(n)
        val s = ForceSim(nodes, links)
        var ticks = 0
        while (s.active && ticks < 3000) { s.tick(); ticks++ }
        // Faces: the smallest distance over the needed one (radii plus padding).
        var minRatio = Float.MAX_VALUE
        for (i in 0 until s.n) for (j in i + 1 until s.n) {
            val dx = s.x[i] - s.x[j]; val dy = s.y[i] - s.y[j]
            val need = s.radiusOf(i) + s.radiusOf(j)
            minRatio = minOf(minRatio, sqrt(dx * dx + dy * dy) / need)
        }
        // Circles: their people's mean distance from the circle's centre, and the mean distance
        // from each circle's centre to the nearest other one, both in link lengths.
        val groups = nodes.indices.groupBy { nodes[it].group }
        val cs = groups.mapValues { (_, ix) -> ix.map { s.x[it] }.average().toFloat() to ix.map { s.y[it] }.average().toFloat() }
        var spread = 0f
        for ((g, ix) in groups) { val (cx, cy) = cs.getValue(g); spread += ix.map { sqrt((s.x[it] - cx) * (s.x[it] - cx) + (s.y[it] - cy) * (s.y[it] - cy)) }.average().toFloat() }
        spread /= groups.size
        var apart = 0f
        for ((g, c) in cs) apart += cs.filterKeys { it != g }.values.minOf { o -> sqrt((c.first - o.first) * (c.first - o.first) + (c.second - o.second) * (c.second - o.second)) }
        apart /= cs.size
        val l = s.params.linkLength
        return s to Metrics(minRatio, spread / l, apart / l, ticks)
    }

    @Test
    fun sizesAtTenFiftyFourHundredAndAThousand() {
        val seen = HashMap<Int, ForceParams>()
        for (n in listOf(10, 50, 400, 1000)) {
            val (s, m) = run(n)
            val p = s.params
            seen[n] = p
            println("n=$n radius=${p.radius} link=${p.linkLength} charge=${p.charge} gravity=${p.gravity} cluster=${p.clusterPull} " +
                "minGap=${m.minGapRatio} spread=${m.spread} apart=${m.apart} ticks=${m.ticks}")
            assertTrue(!s.active, "n=$n settles")
            // No two faces overlap at rest.
            assertTrue(m.minGapRatio >= 0.99f, "n=$n faces overlap: ${m.minGapRatio}")
            // Circles hold together, and sit near each other: their centres are a few circle widths apart at most.
            assertTrue(m.apart < 4f * m.spread + 3f, "n=$n circles too far apart: ${m.apart} vs spread ${m.spread}")
            for (i in 0 until s.n) assertTrue(s.x[i].isFinite() && s.y[i].isFinite())
        }
        // Bigger pictures get smaller faces and a stronger circle pull; never below the floor.
        assertTrue(seen.getValue(10).radius >= seen.getValue(50).radius && seen.getValue(50).radius > seen.getValue(400).radius)
        assertTrue(seen.getValue(1000).radius >= 22f && seen.getValue(10).radius <= 32f)
        assertTrue(seen.getValue(1000).clusterPull > seen.getValue(10).clusterPull)
        // Links are always long enough for two faces and the padding.
        for (p in seen.values) assertTrue(p.linkLength * 0.7f >= 2 * p.radius * 0.9f)
    }

    @Test
    fun networkDefaultsAndResetReadBackTheAdvancedValues() {
        for (count in listOf(1, 10, 300, 1000)) {
            val network = ForceParams.forNetwork(count)
            assertEquals(
                ForceParams.auto(count).copy(radius = 48f, linkLength = 63f, charge = 300f, gravity = 0.15f,
                    clusterPull = 0f, connection = 0.65f, linkStrengthMultiplier = 5f),
                network,
            )
            assertEquals(network, ForceOverrides.decode(null).applyTo(network))
            assertEquals(network, ForceOverrides().applyTo(network))
        }
        val network = ForceParams.forNetwork(300)
        val labels = mapOf(ForceKnob.Radius to "48", ForceKnob.Charge to "300", ForceKnob.Link to "63",
            ForceKnob.Gravity to "0.15", ForceKnob.Cluster to "0.0", ForceKnob.Connection to "0.65",
            ForceKnob.LinkStrength to "5×")
        for ((knob, label) in labels) {
            val value = knob.get(network)
            assertTrue(value in knob.min..knob.max)
            assertEquals(label, knob.format(value))
        }
    }

    @Test
    fun networkKeepsExplicitOverridesIncludingZero() {
        val network = ForceParams.forNetwork(300)
        val saved = ForceOverrides.decode("radius=20.0;charge=1250.0;gravity=0.0;cluster=0.0;strength=0.0;link=77")
        assertEquals(network.copy(radius = 20f, linkLength = 77f, charge = 1250f, gravity = 0f, clusterPull = 0f, connection = 0f),
            saved.applyTo(network))
        assertEquals(network.copy(radius = 20f), ForceOverrides.decode("radius=20.0").applyTo(network))
        assertEquals(network.copy(clusterPull = 0.1f), ForceOverrides.decode("cluster=0.1").applyTo(network))
    }

    @Test
    fun spacingSharesAdvancedPreferencesWithoutChangingForceOverrides() {
        val old = ForceOverrides.decode("cluster=0.1;strength=1.6")
        assertEquals(2.5f, old.effectiveSpacing)
        assertEquals("strength=1.6;cluster=0.1", old.encode())

        val spacingOnly = ForceOverrides().withSpacing(1.5f)
        assertTrue(!spacingOnly.isAuto)
        val changed = old.withSpacing(1.5f).with(ForceKnob.Radius, 30f)
        assertEquals(changed, ForceOverrides.decode(changed.encode()))
        assertEquals(changed, ForceOverrides.decode("spacing=1.5;cluster=0.1;strength=1.6;radius=30"))
        assertEquals(0.5f, ForceOverrides.decode("spacing=0").effectiveSpacing)
        assertEquals(2.5f, ForceOverrides.decode("spacing=5").effectiveSpacing)
        assertTrue(ForceOverrides.decode("spacing=NaN;spacing=Infinity;spacing=bogus").isAuto)
        assertEquals(old, ForceOverrides.decode("spacing=bogus;strength=1.6;cluster=0.1"))

        val reset = ForceOverrides()
        assertTrue(reset.isAuto)
        assertEquals("", reset.encode())
        assertEquals(2.5f, reset.effectiveSpacing)
    }

    /** The Advanced sliders' changes go on top of the automatic values, are kept in prefs and reset. */
    @Test
    fun advancedOverrides() {
        val auto = ForceParams.auto(400)
        val o = ForceOverrides().with(ForceKnob.Radius, 20f).with(ForceKnob.Cluster, 0.05f)
        val p = o.applyTo(auto)
        assertEquals(20f, p.radius); assertEquals(0.05f, p.clusterPull); assertEquals(auto.linkLength, p.linkLength)
        assertEquals(o, ForceOverrides.decode(o.encode()))
        assertTrue(ForceOverrides.decode("").isAuto && ForceOverrides.decode("junk;radius=x;nope=3").isAuto)
        // Out of range is clamped.
        assertEquals(ForceKnob.Radius.max, ForceOverrides().with(ForceKnob.Radius, 999f).applyTo(auto).radius)
        assertEquals(auto, ForceOverrides().applyTo(auto))
        // A change reaches a live picture and wakes it.
        val (nodes, links) = fixture(30)
        val s = ForceSim(nodes, links)
        s.settle()
        assertTrue(s.applyParams(p) && s.active && s.params == p)
        assertTrue(!s.applyParams(p))
    }
}
