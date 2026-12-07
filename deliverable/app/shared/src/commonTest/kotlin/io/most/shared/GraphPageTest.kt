package io.most.shared

import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.Size
import kotlinx.serialization.json.Json
import kotlin.math.abs
import kotlin.math.sqrt
import kotlin.random.Random
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue
import kotlin.time.TimeSource

/** The Graph page (graph.md "Graph page"): Barnes–Hut, filters, selection and share branding. Data is made up. */
class GraphPageTest {
    @Test
    fun circleSelectionRequiresTheSameMembersEvenWhenTheIdMatches() {
        val alice = GraphNetworkNode(GraphPerson(id = 1), circle = 1)
        val bob = GraphNetworkNode(GraphPerson(id = 2), circle = 1)
        val carol = GraphNetworkNode(GraphPerson(id = 3), circle = 3)
        val before = GraphNetwork(nodes = listOf(alice, bob, carol))
        assertTrue(sameGraphCircle(before, before.copy(nodes = listOf(bob, alice)), 1))
        assertFalse(sameGraphCircle(before, before.copy(nodes = listOf(alice, bob.copy(circle = 2), carol)), 1))
        assertFalse(sameGraphCircle(before, before.copy(nodes = listOf(alice, bob, carol.copy(circle = 1))), 1))
        assertFalse(sameGraphCircle(before, before, 99))
    }

    @Test
    fun steamFilterIncludesConfirmedFriendsWithoutChatLinks() {
        val friend = GraphNetworkNode(GraphPerson(id = 1), networks = listOf("steam"), steamFriend = true)
        val other = GraphNetworkNode(GraphPerson(id = 2), networks = listOf("steam"))
        val graph = GraphNetwork(nodes = listOf(friend, other))
        assertEquals(listOf(friend), applyNetworkFilters(graph, NetworkFilters(network = "steam", minStrength = null)).nodes)
        assertTrue(applyNetworkFilters(graph, NetworkFilters(minStrength = null)).nodes.isEmpty())
        assertTrue(applyNetworkFilters(graph, NetworkFilters(network = "steam", minStrength = 2)).nodes.isEmpty())
        assertEquals(listOf(friend, other), applyNetworkFilters(graph, NetworkFilters(network = "steam", minStrength = 0)).nodes)
    }

    @Test
    fun accountShortcutsCountDistinctPeopleAndRankLargestFirst() {
        val net = GraphNetwork(
            accounts = listOf(
                GraphNetworkAccount("work", "telegram", "Telegram Work"),
                GraphNetworkAccount("personal", "telegram", "Telegram Personal"),
                GraphNetworkAccount("offline", "telegram", "Telegram Offline"),
                GraphNetworkAccount("archive", "linkedin", "Archive"),
            ),
            nodes = listOf(
                GraphNetworkNode(GraphPerson(id = 1), accountIds = listOf("personal", "personal")),
                GraphNetworkNode(GraphPerson(id = 2), accountIds = listOf("personal", "work", "archive")),
                GraphNetworkNode(GraphPerson(id = 3), accountIds = listOf("personal")),
            ),
        )
        val choices = graphAccountChoices(net)
        assertEquals(listOf("personal" to 3, "archive" to 1, "work" to 1), choices.map { it.id to it.count })
        assertEquals(listOf("T1", "", "T2"), choices.map { it.badge })
    }

    @Test
    fun accountShortcutsKeepExactMembershipAlongsidePanelFilters() {
        val first = GraphNetworkNode(GraphPerson(id = 1), networks = listOf("telegram"), accountIds = listOf("a"))
        val second = GraphNetworkNode(GraphPerson(id = 2), networks = listOf("telegram"), accountIds = listOf("b"))
        val fourth = GraphNetworkNode(GraphPerson(id = 4), networks = listOf("telegram"), accountIds = listOf("a", "b"),
            city = "Ottawa")
        val net = GraphNetwork(nodes = listOf(first, second, fourth), links = listOf(
            GraphNetworkLink(1, 2, 2.0), GraphNetworkLink(2, 4, 1.0),
        ))
        val filters = NetworkFilters(network = "telegram", account = "b")
        val shown = applyNetworkFilters(net, filters)
        assertTrue(filters.narrowing)
        assertEquals(listOf(second, fourth), shown.nodes)
        assertEquals(listOf(GraphNetworkLink(2, 4, 1.0)), shown.links)
        assertTrue(applyNetworkFilters(net, filters.copy(place = "city:Ottawa")).nodes.isEmpty())
        assertEquals(listOf(fourth), applyNetworkFilters(net, filters.copy(place = "city:Ottawa", minStrength = 0)).nodes)
        assertEquals(net.nodes, applyNetworkFilters(net, filters.copy(account = exclusiveChoice("b", "b"))).nodes)
        assertEquals("b", Json.decodeFromString<NetworkFilters>(Json.encodeToString(filters)).account)
        assertEquals(net.nodes, applyNetworkFilters(net, NetworkFilters()).nodes)
    }

