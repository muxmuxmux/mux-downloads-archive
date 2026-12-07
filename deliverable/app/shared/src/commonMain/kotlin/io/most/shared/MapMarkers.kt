package io.most.shared

import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import kotlin.math.floor
import kotlin.math.pow
import kotlin.math.sqrt

/** Projected photo cells, independent of the faces drawn above them. */
internal data class MapPhotoItem(val anchor: Offset, val photo: GPhotosMapCell)

internal class MapPhotoGroup(val members: List<MapPhotoItem>) {
    val key = "photo:${members.first().photo.key}"
    val photos = members.map { it.photo }.sortedByDescending { it.taken }
    val count = photos.sumOf { it.count.coerceAtLeast(1) }
    val anchor = Offset(members.map { it.anchor.x }.average().toFloat(), members.map { it.anchor.y }.average().toFloat())
}

internal const val MaxAnimatedMarkers = 144
private const val MaxPhotoStacks = 144
private const val GroupDistanceDp = 8f
internal const val MapMarkerMarginDp = 112f

private fun markerCell(x: Int, y: Int): Long = (x.toLong() shl 32) or (y.toLong() and 0xffffffff)

/** Keeps nearby distinct anchors separate and consolidates exceptionally dense viewports. */
internal fun groupMapPhotos(items: List<MapPhotoItem>, width: Float, height: Float, density: Float,
    worldLeft: Double = 0.0, worldTop: Double = 0.0): List<MapPhotoGroup> {
    val distance = GroupDistanceDp * density
    val margin = MapMarkerMarginDp * density
    val seeds = mutableMapOf<Long, MutableList<MutableList<MapPhotoItem>>>()
    for (item in items) {
        val (x, y) = item.anchor
        if (x !in -margin..width + margin || y !in -margin..height + margin) continue
        val bx = floor((x + worldLeft) / distance).toInt()
        val by = floor((y + worldTop) / distance).toInt()
        var nearest: MutableList<MapPhotoItem>? = null
        var best = distance * distance
        for (dx in -1..1) for (dy in -1..1) {
            for (group in seeds[markerCell(bx + dx, by + dy)].orEmpty()) {
                val d = (item.anchor - group.first().anchor).getDistanceSquared()
                if (d < best) { nearest = group; best = d }
            }
        }
        if (nearest != null) nearest.add(item)
        else seeds.getOrPut(markerCell(bx, by)) { mutableListOf() }.add(mutableListOf(item))
    }
    val groups = seeds.values.flatten()
    if (groups.size <= MaxPhotoStacks) return groups.map(::MapPhotoGroup)

    // A world-aligned screen grid keeps groups from changing merely because the map was dragged.
    var bin = maxOf(2f * distance, sqrt((width + margin * 2f) * (height + margin * 2f) / MaxPhotoStacks))
    while (true) {
        val bins = groups.groupBy { group ->
            val (x, y) = group.first().anchor
            markerCell(floor((x + worldLeft) / bin).toInt(), floor((y + worldTop) / bin).toInt())
        }
        if (bins.size <= MaxPhotoStacks) return bins.values.map { MapPhotoGroup(it.flatten()) }
        bin *= 2f
    }
}

/** Keeps a photo stack reachable beside a nearby face without placing it in a people marker. */
internal fun photoSlots(groups: List<MapPhotoGroup>, people: List<PlacedMapPerson>, face: Float, thumb: Float,
    pins: List<Offset> = emptyList(), pinRadius: Float = 0f, frame: Size? = null,
): List<Offset> {
    val gap = face / 2f + thumb * 0.68f
    val pinGap = pinRadius + thumb * 0.68f
    val occupied = people.groupBy { markerCell(floor(it.slot.x / gap).toInt(), floor(it.slot.y / gap).toInt()) }
    fun inset(extent: Float) = minOf(thumb * 0.9f, extent / 2)
    fun inside(at: Offset) = frame == null || (at.x in inset(frame.width)..(frame.width - inset(frame.width)) &&
        at.y in inset(frame.height)..(frame.height - inset(frame.height)))
    fun free(at: Offset): Boolean {
        if (!inside(at)) return false
        if (pins.any { (it - at).getDistance() < pinGap }) return false
        val bx = floor(at.x / gap).toInt()
        val by = floor(at.y / gap).toInt()
        for (dx in -1..1) for (dy in -1..1) {
            if (occupied[markerCell(bx + dx, by + dy)].orEmpty().any { (it.slot - at).getDistance() < gap }) return false
        }
        return true
    }
    val rays = listOf(Offset(1f, 0f), Offset(0f, 1f), Offset(-1f, 0f), Offset(0f, -1f),
        Offset(0.71f, 0.71f), Offset(-0.71f, 0.71f), Offset(0.71f, -0.71f), Offset(-0.71f, -0.71f))
    return groups.map { group ->
        val anchor = group.anchor
        if (free(anchor)) anchor
        else if (frame == null) (1..4).asSequence().flatMap { ring -> rays.asSequence().map { anchor + it * (gap * ring) } }
            .firstOrNull(::free) ?: anchor
        else {
            val nearby = rays.map { anchor + it * maxOf(gap, pinGap) }
            nearby.firstOrNull(::free) ?: nearby.firstOrNull(::inside) ?: Offset(
                anchor.x.coerceIn(inset(frame.width), frame.width - inset(frame.width)),
                anchor.y.coerceIn(inset(frame.height), frame.height - inset(frame.height)),
            )
        }
    }
}

