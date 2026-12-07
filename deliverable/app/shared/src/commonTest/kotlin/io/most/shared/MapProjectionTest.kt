package io.most.shared

import kotlin.math.abs
import kotlin.math.floor
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The Graph map's tiles, people and gestures share one projection (graph.md "Map"). */
class MapProjectionTest {
    // Made-up points around the world, including near the date line and far north and south.
    private val points = listOf(48.15 to 17.10, 43.80 to -79.17, -33.87 to 151.21, 0.0 to 0.0, 64.1 to -21.9, -54.8 to -68.3,
        35.68 to 139.69, 10.0 to 179.99, 10.0 to -179.99)
    private val densities = listOf(1.0, 2.0, 2.625, 3.0, 3.5, 4.0)
    // Whole levels and fractions in between, since zoom is continuous.
    private val zooms = (WorldMinZoom..MaxZoom).flatMap { z -> listOf(z.toDouble(), z + 0.3, z + 0.5, z + 0.8) }
        .filter { it <= MaxZoom }

    private fun near(a: Double, b: Double, what: String) = assertTrue(abs(a - b) < 1e-5, "$what: $a vs $b")

    @Test
    fun currentLocationCentersOnTheFixAtNeighbourhoodZoomOrCloser() {
        val lat = 48.15
        val lng = 17.10
        assertEquals(GeoCamera(lat, lng, 16), currentLocationCamera(lat, lng, 4.0))
        assertEquals(GeoCamera(lat, lng, 16), currentLocationCamera(lat, lng, 10.0))
        assertEquals(GeoCamera(lat, lng, 17.5), currentLocationCamera(lat, lng, 17.5))
        assertEquals(GeoCamera(lat, lng, MaxZoom), currentLocationCamera(lat, lng, 22.0))
    }

    /** A person's marker sits exactly where the point is on its tile, at every zoom and density. */
    @Test
    fun markersLandOnTheirTile() {
        for (d in densities) for (zoom in zooms) for ((lat, lng) in points) {
            val tile = 256.0 * d
            val p = MapProjection(GeoCamera(lat + 0.0001, lng - 0.0001, zoom), tile, 1080.0, 1900.0)
            val (mx, my) = p.point(lat, lng)
            val wx = MapProjection.worldX(lng) * p.tiles
            val wy = MapProjection.worldY(lat) * p.tiles
            val tx = floor(wx).toInt()
            val ty = floor(wy).toInt()
            var (ox, oy) = p.tileOrigin(tx, ty)
            while (mx - ox > p.world / 2) ox += p.world
            while (ox - mx > p.world / 2) ox -= p.world
            near(mx, ox + (wx - tx) * p.tileSize, "x at zoom $zoom density $d ($lat,$lng)")
            near(my, oy + (wy - ty) * p.tileSize, "y at zoom $zoom density $d ($lat,$lng)")
        }
    }

    /** Tiles are never scaled by more than √2 either way, so they stay sharp. */
    @Test
    fun tilesComeFromTheNearestLevel() {
        for (zoom in zooms) {
            val p = MapProjection(GeoCamera(48.15, 17.10, zoom), 768.0, 1080.0, 1900.0)
            val scale = p.tileSize / 768.0
            assertTrue(scale in 0.70..1.42, "scale $scale at zoom $zoom")
        }
    }

    /** Dragging moves every point by exactly the drag, at every zoom including the highest. */
    @Test
    fun panStaysAligned() {
        for (zoom in zooms) {
            val p = MapProjection(GeoCamera(48.15, 17.10, zoom), 840.0, 1080.0, 1900.0)
            val (x0, y0) = p.point(48.1501, 17.1003)
            val q = MapProjection(p.moved(37.0, -21.0), 840.0, 1080.0, 1900.0)
            val (x1, y1) = q.point(48.1501, 17.1003)
            assertTrue(abs(x1 - x0 - 37.0) < 1e-3 && abs(y1 - y0 + 21.0) < 1e-3, "pan at zoom $zoom: ${x1 - x0}, ${y1 - y0}")
            assertEquals(zoom, q.zoom)
        }
    }