    private fun points(n: Int, seed: Int = 7): Pair<FloatArray, FloatArray> {
        val r = Random(seed)
        // Clumps, like circles, plus some loners.
        val x = FloatArray(n); val y = FloatArray(n)
        for (i in 0 until n) {
            val c = i % 9
            x[i] = (c % 3) * 400f + r.nextFloat() * 160f - 80f
            y[i] = (c / 3) * 400f + r.nextFloat() * 160f - 80f
        }
        return x to y
    }

    /** The quadtree push matches the exact all-pairs push within a few percent of its size. */
    @Test
    fun barnesHutMatchesBruteForce() {
        for (n in listOf(2, 7, 150, 900)) {
            val (x, y) = points(n)
            val bx = FloatArray(n); val by = FloatArray(n); val ex = FloatArray(n); val ey = FloatArray(n)
            repulsionBrute(x, y, 900f, ex, ey)
            repulsion(x, y, 900f, 0.9f, bx, by)
            var errSum = 0.0; var magSum = 0.0
            for (i in 0 until n) {
                errSum += sqrt(((bx[i] - ex[i]) * (bx[i] - ex[i]) + (by[i] - ey[i]) * (by[i] - ey[i])).toDouble())
                magSum += sqrt((ex[i] * ex[i] + ey[i] * ey[i]).toDouble())
            }
            assertTrue(errSum <= 0.08 * magSum + 1e-3, "n=$n: error $errSum vs size $magSum")
            // Theta 0 opens every cell: exact.
            repulsion(x, y, 900f, 0f, bx, by)
            for (i in 0 until n) assertTrue(abs(bx[i] - ex[i]) < 1e-2f && abs(by[i] - ey[i]) < 1e-2f, "exact at $i")
        }
    }

    /** People at one point still push apart (no division by zero, nothing NaN). */
    @Test
    fun coincidentPeople() {
        val x = FloatArray(5) { 10f }; val y = FloatArray(5) { 10f }
        val fx = FloatArray(5); val fy = FloatArray(5)
        repulsion(x, y, 900f, 0.9f, fx, fy)
        for (i in 0 until 5) assertTrue(fx[i].isFinite() && fy[i].isFinite())
    }

    /** Groups' centres and mean spread, for the settle tests. */
    private fun groupSpread(s: ForceSim, nodes: List<ForceNode>): Pair<Float, Float> {
        val groups = nodes.groupBy { it.group }
        val centres = groups.mapValues { (_, ns) ->
            val ids = ns.map { s.indexOf(it.id) }
            ids.map { s.x[it] }.average().toFloat() to ids.map { s.y[it] }.average().toFloat()
        }
        var within = 0f; var count = 0
        for ((g, ns) in groups) for (node in ns) {
            val i = s.indexOf(node.id); val (cx, cy) = centres.getValue(g)
            within += sqrt((s.x[i] - cx) * (s.x[i] - cx) + (s.y[i] - cy) * (s.y[i] - cy)); count++
        }
        var apart = 0f; var pairs = 0
        val cs = centres.values.toList()
        for (i in cs.indices) for (j in i + 1 until cs.size) {
            apart += sqrt((cs[i].first - cs[j].first) * (cs[i].first - cs[j].first) + (cs[i].second - cs[j].second) * (cs[i].second - cs[j].second)); pairs++
        }
        return within / count to apart / pairs
    }

