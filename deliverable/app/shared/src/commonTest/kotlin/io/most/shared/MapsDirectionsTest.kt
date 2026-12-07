package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Open in maps and Directions (graph.md "Directions"). Fictional people and addresses. */
class MapsDirectionsTest {
    private val home = MapsTarget(48.2101234, 16.3701234, "12 Example Street, Springfield", "Alice")

    @Test
    fun showUsesTheAddressElseThePoint() {
        assertEquals("geo:0,0?q=12%20Example%20Street%2C%20Springfield", placeUri(home))
        assertEquals("geo:0,0?q=48.21,16.37(Alice%20Ford)", placeUri(MapsTarget(48.21, 16.37, label = "Alice Ford")))
        assertEquals("geo:0,0?q=48.21,16.37", placeUri(MapsTarget(48.21, 16.37)))
    }

    @Test
    fun directionsTryGoogleMapsThenAnyMapsAppThenTheWeb() {
        val ways = directionsIntents(home)
        assertEquals(MapsIntent("google.navigation:q=12%20Example%20Street%2C%20Springfield", GoogleMapsPackage), ways[0])
        assertEquals(MapsIntent(placeUri(home)), ways[1])
        assertEquals("https://www.google.com/maps/dir/?api=1&destination=12%20Example%20Street%2C%20Springfield", ways[2].uri)
        assertNull(ways[1].packageName)
        // No address: the point.
        assertEquals("google.navigation:q=48.21%2C16.37", directionsIntents(MapsTarget(48.21, 16.37)).first().uri)
    }

    @Test
    fun macOsUsesAppleMaps() {
        assertEquals("maps://?daddr=12%20Example%20Street%2C%20Springfield", appleMapsDirections(home))
    }

    @Test
    fun personTargets() {
        val exact = GraphMapPerson(1, "Alice", lat = 48.2, lon = 16.37, city = "Vienna", address = "12 Example Street, Vienna",
            exact = true, exactLat = 48.2101234, exactLon = 16.3701234)
        val t = mapPersonTarget(exact)
        assertEquals("12 Example Street, Vienna", t.destination)
        assertEquals(48.2101234, t.lat)
        assertFalse(t.approximate)
        // A place that is not a card address is only its city, and says so (graph.md "Where people live").
        val inferred = mapPersonTarget(GraphMapPerson(2, "Bob", lat = 48.2, lon = 16.37, city = "Vienna", country = "AT", inferred = true, tier = "likely"))
        assertTrue(inferred.approximate)
        assertEquals("Vienna, AT", inferred.destination)
        assertEquals("Vienna · likely", mapPersonCard(GraphMapPerson(2, "Bob", city = "Vienna", inferred = true, tier = "likely")).line)
        assertEquals("Ontario · guess", mapPersonCard(GraphMapPerson(3, "Dave", city = "Ontario", tier = "guess", precision = "region")).line)
        assertTrue(mapPersonTarget(GraphMapPerson(3, "Dave", city = "Ontario", country = "CA", tier = "guess")).approximate)
    }

    @Test
    fun liveGoesToTheCurrentPoint() {
        val now = 1_800_000_000_000L
        val card = livePersonCard(LivePosition(personId = 3, name = "Carol", lat = 38.72, lng = -9.14, updatedTs = now - 120_000), now)
        assertEquals("38.72,-9.14", card.target.destination)
        assertEquals("Live · updated 2 min ago", card.line)
        assertFalse(card.target.approximate)
    }

    @Test
    fun profileRows() {
        assertEquals("12 Example Street, Vienna", factTarget("lives_at", "12 Example Street, Vienna", "")?.destination)
        assertTrue(factTarget("photo_home", "Vienna", "")!!.approximate)
        assertEquals("Vienna", factTarget("photo_place", "Vienna · 14 photos · Aug 2026", "")?.destination)
        assertNull(factTarget("works_at", "Example Corp", ""))
        assertFalse(MapsTarget().usable)
    }
}