    /** Pinching keeps the point under the fingers still, by any fraction of a level. */
    @Test
    fun pinchZoomsAroundTheFingers() {
        val p = MapProjection(GeoCamera(48.15, 17.10, 9.4), 840.0, 1080.0, 1900.0)
        val (sx, sy) = 300.0 to 1200.0
        for (dz in listOf(0.05, 0.37, -0.6, 1.0)) {
            val before = p.zoomedAround(sx, sy, 0.0)
            val after = MapProjection(p.zoomedAround(sx, sy, dz), 840.0, 1080.0, 1900.0)
            // The world point that was under the fingers is still there.
            val lat = MapProjection.latOf((p.top + sy) / p.world)
            val lng = MapProjection.lngOf((p.left + sx) / p.world)
            val (x, y) = after.point(lat, lng)
            assertTrue(abs(x - sx) < 1e-3 && abs(y - sy) < 1e-3, "dz $dz moved the pinch point to $x,$y")
            assertEquals(9.4 + dz, after.zoom, 1e-9)
            assertEquals(9.4, before.zoom, 1e-9)
        }
    }

    /** A double tap zooms in on the tapped point; zoom never goes past the tile server's range. */
    @Test
    fun zoomIsCapped() {
        val p = MapProjection(GeoCamera(48.15, 17.10, MaxZoom - 0.5), 840.0, 1080.0, 1900.0)
        val (sx, sy) = p.point(48.151, 17.102)
        val q = MapProjection(p.zoomedInAt(sx, sy), 840.0, 1080.0, 1900.0)
        assertEquals(MaxZoom.toDouble(), q.zoom)
        assertEquals(MaxZoom.toDouble(), GeoCamera(0.0, 0.0, MaxZoom + 3).capped().zoom)
        assertEquals(WorldMinZoom.toDouble(), GeoCamera(0.0, 0.0, -2).capped().zoom)
        val over = MapProjection(GeoCamera(48.15, 17.10, MaxZoom + 1), 840.0, 1080.0, 1900.0)
        val at = MapProjection(GeoCamera(48.15, 17.10, MaxZoom), 840.0, 1080.0, 1900.0)
        assertEquals(at.point(48.1501, 17.1003), over.point(48.1501, 17.1003))
        assertEquals(at.moved(10.0, 10.0), over.moved(10.0, 10.0))
    }

    /** While a level loads, a wider tile stands in, cropped to the part that covers the missing one. */
    @Test
    fun parentTileStandsIn() {
        val loaded = setOf("8/140/90")
        // Level 10 tile (563, 362) lies in level 8 tile (140, 90), in its fourth column and third row.
        val hit = parentTileFor(10, 563, 362, 6) { it in loaded }
        assertNotNull(hit)
        assertEquals("8/140/90", hit.first)
        assertEquals(Triple(0.75, 0.5, 0.25), hit.second)
        assertNull(parentTileFor(10, 563, 362, 1) { it in loaded })
        assertEquals(listOf(Triple(9, 10, 20), Triple(9, 11, 20), Triple(9, 10, 21), Triple(9, 11, 21)), childTilesOf(8, 5, 10))
    }

    /** A glide moves zoom and position together and ends exactly on the target. */
    @Test
    fun glideEndsOnTarget() {
        val from = GeoCamera(30.0, 10.0, 3.0)
        val to = GeoCamera(48.0, 17.0, 7.5)
        val start = cameraBetween(from, to, 0.0)
        assertTrue(abs(start.lat - from.lat) < 1e-9 && abs(start.lng - from.lng) < 1e-9 && abs(start.zoom - from.zoom) < 1e-9)
        val end = cameraBetween(from, to, 1.0)
        assertTrue(abs(end.lat - to.lat) < 1e-9 && abs(end.lng - to.lng) < 1e-9 && abs(end.zoom - to.zoom) < 1e-9)
        val mid = cameraBetween(from, to, 0.5)
        assertTrue(mid.zoom > from.zoom && mid.zoom < to.zoom)
        // Across the date line it goes the short way.
        val east = cameraBetween(GeoCamera(0.0, 179.0, 5.0), GeoCamera(0.0, -179.0, 5.0), 0.5)
        assertTrue(abs(abs(east.lng) - 180.0) < 1e-6, "short way across the date line: ${east.lng}")
    }
}