    /**
     * The picture starts as a random tangle (circles mixed), untangles into its circles over several
     * seconds' worth of steps, and then stops (graph.md "Graph page").
     */
    @Test
    fun settlesFromATangle() {
        val r = Random(5)
        val nodes = (1L..90L).map { ForceNode(it, "P$it", group = it % 3) }
        val links = ArrayList<ForceLink>()
        for (g in 0L..2L) {
            val ms = nodes.filter { it.group == g }
            repeat(120) { links.add(ForceLink(ms[r.nextInt(ms.size)].id, ms[r.nextInt(ms.size)].id, 1f + r.nextFloat())) }
        }
        repeat(6) { links.add(ForceLink(nodes[r.nextInt(90)].id, nodes[r.nextInt(90)].id, 0.2f)) }
        val s = ForceSim(nodes, links)
        val (within0, apart0) = groupSpread(s, nodes)
        assertTrue(apart0 < within0, "starts mixed: circles' centres $apart0 apart, people $within0 from them")
        // The same people start the same way.
        val again = ForceSim(nodes, links)
        assertEquals(s.x.toList(), again.x.toList())
        // No hidden warm-up for a page this size.
        assertEquals(0, ForceSim.warmUpTicks(90))
        assertTrue(ForceSim.warmUpTicks(3000) in 1..30)
        var ticks = 0
        while (s.active && ticks < 5000) { s.tick(); ticks++ }
        assertTrue(!s.active, "stops")
        // Visible for several seconds at 60 fps, and stops within about ten.
        assertTrue(ticks >= 300, "settles over $ticks steps")
        assertTrue(ticks <= ForceSim.SettleTicks + 1 && ForceSim.SettleTicks <= 600, "settles in $ticks steps (${ForceSim.SettleTicks})")
        // Shown a step every 2.5 frames, the first untangle lasts about 20 seconds at 60 fps.
        assertTrue(ForceSim.SettleSeconds in 15f..25f, "untangle lasts ${ForceSim.SettleSeconds} s")
        assertTrue(ForceSim.FramesPerTick > 1f)
        // Drawing between steps goes from where people were to where they are.
        assertEquals(s.px[0], s.drawX(0, 0f)); assertEquals(s.x[0], s.drawX(0, 1f))
        val (within, apart) = groupSpread(s, nodes)
        assertTrue(apart > 1.5f * within, "circles apart: centres $apart apart, people $within from them")
        for (i in 0 until s.n) assertTrue(s.x[i].isFinite() && s.y[i].isFinite())
        // Reduced motion: settle at once reaches the same stop.
        val instant = ForceSim(nodes, links)
        instant.settle()
        assertTrue(!instant.active)
    }

    /** A step for 2,000 people stays well under a frame budget's worth of work. */
    @Test
    fun tickAtTwoThousand() {
        val r = Random(3)
        val nodes = (1L..2000L).map { ForceNode(it, "P$it", group = it % 12) }
        val links = (1..6000).map { ForceLink(r.nextLong(1, 2001), r.nextLong(1, 2001), r.nextFloat() + 0.1f) }
        val s = ForceSim(nodes, links)
        repeat(3) { s.tick() } // warm the JIT
        val start = TimeSource.Monotonic.markNow()
        repeat(10) { s.tick() }
        val perTick = start.elapsedNow().inWholeMilliseconds / 10.0
        println("ForceSim tick at 2000 people: $perTick ms")
        assertTrue(perTick < 250.0, "tick $perTick ms")
        for (i in 0 until s.n) assertTrue(s.x[i].isFinite() && s.y[i].isFinite())
    }

    private val net = GraphNetwork("on",
        nodes = listOf(
            GraphNetworkNode(GraphPerson(1, "Alice"), circle = 1, strength = 5.0, networks = listOf("whatsapp"), tier = "engaged",
                starred = true, city = "Ottawa", country = "CA", profiles = listOf("work")),
            GraphNetworkNode(GraphPerson(2, "Bob"), circle = 1, strength = 3.0, networks = listOf("telegram", "whatsapp"), tier = "engaged"),
            GraphNetworkNode(GraphPerson(3, "Carol"), circle = 2, strength = 2.0, networks = listOf("email"), tier = "card", city = "Ottawa", country = "CA"),
            GraphNetworkNode(GraphPerson(4, "Dave"), circle = 2, strength = 1.0, networks = listOf("telegram"), tier = "engaged", cadenceDays = 30,
                profiles = listOf("work")),
        ),
        links = listOf(GraphNetworkLink(1, 2, 2.0), GraphNetworkLink(2, 3, 0.5), GraphNetworkLink(3, 4, 1.5)),
        total = 4,
        circles = listOf(GraphNetworkCircle(1, "Book club", 2), GraphNetworkCircle(2, "Work", 2)))

