package io.most.shared

import kotlin.math.PI
import kotlin.math.atan
import kotlin.math.cos
import kotlin.math.floor
import kotlin.math.ln
import kotlin.math.pow
import kotlin.math.roundToInt
import kotlin.math.sinh
import kotlin.math.tan

/**
 * Where the Graph map looks: a centre and a continuous zoom (graph.md "Map": zoom is smooth, not in
 * whole steps). [level] is the whole level the people's grouping follows.
 */
data class GeoCamera(val lat: Double, val lng: Double, val zoom: Double) {
    constructor(lat: Double, lng: Double, zoom: Int) : this(lat, lng, zoom.toDouble())

    val level: Int get() = floor(zoom + 1e-9).toInt()
}

/**
 * The one Web Mercator projection the Graph map uses for its tiles, its people and its gestures
 * (graph.md "Map"), so they always agree. Everything is in Double screen pixels. The zoom is
 * continuous; tiles come from the nearest whole level and are drawn scaled to fit it.
 */
class MapProjection(camera: GeoCamera, val tilePx: Double, val width: Double, val height: Double, minZoom: Int = WorldMinZoom) {
    val zoom: Double = camera.zoom.coerceIn(minZoom.toDouble(), MaxZoom.toDouble())
    /** The whole level whose tiles are drawn: the nearest one, so tiles are never scaled past √2. */
    val tileZoom: Int = zoom.roundToInt().coerceIn(minZoom, MaxZoom)
    /** A tile's size on screen at this zoom. */
    val tileSize: Double = tilePx * 2.0.pow(zoom - tileZoom)
    val tiles: Int = 1 shl tileZoom
    val world: Double = 2.0.pow(zoom) * tilePx
    val left: Double = worldX(camera.lng) * world - width / 2
    val top: Double = worldY(camera.lat) * world - height / 2
    private val cameraLat = camera.lat
    private val cameraLng = camera.lng

    /** A point's screen position, in the copy of the world nearest the centre. */
    fun point(lat: Double, lng: Double): Pair<Double, Double> = screenPoint(worldX(lng), worldY(lat))

    internal fun projectWorld(x: Double, y: Double): androidx.compose.ui.geometry.Offset =
        screenPoint(x, y).let { (sx, sy) -> androidx.compose.ui.geometry.Offset(sx.toFloat(), sy.toFloat()) }

    private fun screenPoint(worldX: Double, worldY: Double): Pair<Double, Double> {
        var x = worldX * world - left
        val cx = width / 2
        while (x - cx > world / 2) x -= world
        while (cx - x > world / 2) x += world
        return x to (worldY * world - top)
    }

    /** A tile's top-left screen position, by its unwrapped column and row at [tileZoom]. */
    fun tileOrigin(tx: Int, ty: Int): Pair<Double, Double> = (tx * tileSize - left) to (ty * tileSize - top)

    /** The tiles on screen: (unwrapped column, row) and the server's (zoom, column, row). */
    fun visibleTiles(): List<Pair<Pair<Int, Int>, Triple<Int, Int, Int>>> = buildList {
        for (tx in floor(left / tileSize).toInt()..floor((left + width) / tileSize).toInt()) {
            for (ty in floor(top / tileSize).toInt()..floor((top + height) / tileSize).toInt()) {
                if (ty in 0 until tiles) add((tx to ty) to Triple(tileZoom, tx.mod(tiles), ty))
            }
        }
    }

    /** The camera after dragging the map by (dx, dy) screen pixels. */
    fun moved(dx: Double, dy: Double): GeoCamera {
        val x = (worldX(cameraLng) * world - dx) / world
        val y = ((worldY(cameraLat) * world - dy) / world).coerceIn(0.0, 1.0)
        return GeoCamera(latOf(y), lngOf(((x % 1.0) + 1.0) % 1.0), zoom)
    }

    /**
     * The camera after changing zoom by [dz] (any fraction) around the screen point (sx, sy), which
     * stays under the finger; the zoom stays within the map's range.
     */
    fun zoomedAround(sx: Double, sy: Double, dz: Double, minZoom: Int = WorldMinZoom): GeoCamera {
        val nz = (zoom + dz).coerceIn(minZoom.toDouble(), MaxZoom.toDouble())
        val fx = (left + sx) / world
        val fy = (top + sy) / world
        val nWorld = 2.0.pow(nz) * tilePx
        val cx = (fx * nWorld - sx + width / 2) / nWorld
        val cy = ((fy * nWorld - sy + height / 2) / nWorld).coerceIn(0.0, 1.0)
        return GeoCamera(latOf(cy), lngOf(((cx % 1.0) + 1.0) % 1.0), nz)
    }

    /** The camera after zooming in to the next whole level around a screen point (a double tap). */
    fun zoomedInAt(sx: Double, sy: Double): GeoCamera = zoomedAround(sx, sy, zoomStep(zoom, 1) - zoom)

