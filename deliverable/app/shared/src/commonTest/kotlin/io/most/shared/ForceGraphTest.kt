package io.most.shared

import kotlin.io.encoding.Base64
import kotlin.math.sqrt
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertSame
import kotlin.test.assertTrue

/** The live graph's simulation (graph.md "Graph page"). People and links are made up. */
class ForceGraphTest {
    @Test
    fun circleRegroupRedrawsTheSameLayoutFromTheLastVisibleFrame() {
        val nodes = listOf(ForceNode(1, "A", group = 1), ForceNode(2, "B", group = 1), ForceNode(3, "C", group = 1))
        val links = listOf(ForceLink(1, 2, 4f), ForceLink(2, 3, 2f))
        val sim = ForceSim(nodes, links, pinnedId = 1)
        sim.tick()
        val drawn = ForceGraphDrawnLayout(sim, links, regroupVersion = 0)
        drawn.record(0.4f)
        val expected = nodes.indices.map(drawn::position)
        // The animation loop can tick before the next draw. Regroup from the displayed frame.
        sim.tick()
        sim.alpha = ForceSim.AlphaMin
        val regrouped = nodes.map { if (it.id == 3L) it.copy(group = 3) else it }
        val updated = drawn.continueWith(regrouped, links, 1, sim.params)
        assertSame(sim, updated)
        val springs = sim.linkS.toList()
        assertTrue(updated.applyCircles(regrouped, drawn))
        assertEquals(expected.map { it.x }, updated.x.toList())
        assertEquals(expected.map { it.y }, updated.y.toList())
        assertEquals(expected.map { it.x }, updated.px.toList())
        assertEquals(springs, updated.linkS.toList())
        assertEquals(listOf(1L, 1L, 3L), updated.nodes.map { it.group })
        assertTrue(updated.pinned(0))
        assertTrue(updated.active)
        updated.settle()
        assertFalse(updated.active)
        assertNotEquals(expected.map { it.x }, updated.x.toList())
    }

    @Test
    fun clearingARegroupedCircleFilterKeepsVisiblePeopleById() {
        val oldNodes = listOf(ForceNode(1, "A"), ForceNode(2, "B"))
        val links = listOf(ForceLink(1, 2, 4f))
        val sim = ForceSim(oldNodes, links)
        sim.tick()
        val drawn = ForceGraphDrawnLayout(sim, links, regroupVersion = 0)
        drawn.record(0.4f)
        val nodes = listOf(oldNodes[1].copy(group = 2), oldNodes[0].copy(group = 2), ForceNode(3, "C", group = 3))
        val expanded = drawn.continueWith(nodes, links + ForceLink(1, 3), null, sim.params)
        assertEquals(nodes, expanded.nodes)
        assertEquals(drawn.position(1).x, expanded.drawX(0, 1f))
        assertEquals(drawn.position(0).y, expanded.drawY(1, 1f))
        assertTrue(expanded.warm)
        assertTrue(expanded.active)
    }

    @Test
    fun settledPositionsReopenWithoutMotionAndLayoutChangesRequireAnotherKey() {
        val nodes = listOf(ForceNode(1, "A"), ForceNode(2, "B"))
        val links = listOf(ForceLink(1, 2))
        val first = ForceSim(nodes, links)
        first.settle(600)
        val key = ForceLayoutKey("profile-a", nodes, links, null, first.params, first.spacing)
        val snapshot = assertNotNull(SettledForcePositions.capture(first, 1f)).encode(key)
        val reopened = ForceSim(nodes.reversed(), links)
        assertNotNull(SettledForcePositions.decode(key, snapshot)).restore(reopened)
        assertFalse(reopened.active)
        assertEquals(first.x.reversed(), reopened.x.toList())
        assertEquals(first.y.reversed(), reopened.py.toList())
        assertNotEquals(key, key.copy(profile = "profile-b"))
        assertNotEquals(key, key.copy(links = listOf(ForceLink(1, 2, 2f))))
        assertNotEquals(key.fingerprint, key.copy(spacing = 1.5f).fingerprint)
    }

    @Test
    fun leavingDuringMotionRestoresTheDisplayedFrameAndSettlesWithoutTouchingANode() {
        val nodes = listOf(ForceNode(1, "A"), ForceNode(2, "B"))
        val links = listOf(ForceLink(1, 2))
        val leaving = ForceSim(nodes, links)
        leaving.tick()
        assertTrue(leaving.active)
        val phase = 0.4f
        val key = ForceLayoutKey("profile-a", nodes, links, null, leaving.params, leaving.spacing)
        val snapshot = assertNotNull(SettledForcePositions.capture(leaving, phase)).encode(key)
        val reopened = ForceSim(nodes, links)
        assertNotNull(SettledForcePositions.decode(key, snapshot)).restore(reopened)
        assertTrue(reopened.active)
        assertEquals(leaving.alpha, reopened.alpha)
        assertEquals(nodes.indices.map { leaving.drawX(it, phase) }, reopened.x.toList())
        assertEquals(nodes.indices.map { leaving.drawY(it, phase) }, reopened.y.toList())
        val before = reopened.x.toList()
        reopened.settle(600)
        assertFalse(reopened.active)
        assertNotEquals(before, reopened.x.toList())
    }