    private fun ids(n: GraphNetwork) = n.nodes.map { it.person.id }.toSet()

    @Test
    fun filters() {
        // The default includes every positive link, including the one below 1.
        val all = applyNetworkFilters(net, NetworkFilters())
        assertEquals(setOf(1L, 2L, 3L, 4L), ids(all))
        assertEquals(3, all.links.size)
        assertEquals(setOf(2L, 4L), ids(applyNetworkFilters(net, NetworkFilters(network = "telegram", minStrength = 0))))
        assertEquals(setOf(3L, 4L), ids(applyNetworkFilters(net, NetworkFilters(circle = 2L))))
        assertEquals(setOf(1L, 4L), ids(applyNetworkFilters(net, NetworkFilters(profile = "work", minStrength = 0))))
        assertEquals(setOf(1L, 3L), ids(applyNetworkFilters(net, NetworkFilters(place = "city:Ottawa", minStrength = 0))))
        assertEquals(setOf(1L, 2L), ids(applyNetworkFilters(net, NetworkFilters(maxPeople = 2))))
        // A minimum strength drops weaker links, and people left with none.
        assertEquals(setOf(1L, 2L), ids(applyNetworkFilters(net, NetworkFilters(minStrength = 2))))
        // Links only between people still shown.
        assertTrue(applyNetworkFilters(net, NetworkFilters(profile = "work", minStrength = 0)).links.isEmpty())
        assertTrue(!NetworkFilters().narrowing)
        assertTrue(NetworkFilters(minStrength = 0).narrowing)
        assertTrue(NetworkFilters(network = "email").narrowing)
        // Chips carry their counts, the largest first.
        val choices = filterChoices(net)
        assertEquals(listOf("telegram" to 2, "whatsapp" to 2, "email" to 1), choices.networks)
        assertEquals("country:CA" to "CA 2", choices.places.first())
        assertTrue(choices.places.any { it == "city:Ottawa" to "Ottawa 2" })
    }

    /** Within a chip group one choice at most: picking another replaces it, picking it again clears it (everyone). */
    @Test
    fun exclusiveChips() {
        var f = NetworkFilters()
        f = f.copy(network = exclusiveChoice(f.network, "gmail"))
        assertEquals("gmail", f.network)
        f = f.copy(network = exclusiveChoice(f.network, "discord"))
        assertEquals("discord", f.network, "Discord replaces Gmail")
        f = f.copy(network = exclusiveChoice(f.network, "discord"))
        assertEquals(null, f.network, "tapping the chosen chip again shows everyone")
        assertEquals(2L, exclusiveChoice<Long>(null, 2L))
        assertEquals(null, exclusiveChoice(2L, 2L))
        assertEquals(NetworkFilters(), f)
    }

    /** The cap defaults to 5,000 and the strength slider includes a step for every positive link. */
    @Test
    fun sliderCaps() {
        assertEquals(5000, NetworkFilters().maxPeople)
        assertEquals(null, NetworkFilters().minStrength)
        assertEquals(0, strengthStep(0))
        assertEquals(1, strengthStep(null))
        assertEquals(2, strengthStep(1))
        assertEquals(0, minStrengthAt(0))
        assertEquals(null, minStrengthAt(1))
        assertEquals(1, minStrengthAt(2))
        assertEquals(4, maxPeopleCap(4))
        assertEquals(1, maxPeopleCap(0))
        // The strongest link here is 2.0: the slider's top is 2, which still shows someone.
        assertEquals(2, minStrengthCap(net))
        assertTrue(applyNetworkFilters(net, NetworkFilters(minStrength = minStrengthCap(net))).nodes.isNotEmpty())
        assertEquals(0, minStrengthCap(net.copy(links = listOf(GraphNetworkLink(1, 2, 0.4)))))
        assertEquals(0, minStrengthCap(net.copy(links = emptyList())))
        // More than there are keeps everyone.
        assertEquals(4, applyNetworkFilters(net, NetworkFilters(maxPeople = 1000)).nodes.size)
    }

