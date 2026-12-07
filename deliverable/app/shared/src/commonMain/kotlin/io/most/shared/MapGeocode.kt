package io.most.shared

import kotlinx.coroutines.delay
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.addJsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray

// Exact addresses (graph.md "Exact addresses"): the core hands out contacts' street addresses, one
// per distinct address, and keeps the results; the app looks them up with the phone's geocoder,
// only while the user has turned it on, only on Wi-Fi, gently. Nothing here is ever logged.

/** The exact addresses switch, whether the user answered the Map's question, and progress. */
@Serializable
data class GeocodeStatus(val enabled: Boolean = false, val asked: Boolean = false, val addresses: Int = 0,
    val found: Int = 0, val pending: Int = 0)

/** One address to look up, by its cache key. */
@Serializable
data class GeocodeRequest(val key: String = "", val address: String = "")

@Serializable
private data class GeocodePendingResponse(val addresses: List<GeocodeRequest> = emptyList())

/** One lookup's answer for the core: found with a point, or not found. */
data class GeocodeAnswer(val key: String, val found: Boolean, val lat: Double = 0.0, val lon: Double = 0.0)

suspend fun Api.graphGeocodePending(): List<GeocodeRequest> =
    client.request<GeocodePendingResponse>("graph.geocode.pending").addresses

suspend fun Api.graphGeocodePut(results: List<GeocodeAnswer>): GeocodeStatus =
    client.request("graph.geocode.put", buildJsonObject {
        putJsonArray("results") {
            for (r in results) addJsonObject { put("key", r.key); put("found", r.found); put("lat", r.lat); put("lon", r.lon) }
        }
    })

/** The Map's one question: [on] is Find exact addresses, false is Not now. Either is kept. */
suspend fun Api.graphGeocodeAnswer(on: Boolean): GeocodeStatus =
    client.request("graph.geocode.answer", buildJsonObject { put("on", on) })

/** What a geocoder says about one address. */
sealed interface GeocodeOutcome {
    data class Found(val lat: Double, val lng: Double) : GeocodeOutcome
    /** The geocoder answered and knows no such place: kept, so it is not asked again. */
    data object NotFound : GeocodeOutcome
    /** No answer (no network, a timeout, no geocoder): not kept, tried at the next run. */
    data object Failed : GeocodeOutcome
}

/** Turns an address into a point. On Android, the platform's Geocoder; a fake in tests. */
interface AddressGeocoder {
    suspend fun geocode(address: String): GeocodeOutcome
}

/** Where the addresses come from and the results go: the core, or a fake in tests. */
interface GeocodeQueue {
    suspend fun pending(): List<GeocodeRequest>
    suspend fun put(results: List<GeocodeAnswer>)
}

class ApiGeocodeQueue(private val api: Api) : GeocodeQueue {
    override suspend fun pending() = api.graphGeocodePending()
    override suspend fun put(results: List<GeocodeAnswer>) { api.graphGeocodePut(results) }
}

/** At most one lookup this often (graph.md "In the background, gently"). */
const val GeocodeSpacingMs = 1_500L

/** The pause between two batches of addresses. */
const val GeocodeBatchPauseMs = 10_000L

/** The most addresses one run looks up; the next run carries on. */
const val GeocodeMaxPerRun = 200

/**
 * Looks up the core's pending addresses in batches: only while [unmetered], one every
 * [GeocodeSpacingMs], a pause between batches. Found and not found go back to the core; a failed
 * lookup is dropped so it is tried again next run. Returns how many lookups were answered.
 */
class ExactAddressRunner(
    private val queue: GeocodeQueue,
    private val geocoder: AddressGeocoder,
    private val unmetered: () -> Boolean,
    private val pause: suspend (Long) -> Unit = { delay(it) },
    private val maxPerRun: Int = GeocodeMaxPerRun,
) {
    suspend fun run(): Int {
        var answered = 0
        var asked = 0
        val failedThisRun = HashSet<String>()
        var first = true
        while (asked < maxPerRun && unmetered()) {
            val batch = queue.pending().filter { it.key !in failedThisRun }
            if (batch.isEmpty()) break
            if (!first) pause(GeocodeBatchPauseMs)
            first = false
            val results = ArrayList<GeocodeAnswer>()
            for ((i, req) in batch.withIndex()) {
                if (asked >= maxPerRun || !unmetered()) break
                if (i > 0) pause(GeocodeSpacingMs)
                asked++
                when (val out = geocoder.geocode(req.address)) {
                    is GeocodeOutcome.Found -> results += GeocodeAnswer(req.key, true, out.lat, out.lng)
                    GeocodeOutcome.NotFound -> results += GeocodeAnswer(req.key, false)
                    GeocodeOutcome.Failed -> failedThisRun += req.key
                }
            }
            if (results.isNotEmpty()) { queue.put(results); answered += results.size }
            // Every address of the batch failed: the geocoder is unreachable, so stop until next run.
            if (results.isEmpty()) break
        }
        return answered
    }
}

/**
 * Whether the Map asks "Find exact addresses on the map?": only while it is off, never answered,
 * and the map has people from street addresses (graph.md "Asked once").
 */
fun shouldAskExactAddresses(s: GeocodeStatus?): Boolean = s != null && !s.enabled && !s.asked && s.addresses > 0

/** The question's words (graph.md "Exact addresses"). */
const val ExactAddressesTitle = "Find exact addresses on the map?"
const val ExactAddressesText = "Right now people are placed at their city. To place them at their street address, mux sends " +
    "each contact's address, once, to your phone's geocoding service (Google, through Google Play services). Only the " +
    "address text is sent, never names. The points found stay on this phone."
const val ExactAddressesYes = "Find exact addresses"
const val ExactAddressesNo = "Not now"

/** The platform's background lookup: started at app start, when the Map opens and when turned on. */
object ExactAddressesHook {
    var kick: (() -> Unit)? = null
}
