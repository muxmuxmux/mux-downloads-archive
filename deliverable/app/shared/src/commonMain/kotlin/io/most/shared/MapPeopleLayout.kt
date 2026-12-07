package io.most.shared

import androidx.compose.ui.geometry.Offset
import kotlin.math.abs
import kotlin.math.ceil
import kotlin.math.floor
import kotlin.math.pow
import kotlin.math.sqrt

internal const val ExactAddressZoom = 11

/** Refreshes packing through the pinch in half-zoom steps. */
internal fun mapPackingZoom(zoom: Double): Double = floor(zoom.coerceIn(WorldMinZoom.toDouble(), MaxZoom.toDouble()) * 2.0) / 2.0

/** Smoothly changes the face diameter without shrinking it indefinitely with map scale. */
internal fun mapPersonDp(zoom: Double): Float {
    val t = ((zoom - WorldMinZoom) / (MaxZoom - WorldMinZoom)).coerceIn(0.0, 1.0)
    val standard = 14.0 + 16.0 * t * t * (3.0 - 2.0 * t)
    val regional = ((zoom - 2.0) / 2.0).coerceIn(0.0, 1.0)
    return (9.0 + (standard - 9.0) * regional * regional * (3.0 - 2.0 * regional)).toFloat()
}

internal data class PlacedMapPerson(val person: GraphMapPerson, val anchor: Offset, val slot: Offset, val exact: Boolean)

/** Packed screen offsets, indexed by longitude. Every person retains their own geographic anchor. */
internal class MapPeopleLayout(people: Collection<GraphMapPerson>, exact: Boolean, zoom: Double, tilePx: Double, density: Float) {
    private data class Anchor(val person: GraphMapPerson, val x: Double, val y: Double, val exact: Boolean)
    private data class Placement(val anchor: Anchor, val offset: Offset)
    private val face = mapPersonDp(zoom) * density
    private val positions: List<Placement>
    private val maxOffsetX: Float

    init {
        val world = tilePx * 2.0.pow(zoom)
        val anchors = people.sortedBy { it.id }.map { person ->
            val pin = exact && person.exact
            val lat = if (pin) person.exactLat else person.lat
            val lon = if (pin) person.exactLon else person.lon
            Anchor(person, MapProjection.worldX(lon).mod(1.0), MapProjection.worldY(lat), pin)
        }
        val spacing = face * 0.96
        val tail = 7f * density
        fun lifted(anchor: Anchor): Double = anchor.y * world - if (anchor.exact) face / 2 + tail else 0f
        val preferred = anchors.map { Slot(floor(it.x * world / spacing).toInt(), floor(lifted(it) / spacing).toInt()) }
        val grid = FreeMarkerSlots()
        val assigned = arrayOfNulls<Slot>(anchors.size)
        for ((i, slot) in preferred.withIndex()) if (grid.claim(slot)) assigned[i] = slot
        val rows = ceil(sqrt(anchors.size.toDouble())).toInt().coerceIn(2, 24)
        for (i in assigned.indices) if (assigned[i] == null) {
            val slot = grid.nearest(preferred[i], rows)
            grid.claim(slot)
            assigned[i] = slot
        }
        positions = anchors.mapIndexed { i, anchor ->
            val slot = checkNotNull(assigned[i])
            val offset = if (slot == preferred[i] && !grid.hasNeighbours(slot)) {
                Offset(0f, if (anchor.exact) -face / 2 - tail else 0f)
            } else {
                Offset(((slot.x + 0.5) * spacing - anchor.x * world).toFloat(),
                    ((slot.y + 0.5) * spacing - anchor.y * world).toFloat())
            }
            Placement(anchor, offset)
        }.sortedBy { it.anchor.x }
        maxOffsetX = positions.maxOfOrNull { abs(it.offset.x) } ?: 0f
    }

    /** Culls relative to the placed marker, including faces displaced in from outside the view. */
    fun visible(projection: MapProjection, faceNow: Float, margin: Float): List<PlacedMapPerson> {
        val ratio = faceNow / face
        val xMargin = (maxOffsetX * ratio + margin) / projection.world
        val low = projection.left / projection.world - xMargin
        val high = (projection.left + projection.width) / projection.world + xMargin
        return buildList {
            fun include(from: Double, to: Double) {
                val start = positions.binarySearch { if (it.anchor.x < from) -1 else 1 }.inv()
                for (i in start until positions.size) {
                    val item = positions[i]
                    if (item.anchor.x > to) break
                    val anchor = projection.projectWorld(item.anchor.x, item.anchor.y)
                    val slot = anchor + item.offset * ratio
                    if (slot.x < -margin || slot.x > projection.width + margin ||
                        slot.y < -margin || slot.y > projection.height + margin) continue
                    add(PlacedMapPerson(item.anchor.person, anchor, slot, item.anchor.exact))
                }
            }
            if (high - low >= 1.0) include(0.0, 1.0)
            else {
                val from = low.mod(1.0)
                val to = high.mod(1.0)
                if (from <= to) include(from, to)
                else { include(from, 1.0); include(0.0, to) }
            }
        }
    }
}

private data class Slot(val x: Int, val y: Int)

/** Finds free cells without rescanning occupied runs in large same-place crowds. */
private class FreeMarkerSlots {
    private val right = HashMap<Slot, Int>()
    private val left = HashMap<Slot, Int>()

    fun claim(slot: Slot): Boolean {
        if (slot in right) return false
        right[slot] = free(slot.x + 1, slot.y, right)
        left[slot] = free(slot.x - 1, slot.y, left)
        return true
    }

    fun hasNeighbours(slot: Slot): Boolean {
        for (dy in -1..1) for (dx in -1..1) {
            if ((dx != 0 || dy != 0) && Slot(slot.x + dx, slot.y + dy) in right) return true
        }
        return false
    }

    fun nearest(home: Slot, rows: Int): Slot {
        var best = Slot(free(home.x, home.y, right), home.y)
        var bestDistance = distance(home, best)
        for (dy in 0..rows) {
            if (dy.toLong() * dy > bestDistance) break
            for (y in if (dy == 0) listOf(home.y) else listOf(home.y + dy, home.y - dy)) {
                val a = Slot(free(home.x, y, right), y)
                val b = Slot(free(home.x, y, left), y)
                val candidate = if (distance(home, a) <= distance(home, b)) a else b
                val d = distance(home, candidate)
                if (d < bestDistance) { best = candidate; bestDistance = d }
            }
        }
        return best
    }

    private fun distance(a: Slot, b: Slot): Long {
        val dx = (a.x - b.x).toLong()
        val dy = (a.y - b.y).toLong()
        return dx * dx + dy * dy
    }

    private fun free(x: Int, y: Int, links: MutableMap<Slot, Int>): Int {
        var end = x
        while (true) end = links[Slot(end, y)] ?: break
        var at = x
        while (at != end) {
            val slot = Slot(at, y)
            val next = links.getValue(slot)
            links[slot] = end
            at = next
        }
        return end
    }
}

/** Hit tests the displayed positions, so taps follow the faces through animation. */
internal fun hitMapPerson(people: List<PlacedMapPerson>, tap: Offset, radius: Float, radiusScale: (GraphMapPerson) -> Float = { 1f },
    centre: (Int) -> Offset): GraphMapPerson? {
    var picked: GraphMapPerson? = null
    var best = Float.POSITIVE_INFINITY
    for (i in people.indices.reversed()) {
        val distance = (centre(i) - tap).getDistanceSquared()
        val r = radius * radiusScale(people[i].person)
        if (distance >= best || distance >= r * r) continue
        best = distance
        picked = people[i].person
    }
    return picked
}