    /** Only the explicit lowest slider step shows people without links. */
    @Test
    fun zeroLinkPeople() {
        val withLone = net.copy(nodes = net.nodes + GraphNetworkNode(GraphPerson(9, "Erin"), circle = -1, strength = 0.0),
            circles = net.circles + GraphNetworkCircle(-1, "No links", 1))
        assertTrue(!NetworkFilters().wantsUnlinked)
        val unlinked = NetworkFilters(minStrength = 0)
        assertTrue(unlinked.wantsUnlinked)
        val zero = applyNetworkFilters(withLone, unlinked)
        assertEquals(setOf(1L, 2L, 3L, 4L, 9L), ids(zero))
        assertTrue(zero.links.none { it.a == 9L || it.b == 9L })
        assertEquals(3, zero.links.size, "every link, the weak one too")
        assertTrue(9L !in ids(applyNetworkFilters(withLone, NetworkFilters())))
        assertTrue(9L !in ids(applyNetworkFilters(withLone, NetworkFilters(minStrength = 1))))
        // In the picture, the unlinked person settles clear of everyone (no overlap).
        val (nodes, links) = forceDataOf(zero)
        val s = ForceSim(nodes, links)
        s.settle()
        val i = s.indexOf(9L)
        for (j in 0 until s.n) if (j != i) {
            val dx = s.x[i] - s.x[j]; val dy = s.y[i] - s.y[j]
            assertTrue(sqrt(dx * dx + dy * dy) >= s.radiusOf(i) + s.radiusOf(j) - 0.01f)
        }
    }

    @Test
    fun fractionsQualifyAndZeroWeightDoesNotCountAsALink() {
        val weak = net.copy(links = listOf(GraphNetworkLink(1, 2, 0.25), GraphNetworkLink(3, 4, 0.0)))
        val shown = applyNetworkFilters(weak, NetworkFilters(minStrength = null))
        assertEquals(setOf(1L, 2L), ids(shown))
        assertEquals(listOf(GraphNetworkLink(1, 2, 0.25)), shown.links)
        assertEquals(2, shown.total)
        assertTrue(applyNetworkFilters(weak, NetworkFilters(minStrength = 1)).nodes.isEmpty())
    }

    @Test
    fun peopleCountUsesTheCurrentFiltersBeforeTheCap() {
        val large = GraphNetwork(
            state = "on",
            nodes = (1L..5001).reversed().map { GraphNetworkNode(GraphPerson(it, "Person $it"), strength = 0.25) },
            links = (1L..5000).map { GraphNetworkLink(it, it + 1, 0.25) },
            total = 5001,
        )
        val limited = applyNetworkFilters(large, NetworkFilters())
        assertEquals(5001, limited.total)
        assertEquals((1L..5000).toList(), limited.nodes.map { it.person.id })
        assertEquals(4999, limited.links.size)
        assertEquals(5001, applyNetworkFilters(large, NetworkFilters(maxPeople = Int.MAX_VALUE)).nodes.size)

        val filtered = applyNetworkFilters(net, NetworkFilters(profile = "work", minStrength = 0, maxPeople = 1))
        assertEquals(2, filtered.total)
        assertEquals(setOf(1L), ids(filtered))
        assertTrue(filtered.links.isEmpty())
    }

    @Test
    fun savedExplicitFiltersKeepTheirMeaning() {
        val json = Json { ignoreUnknownKeys = true }
        val saved = json.decodeFromString<NetworkFilters>("""{"maxPeople":875,"minStrength":0,"spacing":1.5,"account":"work"}""")
        assertEquals(875, saved.maxPeople)
        assertTrue(saved.wantsUnlinked)
        assertEquals("work", saved.account)
        val default = json.decodeFromString(NetworkFilters.serializer(), "{}")
        assertEquals(NetworkFilters(), default)
        assertTrue(!default.wantsUnlinked)
        val linkedOnly = NetworkFilters(maxPeople = 875, minStrength = null)
        assertEquals(linkedOnly, json.decodeFromString(
            NetworkFilters.serializer(), json.encodeToString(NetworkFilters.serializer(), linkedOnly),
        ))
    }

