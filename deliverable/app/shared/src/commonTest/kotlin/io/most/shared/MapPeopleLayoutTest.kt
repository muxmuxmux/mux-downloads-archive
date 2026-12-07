package io.most.shared

import androidx.compose.ui.geometry.Offset
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotEquals
import kotlin.test.assertTrue

class MapPeopleLayoutTest {
    private val tile = 256.0
    private val city = GeoCamera(45.4, -75.7, 5)
    private fun person(id: Long) = GraphMapPerson(id, "Person $id", lat = city.lat, lon = city.lng)

    @Test
    fun peopleAtTheSamePlaceEachGetASelectableFaceAtEveryZoom() {
        val input = (1L..5).map(::person)
        for (level in listOf(1, 5, 10, 11, 19)) {
            val zoom = level.toDouble()
            val face = mapPersonDp(zoom)
            val layout = MapPeopleLayout(input, exact = level >= ExactAddressZoom, zoom, tile, density = 1f)
            val markers = layout.visible(MapProjection(city.copy(zoom = zoom), tile, 420.0, 640.0), face, margin = 0f)
            assertEquals(input.map { it.id }.toSet(), markers.map { it.person.id }.toSet())
            assertEquals(5, markers.map { it.slot }.toSet().size)
            assertEquals(setOf(Offset(210f, 320f)), markers.map { it.anchor }.toSet())
            for (marker in markers) {
                assertEquals(marker.person.id, hitMapPerson(markers, marker.slot, face / 2) { markers[it].slot }?.id)
            }
        }
    }

    @Test
    fun densityLimitsMotionButKeepsFacesReachableByPanning() {
        val input = (1L..900).map(::person)
        val face = mapPersonDp(city.zoom)
        val layout = MapPeopleLayout(input, exact = false, city.zoom, tile, density = 1f)
        val wide = MapProjection(city, tile, 1600.0, 1600.0)
        val markers = layout.visible(wide, face, margin = 0f)
        assertEquals(input.size, markers.size)
        assertTrue(markers.size > MaxAnimatedMarkers)
        assertEquals(input.size, markers.map { it.slot }.toSet().size)

        val narrow = MapProjection(city, tile, 200.0, 200.0)
        val before = layout.visible(narrow, face, margin = 0f)
        val outside = markers.first { marker -> before.none { it.person.id == marker.person.id } }
        val panned = narrow.moved(800.0 - outside.slot.x, 800.0 - outside.slot.y)
        val after = layout.visible(MapProjection(panned, tile, 200.0, 200.0), face, margin = 0f)
        val recovered = after.single { it.person.id == outside.person.id }
        assertTrue((recovered.slot - Offset(100f, 100f)).getDistance() < 0.001f)
        assertEquals(recovered.person.id, hitMapPerson(after, recovered.slot, face / 2) { after[it].slot }?.id)
    }

    @Test
    fun panningKeepsTheFaceOffsetAndExactAddressesStayPrivate() {
        val input = listOf(person(1).copy(exact = true, exactLat = city.lat + 0.001, exactLon = city.lng + 0.002), person(2))
        val camera = city.copy(zoom = 12.0)
        val face = mapPersonDp(camera.zoom)
        val coarseLayout = MapPeopleLayout(input, exact = false, camera.zoom, tile, density = 1f)
        val exactLayout = MapPeopleLayout(input, exact = true, camera.zoom, tile, density = 1f)
        val projection = MapProjection(camera, tile, 400.0, 600.0)
        val original = exactLayout.visible(projection, face, margin = 0f)
        val moved = MapProjection(projection.moved(20.0, -32.0), tile, 400.0, 600.0)
        val byId = exactLayout.visible(moved, face, margin = 0f).associateBy { it.person.id }
        for (marker in original) {
            val after = byId.getValue(marker.person.id)
            assertTrue(((after.slot - after.anchor) - (marker.slot - marker.anchor)).getDistance() < 0.001f)
        }
        val exact = original.single { it.person.id == 1L }
        assertTrue(exact.exact)
        val shared = coarseLayout.visible(projection, face, margin = 0f)
        assertTrue(shared.none { it.exact })
        assertEquals(1, shared.map { it.anchor }.toSet().size)
        assertNotEquals(shared.first().anchor, exact.anchor)
    }

    @Test
    fun packingRefreshesDuringFractionalZoomAndRespectsExactAddressBoundary() {
        assertEquals(7.0, mapPackingZoom(7.1))
        assertEquals(7.5, mapPackingZoom(7.75))
        assertEquals(10.5, mapPackingZoom(10.99))
        assertEquals(11.0, mapPackingZoom(11.0))
    }

    @Test
    fun faceSizeEasesBetweenAReadableMinimumAndStreetZoom() {
        assertEquals(9f, mapPersonDp(1.0))
        assertEquals(9f, mapPersonDp(2.0))
        assertTrue(mapPersonDp(3.0) in 9f..mapPersonDp(4.0))
        assertEquals(15.185185f, mapPersonDp(4.0), absoluteTolerance = 0.0001f)
        assertEquals(30f, mapPersonDp(19.0))
        assertTrue(mapPersonDp(5.2) > mapPersonDp(5.1))
        assertTrue(mapPersonDp(2.0) - mapPersonDp(1.0) < mapPersonDp(10.0) - mapPersonDp(9.0))
    }
}
