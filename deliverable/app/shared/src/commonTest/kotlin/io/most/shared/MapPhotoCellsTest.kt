package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/** The Photos layer's viewport request and counted cells (google-photos.md "Photos on the Map"). */
class MapPhotoCellsTest {
    private val tile = 768.0
    private val w = 1080.0
    private val h = 1900.0

    @Test
    fun theRequestCoversTheScreenAndAMarginOnTheCellGrid() {
        val cam = GeoCamera(48.2, 16.37, 11)
        val q = photoCellQuery(cam, tile, w, h, personId = 0)
        val p = MapProjection(cam, tile, w, h)
        val size = mapCellDeg(11)
        assertEquals(11, q.zoom)
        // Every corner of the screen is inside, with room to spare.
        for ((sx, sy) in listOf(0.0 to 0.0, w to 0.0, 0.0 to h, w to h)) {
            val lon = MapProjection.lngOf((p.left + sx) / p.world)
            val lat = MapProjection.latOf((p.top + sy) / p.world)
            assertTrue(lat in q.south..q.north && lon in q.west..q.east, "corner $lat,$lon outside $q")
        }
        // The edges sit on the cell grid, so a small pan asks for the same cells.
        for (edge in listOf(q.south + 90, q.north + 90, q.west + 180, q.east + 180)) {
            val k = edge / size
            assertTrue(kotlin.math.abs(k - kotlin.math.round(k)) < 1e-6, "edge $edge not on the grid of $size")
        }
        // Most small pans ask for exactly the same cells; none moves an edge by more than a cell.
        var same = 0
        for (k in 1..20) {
            val panned = photoCellQuery(cam.copy(lng = cam.lng + size * k / 200), tile, w, h, 0)
            if (panned == q) same++
            assertTrue(kotlin.math.abs(panned.west - q.west) <= size + 1e-9 && kotlin.math.abs(panned.east - q.east) <= size + 1e-9)
        }
        assertTrue(same >= 10, "only $same of 20 small pans reused the request")
    }

    @Test
    fun zoomedOutAsksForTheWholeWorld() {
        val q = photoCellQuery(GeoCamera(20.0, 0.0, 1), tile, w, h, 0)
        assertEquals(-180.0, q.west)
        assertEquals(180.0, q.east)
    }

    @Test
    fun viewportAndPhotoSheetBothRequestAllTimeForTheSelectedPerson() = runTest {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val api = Api(object : CoreClient {
            override val events: SharedFlow<JsonObject> = MutableSharedFlow()
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                calls.add(method to params)
                return JsonObject(emptyMap())
            }
        })
        val query = photoCellQuery(GeoCamera(48.2, 16.37, 6), tile, w, h, personId = 7)
        api.gphotosMapCells(query)
        api.gphotosCellPhotos(query.personId, listOf(GPhotosMapCell(key = "6/4/5/0")))
        assertEquals(listOf("gphotos.map_cells", "gphotos.map_photos"), calls.map { it.first })
        for ((_, params) in calls) {
            assertEquals(JsonPrimitive(7L), params["person_id"])
            assertEquals(JsonPrimitive(0L), params["since"])
        }
        assertEquals(JsonPrimitive("6/4/5"), calls.last().second["cell"])
    }

    @Test
    fun cellGridMatchesTheCore() {
        assertEquals(90.0, mapCellDeg(0))
        assertEquals(22.5, mapCellDeg(2))
        assertEquals(0.01, mapCellDeg(19))
    }
}