    @Test
    fun searchAndSelection() {
        assertEquals(listOf("Bob"), searchNetwork(net.nodes, "bo").map { it.person.name })
        // Names that start with the query first, then the most connected.
        assertEquals(listOf("Alice", "Carol", "Dave"), searchNetwork(net.nodes, "a").map { it.person.name })
        assertTrue(searchNetwork(net.nodes, "  ").isEmpty())
        val links = forceDataOf(net).second
        assertEquals(setOf(2L, 1L, 3L), neighbourhood(links, 2))
        assertEquals(setOf(4L, 3L), neighbourhood(links, 4))
        assertTrue(neighbourhood(links, null).isEmpty())
        // Faces: 32 by default, up to 42 for the most connected, 48 when picked.
        assertEquals(32f, forceRadius(0f, false))
        assertEquals(42f, forceRadius(1f, false))
        assertEquals(48f, forceRadius(0f, true))
        // Names show from a lower zoom for the more connected, everyone's by a zoom of 0.8.
        assertTrue(nameScaleFor(1f) < nameScaleFor(0.5f) && nameScaleFor(0.5f) < nameScaleFor(0f))
        assertTrue(nameShown(1f, 0.5f) && !nameShown(0f, 0.5f))
        assertTrue(nameShown(0f, 0.8f) && nameShown(0.3f, 0.8f))
        assertTrue(!nameShown(1f, 0.4f))
    }

    /** Typing highlights exactly the matching people, accents ignored; nothing typed, nothing highlighted. */
    @Test
    fun searchHighlightsOnlyMatches() {
        val nodes = net.nodes + GraphNetworkNode(GraphPerson(5, "Žofia Šťastná"), circle = 2) + GraphNetworkNode(GraphPerson(6, "Bobby"), circle = 1)
        assertEquals(setOf(2L, 6L), searchHighlight(nodes, "bob"))
        assertEquals(setOf(5L), searchHighlight(nodes, "stastna"))
        assertEquals(setOf(5L), searchHighlight(nodes, " ŽOF"))
        // Matches only: Bob's neighbours (Alice, Carol) are not in it.
        assertTrue(1L !in searchHighlight(nodes, "bob")!! && 3L !in searchHighlight(nodes, "bob")!!)
        assertEquals(emptySet(), searchHighlight(nodes, "xyz"))
        assertEquals(null, searchHighlight(nodes, ""))
        assertEquals(null, searchHighlight(nodes, "   "))
        assertEquals("zofia stastna", foldName("Žofia Šťastná"))
    }

    @Test
    fun typoSearchRanksOnlyVisibleGraphPeople() {
        val visible = listOf(
            GraphNetworkNode(GraphPerson(7, "Alaxandra Moss"), strength = 9.0),
            GraphNetworkNode(GraphPerson(8, "Alexandra Moss Studio"), strength = 7.0),
            GraphNetworkNode(GraphPerson(9, "Alexandra Moss"), strength = 1.0),
        )
        assertEquals(listOf(9L, 8L, 7L), searchNetwork(visible, "alexandra moss").map { it.person.id })
        assertEquals(setOf(7L, 8L, 9L), searchHighlight(visible, "alexandra moss"))
        assertEquals(setOf(7L, 8L), searchHighlight(visible.take(2), "alexandra moss"))
        assertEquals(listOf(8L), searchNetwork(visible.take(2), "alexandra moss", limit = 1).map { it.person.id })
        assertEquals(setOf(8L), searchHighlight(listOf(visible[1]), "alexnadra"))
    }

    /** A chip row fades only at an edge its chips go past. */
    @Test
    fun chipRowFades() {
        assertEquals(ChipRowFade(start = false, end = false), chipRowFade(0, 0))
        assertEquals(ChipRowFade(start = false, end = true), chipRowFade(0, 300))
        assertEquals(ChipRowFade(start = true, end = true), chipRowFade(120, 300))
        assertEquals(ChipRowFade(start = true, end = false), chipRowFade(300, 300))
    }
    /** The filter panel: the Filters button toggles it, ✕ and Back close it; it sits at the bottom of a phone, at the side when wide. */
    @Test
    fun namesAtOverviewZoomUseTheKnownCircles() {
        val names = graphCircleNames(net.circles + listOf(
            GraphNetworkCircle(-1, "No links", 4), GraphNetworkCircle(3, "", 1),
        ))
        assertEquals(mapOf(1L to "Book club", 2L to "Work"), names)
        assertTrue(circleLabelsEnabled(hideNames = false, scale = 0.15f))
        assertFalse(circleLabelsEnabled(hideNames = true, scale = 0.15f))
        assertFalse(circleLabelsEnabled(hideNames = false, scale = 0.8f))
    }