internal data class MapMarkerBody(val key: String, val rest: Offset, val radius: Float, val weight: Float = 1f,
    val anchor: Offset = rest)

/** One bounded solver follows the current targets, carrying each ID's offset and velocity. */
internal class MapMarkerMotion(density: Float) {
    private class Particle(var body: MapMarkerBody, var offset: Offset) {
        var velocity = Offset.Zero
        var force = Offset.Zero
        val position: Offset get() = body.rest + offset
    }

    private val maxOffset = 38f * density
    private val maxSpeed = 3f * density
    private val stillSpeed = 0.075f * density
    private val recent = LinkedHashMap<String, Particle>()
    private var targets: List<MapMarkerBody>? = null
    private var active = emptyList<Particle>()
    private var previousFrame: Long? = null
    private var settlingMs = 0f
    private var stillMs = 0f
    var running = false
        private set

    // Anchor motion follows the map immediately. Changes in a person's slot are eased locally.
    private fun carriedOffset(particle: Particle, body: MapMarkerBody): Offset =
        (particle.offset + (particle.body.rest - particle.body.anchor) - (body.rest - body.anchor)).limited(maxOffset)

    fun position(body: MapMarkerBody): Offset {
        val particle = recent[body.key]
        val offset = if (particle == null) initialOffset(body) else carriedOffset(particle, body)
        return body.rest + offset
    }

    fun retarget(bodies: List<MapMarkerBody>) {
        if (bodies === targets) return
        targets = bodies
        active = bodies.map { body ->
            val particle = recent.remove(body.key)?.also {
                it.offset = carriedOffset(it, body)
                it.body = body
            } ?: Particle(body, initialOffset(body))
            recent[body.key] = particle
            particle
        }
        while (recent.size > MaxAnimatedMarkers * 3) recent.remove(recent.keys.first())
        running = active.isNotEmpty()
        settlingMs = 0f
        stillMs = 0f
        if (!running) previousFrame = null
    }

    fun advance(frameNanos: Long) {
        if (!running) return
        val elapsed = previousFrame?.let { ((frameNanos - it) / 1_000_000f).coerceAtLeast(0f) } ?: FrameMs
        previousFrame = frameNanos
        integrate(elapsed)
    }

    fun finish() { while (running) integrate(FrameMs) }

    private fun initialOffset(body: MapMarkerBody): Offset = ((body.anchor - body.rest) * 0.22f).limited(maxOffset)

    private fun integrate(elapsed: Float) {
        val dt = (elapsed / FrameMs).coerceIn(0.2f, 1.5f)
        val damping = 0.76f.pow(dt)
        val cell = maxOf(1f, 2f * active.maxOf { it.body.radius })
        fun bin(v: Float): Int = floor(v / cell).toInt()
        val grid = HashMap<Long, MutableList<Int>>(active.size)
        for ((i, particle) in active.withIndex()) {
            val p = particle.position
            grid.getOrPut(markerCell(bin(p.x), bin(p.y))) { ArrayList(3) }.add(i)
            val geoPull = (particle.body.anchor - p).limited(maxOffset)
            particle.force = particle.offset * -0.052f + geoPull * 0.011f
        }
        for ((i, a) in active.withIndex()) {
            val p = a.position
            val x = bin(p.x)
            val y = bin(p.y)
            for (dx in -1..1) for (dy in -1..1) for (j in grid[markerCell(x + dx, y + dy)].orEmpty()) {
                if (j <= i) continue
                val b = active[j]
                val delta = p - b.position
                val gap = (a.body.radius + b.body.radius) * 0.92f
                val distanceSq = delta.getDistanceSquared()
                if (distanceSq >= gap * gap) continue
                val distance = sqrt(distanceSq)
                val direction = if (distance > 0.01f) delta / distance
                    else if ((i + j) % 2 == 0) Offset(1f, 0f) else Offset(0f, 1f)
                val repel = direction * ((gap - distance) * 0.09f)
                a.force += repel / a.body.weight
                b.force -= repel / b.body.weight
            }
        }
        var moving = false
        for (particle in active) {
            val before = particle.offset
            val speed = ((particle.velocity + particle.force * dt) * damping).limited(maxSpeed)
            particle.offset = (before + speed * dt).limited(maxOffset)
            particle.velocity = (particle.offset - before) / dt
            if (particle.velocity.getDistanceSquared() > stillSpeed * stillSpeed) moving = true
        }
        settlingMs += elapsed
        stillMs = if (moving) 0f else stillMs + elapsed
        if (settlingMs >= MaxSettleMs || stillMs >= 50f) {
            previousFrame = null
            for (particle in active) particle.velocity = Offset.Zero
            running = false
        }
    }

    private fun Offset.limited(max: Float): Offset =
        if (getDistanceSquared() <= max * max) this else this * (max / getDistance())

    private companion object {
        const val FrameMs = 1000f / 60f
        const val MaxSettleMs = 720f
    }
}

/** Three distinct local previews, newest cells first. Old cores provide one cover per cell. */
internal fun mapPhotoPreviews(photos: List<GPhotosMapCell>): List<String> = photos.asSequence()
    .flatMap { cell -> (cell.previews.ifEmpty { listOf(cell.uri) }).asSequence() }
    .filter { it.isNotBlank() }.distinct().take(3).toList()
