package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/** Zoom in and Zoom out step one whole level per tap, from any zoom, to the ends of the range (graph.md "Floating controls"). */
class MapZoomStepTest {
    private val tile = 768.0
    private val w = 1080.0
    private val h = 1700.0

    /** Taps + from [start] until the button turns off; returns the zooms after each tap. */
    private fun tapInUntilDisabled(start: Double): List<Double> {
        var cam = GeoCamera(48.15, 17.10, start)
        val seen = ArrayList<Double>()
        while (zoomControls(cam.zoom).canZoomIn) {
            cam = zoomTarget(cam, null, 1).capped()
            seen += cam.zoom
            check(seen.size < 40) { "zoom in never reached the end: $seen" }
        }
        return seen
    }

    @Test
    fun plusStepsEveryLevelFromOneToTheMax() {
        assertEquals((WorldMinZoom + 1..MaxZoom).map { it.toDouble() }, tapInUntilDisabled(WorldMinZoom.toDouble()))
    }

    @Test
    fun plusFromAFractionalZoomGoesToTheNextLevelThenOneEach() {
        for (start in listOf(1.37, 2.5, 3.999, 4.0000001, 10.01, 17.6, 18.5)) {
            val seen = tapInUntilDisabled(start)
            val first = kotlin.math.floor(start + 1e-3) + 1
            assertEquals((first.toInt()..MaxZoom).map { it.toDouble() }, seen, "from $start")
        }
    }

    @Test
    fun minusStepsEveryLevelBackToTheMin() {
        for (start in listOf(MaxZoom.toDouble(), 18.5, 7.25)) {
            var cam = GeoCamera(48.15, 17.10, start)
            val seen = ArrayList<Double>()
            while (zoomControls(cam.zoom).canZoomOut) {
                cam = zoomTarget(cam, null, -1).capped()
                seen += cam.zoom
                check(seen.size < 40)
            }
            val first = kotlin.math.ceil(start - 1e-3) - 1
            assertEquals((first.toInt() downTo WorldMinZoom).map { it.toDouble() }, seen, "from $start")
        }
    }

    @Test
    fun aTapNeverStaysPut() {
        var z = WorldMinZoom.toDouble()
        while (z < MaxZoom) {
            for (frac in listOf(0.0, 0.2, 0.5, 0.9, 0.999999)) {
                val from = (z + frac).coerceAtMost(MaxZoom.toDouble())
                if (from < MaxZoom - 1e-3) assertTrue(zoomStep(from, 1) > from + 1e-3, "+ from $from")
                if (from > WorldMinZoom + 1e-3) assertTrue(zoomStep(from, -1) < from - 1e-3, "- from $from")
            }
            z += 1.0
        }
    }

    @Test
    fun quickTapsDuringAGlideAddUp() {
        // The second and third taps come while the glide to 5 is still at 4.4: they step on from
        // where the map is heading, not back to where it is.
        val now = GeoCamera(48.15, 17.10, 4.4)
        val first = zoomTarget(GeoCamera(48.15, 17.10, 4.0), null, 1)
        assertEquals(5.0, first.zoom)
        val second = zoomTarget(now, first, 1)
        assertEquals(6.0, second.zoom)
        assertEquals(7.0, zoomTarget(now, second, 1).zoom)
        assertEquals(4.0, zoomTarget(now, first, -1).zoom)
    }

    @Test
    fun doubleTapStepsToTheNextLevelFromAnyZoom() {
        for (start in listOf(1.0, 2.0, 2.6, 11.0, 14.3, 18.0)) {
            val p = MapProjection(GeoCamera(48.15, 17.10, start), tile, w, h)
            val (sx, sy) = p.point(48.151, 17.102)
            val q = p.zoomedInAt(sx, sy)
            assertEquals(zoomStep(start, 1), q.zoom, 1e-9, "double tap from $start")
            // The tapped point stays under the finger.
            val (qx, qy) = MapProjection(q, tile, w, h).point(48.151, 17.102)
            assertEquals(sx, qx, 0.5); assertEquals(sy, qy, 0.5)
        }
    }
}