    @Test
    fun circleLabelsStayVisibleAndSeparateAroundTheSameAnchor() {
        val viewport = Rect(0f, 0f, 240f, 160f)
        val anchor = Offset(120f, 80f)
        val labelSize = Size(100f, 24f)
        val first = assertNotNull(placeCircleLabel(anchor, labelSize, viewport, emptyList()))
        assertEquals(anchor, first.center)
        val second = assertNotNull(placeCircleLabel(anchor, labelSize, viewport, listOf(first)))
        assertFalse(first.overlaps(second))
        val atEdge = assertNotNull(placeCircleLabel(Offset(1f, 1f), labelSize, viewport, emptyList()))
        assertEquals(Offset.Zero, atEdge.topLeft)
        assertNull(placeCircleLabel(anchor, labelSize, viewport, listOf(viewport)))
    }

    @Test
    fun circleLabelHitsUsePaintOrderAndClearBetweenDraws() {
        val hits = CircleLabelHits()
        val first = Rect(10f, 10f, 50f, 40f)
        val second = Rect(30f, 20f, 70f, 50f)
        hits.add(1, first)
        hits.add(2, second)
        assertEquals(1L, hits.at(Offset(15f, 15f)))
        assertEquals(2L, hits.at(Offset(35f, 25f)))
        assertNull(hits.at(Offset(80f, 60f)))
        hits.clear()
        assertNull(hits.at(first.center))
    }

    @Test
    fun circleHighlightsOnlyShownMembersAndInternalLinksAndKeepsPersonHits() {
        val nodes = listOf(ForceNode(1, "Alice", group = 10), ForceNode(2, "Bob", group = 10),
            ForceNode(3, "Carol", group = 20), ForceNode(4, "You", group = 10, me = true))
        val people = shownCirclePeople(nodes, 10)
        assertEquals(listOf(nodes[0], nodes[1]), people)
        val members = people.map { it.id }.toSet()
        assertEquals(setOf(1L, 2L), members)
        assertTrue(circleLinkHighlighted(members, 1, 2))
        assertFalse(circleLinkHighlighted(members, 2, 3))
        assertFalse(circleLinkHighlighted(members, 3, 4))
        assertEquals(listOf(nodes[1]), shownCirclePeople(nodes.drop(1), 10))
        assertTrue(shownCirclePeople(nodes, null).isEmpty())

        val sim = ForceSim(nodes, emptyList())
        sim.x.indices.forEach { i -> sim.x[i] = i * 200f; sim.y[i] = 0f }
        assertEquals(1, sim.personHit(Offset(200f, 0f), 0.4f, selected = null))
        assertEquals(-1, sim.personHit(Offset(100f, 100f), 0.4f, selected = null))
    }

    @Test
    fun circleNameActionsRequireVerifiedSourceAndVisibleScope() {
        val older = Json.decodeFromString<GraphNetworkCircle>("""{"id":1,"name":"Book club"}""")
        assertFalse(older.canOpenNameGroup(emptySet()))
        assertNull(older.namePerson(net.nodes, emptySet()))
        val group = older.copy(nameSource = CircleNameSource("group", conversationId = 42),
            groupRoute = CircleGroupRoute(merged = true, profiles = listOf("work")))
        assertTrue(group.canOpenNameGroup(setOf("work")))
        assertFalse(group.canOpenNameGroup(setOf("work", "personal")))
        assertFalse(group.copy(groupRoute = null).canOpenNameGroup(emptySet()))

        val person = older.copy(nameSource = CircleNameSource("person", personId = 1))
        assertEquals(1L, person.namePerson(net.nodes, setOf("work"))?.id)
        assertNull(person.namePerson(net.nodes.drop(1), emptySet()))
        assertNull(person.namePerson(net.nodes, setOf("personal")))
        assertNull(person.copy(id = 2).namePerson(net.nodes, emptySet()))
    }