    companion object {
        fun worldX(lng: Double) = (lng + 180.0) / 360.0
        fun worldY(lat: Double): Double {
            val r = lat.coerceIn(-85.05112878, 85.05112878) * PI / 180.0
            return (1.0 - ln(tan(r) + 1.0 / cos(r)) / PI) / 2.0
        }
        fun lngOf(x: Double) = x * 360.0 - 180.0
        fun latOf(y: Double) = atan(sinh(PI * (1 - 2 * y))) * 180.0 / PI
    }
}

/** A camera with its zoom kept in the map's range (every camera change goes through it). */
fun GeoCamera.capped(minZoom: Int = WorldMinZoom): GeoCamera = copy(zoom = zoom.coerceIn(minZoom.toDouble(), MaxZoom.toDouble()))

/** Center on the device fix at neighbourhood scale, keeping any closer map zoom. */
internal fun currentLocationCamera(lat: Double, lng: Double, zoom: Double): GeoCamera =
    GeoCamera(lat, lng, maxOf(16.0, zoom)).capped()

/**
 * The zoom one step in ([dir] > 0) or out from [zoom]: the next whole level that way, within the
 * map's range. From a whole level it is one level; from a fractional zoom (after a pinch or during
 * a glide) it is the next whole level, so a step always moves (graph.md "Floating controls").
 */
fun zoomStep(zoom: Double, dir: Int, minZoom: Int = WorldMinZoom): Double {
    val z = zoom.coerceIn(minZoom.toDouble(), MaxZoom.toDouble())
    val next = if (dir > 0) floor(z + 1e-3) + 1 else kotlin.math.ceil(z - 1e-3) - 1
    return next.coerceIn(minZoom.toDouble(), MaxZoom.toDouble())
}

/**
 * Where a Zoom in or Zoom out tap moves the map: one step from where the map is heading ([pending],
 * a glide still running) or else from where it is ([current]), so quick taps add up and a tap never
 * glides back to where the map already is.
 */
fun zoomTarget(current: GeoCamera, pending: GeoCamera?, dir: Int): GeoCamera {
    val base = pending ?: current
    return base.copy(zoom = zoomStep(base.zoom, dir))
}

/** The floating zoom buttons' states: + off at the closest zoom, − off at the widest. */
data class ZoomControls(val canZoomIn: Boolean, val canZoomOut: Boolean)

fun zoomControls(zoom: Double): ZoomControls =
    ZoomControls(canZoomIn = zoom < MaxZoom - 1e-6, canZoomOut = zoom > WorldMinZoom + 1e-6)

/**
 * The camera a fraction [t] (0..1, eased) of the way from [from] to [to]: zoom and position move
 * together in world space, so a move feels like one smooth glide (graph.md "Smooth zoom").
 */
fun cameraBetween(from: GeoCamera, to: GeoCamera, t: Double): GeoCamera {
    val e = if (t >= 1) 1.0 else if (t <= 0) 0.0 else t * t * (3 - 2 * t)
    var dx = MapProjection.worldX(to.lng) - MapProjection.worldX(from.lng)
    if (dx > 0.5) dx -= 1.0
    if (dx < -0.5) dx += 1.0
    val x = MapProjection.worldX(from.lng) + dx * e
    val y = MapProjection.worldY(from.lat) + (MapProjection.worldY(to.lat) - MapProjection.worldY(from.lat)) * e
    return GeoCamera(MapProjection.latOf(y), MapProjection.lngOf(((x % 1.0) + 1.0) % 1.0), from.zoom + (to.zoom - from.zoom) * e)
}

/**
 * A stand-in for a missing tile: the nearest loaded tile one to [maxUp] levels wider that covers it,
 * and the part of it to draw, as (key, srcX, srcY, srcSize) in fractions of the parent tile; or null.
 * Used while the right level loads (graph.md "Tiles fill in while loading").
 */
fun parentTileFor(z: Int, x: Int, y: Int, maxUp: Int, has: (String) -> Boolean): Pair<String, Triple<Double, Double, Double>>? {
    for (k in 1..maxUp) {
        val pz = z - k
        if (pz < 0) break
        val px = x shr k
        val py = y shr k
        val key = "$pz/$px/$py"
        if (has(key)) {
            val n = 1 shl k
            val frac = 1.0 / n
            return key to Triple((x - (px shl k)) * frac, (y - (py shl k)) * frac, frac)
        }
    }
    return null
}

/** The four tiles one level closer that cover (z, x, y), for drawing while zooming out. */
fun childTilesOf(z: Int, x: Int, y: Int): List<Triple<Int, Int, Int>> =
    listOf(0 to 0, 1 to 0, 0 to 1, 1 to 1).map { (dx, dy) -> Triple(z + 1, x * 2 + dx, y * 2 + dy) }