    @Test
    fun savedGraphCoordinatesRoundTripAndRejectMalformedSnapshots() {
        val nodes = listOf(ForceNode(1, "A"), ForceNode(2, "B"))
        val links = listOf(ForceLink(1, 2))
        val sim = ForceSim(nodes, links)
        val key = ForceLayoutKey("profile-a", nodes, links, null, sim.params, sim.spacing)
        sim.x[0] = -12.456789f
        sim.y[1] = 0.00001234f
        val encoded = assertNotNull(SettledForcePositions.capture(sim, 1f)).encode(key)
        val resumed = ForceSim(nodes.reversed(), links)
        assertNotNull(SettledForcePositions.decode(key, encoded)).restore(resumed)
        assertEquals(sim.x[0].toRawBits(), resumed.x[1].toRawBits())
        assertEquals(sim.y[1].toRawBits(), resumed.y[0].toRawBits())
        assertNull(SettledForcePositions.decode(key, encoded.drop(1)))
        assertNull(SettledForcePositions.decode(key.copy(nodes = nodes.take(1)), encoded))
        val bytes = Base64.decode(encoded)
        val legacySnapshot = Base64.encode(bytes.copyOfRange(8, bytes.size))
        assertNotNull(SettledForcePositions.decode(key, legacySnapshot)).restore(resumed)
        assertTrue(resumed.active)
        assertEquals(sim.x[0].toRawBits(), resumed.x[1].toRawBits())
        bytes[0] = 127
        assertNull(SettledForcePositions.decode(key, Base64.encode(bytes)))
        sim.x[0] = Float.NaN
        assertNull(SettledForcePositions.capture(sim, 1f))
        assertEquals(64, key.fingerprint.length)
        assertEquals(key.fingerprint, key.copy(nodes = nodes.map { it.copy(name = "Renamed") }).fingerprint)
        assertNotEquals(key.fingerprint, key.copy(profile = "profile-b").fingerprint)
        assertNotEquals(key.fingerprint, key.copy(links = links.map { it.copy(weight = 2f) }).fingerprint)
        assertNotEquals(key.fingerprint, key.copy(params = key.params.copy(radius = 75f)).fingerprint)
        assertNotEquals(key.fingerprint, key.copy(params = key.params.copy(linkStrengthMultiplier = 1.5f)).fingerprint)
    }

    private fun dist(s: ForceSim, a: Long, b: Long): Float {
        val i = s.indexOf(a)
        val j = s.indexOf(b)
        val dx = s.x[i] - s.x[j]
        val dy = s.y[i] - s.y[j]
        return sqrt(dx * dx + dy * dy)
    }

    /** Linked people end up closer than unlinked ones, and the picture settles. */
    @Test
    fun linkedPeopleSettleCloser() {
        val nodes = (1L..8L).map { ForceNode(it, "P$it", group = if (it <= 4) 1 else 2) }
        val links = listOf(1L to 2L, 2L to 3L, 3L to 4L, 1L to 4L, 5L to 6L, 6L to 7L, 7L to 8L, 5L to 8L).map { ForceLink(it.first, it.second) }
        val s = ForceSim(nodes, links)
        s.settle(600)
        assertTrue(!s.active, "settles")
        assertTrue(dist(s, 1, 2) < dist(s, 1, 6), "linked ${dist(s, 1, 2)} vs other circle ${dist(s, 1, 6)}")
        for (i in 0 until s.n) assertTrue(s.x[i].isFinite() && s.y[i].isFinite())
    }

    /** A profile's person stays pinned in the middle; a held person follows the finger. */
    @Test
    fun pinnedAndHeldPeopleStayPut() {
        val nodes = (1L..5L).map { ForceNode(it, "P$it") }
        val links = (2L..5L).map { ForceLink(1L, it, it.toFloat()) }
        val s = ForceSim(nodes, links, pinnedId = 1L)
        s.settle()
        assertEquals(0f, s.x[s.indexOf(1L)])
        assertEquals(0f, s.y[s.indexOf(1L)])
        // The strongest link is the shortest.
        assertTrue(dist(s, 1, 5) < dist(s, 1, 2), "strong ${dist(s, 1, 5)} weak ${dist(s, 1, 2)}")
        val h = s.indexOf(3L)
        s.held = h; s.heldX = 200f; s.heldY = -150f; s.reheat()
        assertTrue(s.active)
        repeat(30) { s.tick() }
        assertEquals(200f, s.x[h]); assertEquals(-150f, s.y[h])
        s.held = -1
    }

    /** Links to people who aren't shown are left out instead of breaking the picture. */
    @Test
    fun unknownLinksAreIgnored() {
        val s = ForceSim(listOf(ForceNode(1, "A"), ForceNode(2, "B")), listOf(ForceLink(1, 2), ForceLink(1, 99), ForceLink(2, 2)))
        assertEquals(1, s.linkA.size)
    }

    /** The network's people are sized by how connected they are. */
    @Test
    fun networkSizesByStrength() {
        val net = GraphNetwork("on", listOf(GraphNetworkNode(GraphPerson(1, "A"), 3, 4.0), GraphNetworkNode(GraphPerson(2, "B"), 3, 1.0)),
            listOf(GraphNetworkLink(1, 2, 2.0)), 2)
        val (nodes, links) = forceDataOf(net)
        assertEquals(1f, nodes[0].weight)
        assertEquals(0.25f, nodes[1].weight)
        assertEquals(3L, nodes[0].group)
        assertEquals(listOf(ForceLink(1, 2, 2f)), links)
    }
}