    @Test
    fun filterPanel() {
        val p = FilterPanelState()
        assertTrue(!p.open)
        p.toggle(); assertTrue(p.open)
        p.measured(FilterPanelPlace.Bottom(300f), 1080f, 640f)
        assertEquals(640f, p.insetBottomPx); assertEquals(0f, p.insetEndPx)
        p.toggle(); assertTrue(!p.open)
        assertEquals(0f, p.insetBottomPx, "a closed panel takes no space")
        p.toggle(); p.measured(FilterPanelPlace.Side(340f), 1020f, 1800f)
        assertEquals(1020f, p.insetEndPx); assertEquals(0f, p.insetBottomPx)
        p.close(); assertTrue(!p.open); assertEquals(0f, p.insetEndPx)
        // A closed panel ignores a late measurement.
        p.measured(FilterPanelPlace.Bottom(300f), 1080f, 640f)
        assertEquals(0f, p.insetBottomPx)
        assertEquals(FilterPanelPlace.Bottom(800f * 0.4f), filterPanelPlace(411f, 800f))
        assertEquals(FilterPanelPlace.Side(340f), filterPanelPlace(840f, 600f))
    }

    /** Fit all keeps everyone in the part the panel leaves free. */
    @Test
    fun fitAboveThePanel() {
        val nodes = (1L..30L).map { ForceNode(it, "P$it", group = it % 3) }
        val s = ForceSim(nodes, emptyList())
        val c = ForceGraphController()
        c.sim = s
        c.viewSize = androidx.compose.ui.geometry.Size(1000f, 2000f)
        c.insetBottom = 800f
        c.fitAll()
        for (i in 0 until s.n) {
            val sy = 1000f + c.pan.y + s.y[i] * c.scale
            val sx = 500f + c.pan.x + s.x[i] * c.scale
            assertTrue(sy in 0f..1200f, "person $i at y $sy, above the panel at 1200")
            assertTrue(sx in 0f..1000f)
        }
    }

    /** The Spacing value reaches the simulation: it is read by every step, wakes it, and spreads the picture. */
    @Test
    fun spacingReachesTheSimulation() {
        val r = Random(9)
        val nodes = (1L..40L).map { ForceNode(it, "P$it", group = it % 2) }
        val links = (1..80).map { ForceLink(r.nextLong(1, 41), r.nextLong(1, 41)) }
        fun extent(s: ForceSim): Float { val b = s.bounds(); return (b[2] - b[0]) + (b[3] - b[1]) }
        val s = ForceSim(nodes, links)
        s.settle()
        assertTrue(!s.active)
        val tight = extent(s)
        val maxSpacing = ForceOverrides().effectiveSpacing
        assertTrue(s.applySpacing(maxSpacing), "a new value applies")
        assertEquals(maxSpacing, s.spacing)
        assertTrue(s.active, "the picture wakes")
        assertTrue(!s.applySpacing(maxSpacing), "the same value changes nothing")
        s.settle()
        assertTrue(extent(s) > 1.3f * tight, "spread: ${extent(s)} vs $tight")
        s.applySpacing(ForceOverrides.MinSpacing); s.settle()
        assertTrue(extent(s) < tight, "tightened: ${extent(s)} vs $tight")
    }

    /** A filter change continues the picture: people who stay keep their places and it settles gently. */
    @Test
    fun filterChangeContinuesThePicture() {
        val nodes = (1L..20L).map { ForceNode(it, "P$it") }
        val links = (1L..19L).map { ForceLink(it, it + 1) }
        val a = ForceSim(nodes, links)
        a.settle()
        val b = ForceSim(nodes.drop(5), links.drop(5), from = a)
        assertTrue(b.warm)
        assertTrue(b.alpha <= ForceSim.WarmAlpha)
        val i = b.indexOf(10L); val j = a.indexOf(10L)
        assertEquals(a.x[j], b.x[i]); assertEquals(a.y[j], b.y[i])
        // Everyone is new: a fresh tangle.
        assertTrue(!ForceSim(listOf(ForceNode(99, "Z")), emptyList(), from = a).warm)
    }
}
