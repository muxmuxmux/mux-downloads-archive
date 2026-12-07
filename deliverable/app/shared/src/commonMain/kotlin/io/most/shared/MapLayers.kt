package io.most.shared

import kotlin.math.ceil
import kotlin.math.floor
import kotlin.math.pow

// The Map's layers (graph.md "Layers"): query visible cells and place photos under people.

/** The Map's layers, bottom to top. People are the subject, so they are always above photos. */
enum class MapLayer { Tiles, Photos, People, Live }

/**
 * Whether the Photos layer shows: the Map screen's own choice when it has one (a tap on the Photos
 * toggle, or opened with Photos on from a profile's places), else the remembered one. People and
 * live locations have no switch: they always show.
 */
fun mapPhotosOn(screenChoice: Boolean?, remembered: Boolean): Boolean = screenChoice ?: remembered

/** The core's grid cell in degrees at a zoom: a quarter tile, never finer than 0.01° (gphotos.MapCellDeg). */
fun mapCellDeg(zoom: Int): Double = maxOf(360.0 / 2.0.pow(zoom.coerceAtLeast(0)) / 4, 0.01)

/** The named person's or everyone's all-time photo cells in the current viewport. */
data class PhotoCellQuery(val personId: Long, val zoom: Int, val south: Double, val west: Double,
    val north: Double, val east: Double)

/**
 * The cells to ask for at [camera]: the screen ([width] by [height] pixels, [tilePx] a tile) plus
 * half a screen on every side, snapped outward to the zoom's cell grid so small pans reuse the
 * same request.
 */
fun photoCellQuery(camera: GeoCamera, tilePx: Double, width: Double, height: Double, personId: Long): PhotoCellQuery {
    val proj = MapProjection(camera, tilePx, width, height)
    val zoom = camera.capped().level
    val size = mapCellDeg(zoom)
    val x0 = (proj.left - width / 2) / proj.world
    val x1 = (proj.left + width * 1.5) / proj.world
    val y0 = ((proj.top - height / 2) / proj.world).coerceIn(0.0, 1.0)
    val y1 = ((proj.top + height * 1.5) / proj.world).coerceIn(0.0, 1.0)
    var west = x0 * 360 - 180
    var east = x1 * 360 - 180
    if (east - west >= 360) { west = -180.0; east = 180.0 }
    else {
        west = floor((west + 180) / size) * size - 180
        east = ceil((east + 180) / size) * size - 180
    }
    val north = minOf(85.06, ceil((MapProjection.latOf(y0) + 90) / size) * size - 90)
    val south = maxOf(-85.06, floor((MapProjection.latOf(y1) + 90) / size) * size - 90)
    return PhotoCellQuery(personId, zoom, south, west, north, east)
}

/** The order the Map draws its layers in. */
val MapLayerOrder: List<MapLayer> = listOf(MapLayer.Tiles, MapLayer.Photos, MapLayer.People, MapLayer.Live)

/** Thumbnails stay smaller than the people markers at every zoom. */
fun photoThumbDp(zoom: Double): Float = mapPersonDp(zoom) * 0.75f

fun photoAlpha(zoom: Double): Float {
    val t = ((zoom - 8.0) / 4.0).coerceIn(0.0, 1.0)
    return (0.72 + 0.18 * t).toFloat()
}
