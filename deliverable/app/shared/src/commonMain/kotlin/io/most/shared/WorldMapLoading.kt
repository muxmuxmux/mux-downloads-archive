package io.most.shared

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonObject

@Serializable
internal data class WorldMarkerPage(
    val state: String = "off", val revision: Long = 0, val next: Int? = null,
    val restart: Boolean = false, val markers: List<GraphMapPerson> = emptyList(),
)

internal suspend fun Api.worldMapSettings(): GraphMapData = client.request("graph.map.settings")

internal suspend fun Api.worldMarkerPage(
    revision: Long, offset: Int, limit: Int, viewport: PhotoCellQuery?, includeGuesses: Boolean, profileId: String = GlobalProfileId,
): WorldMarkerPage =
    withContext(Dispatchers.Default) {
        client.request("graph.map.markers", buildJsonObject {
            put("profile_id", profileId)
            put("revision", revision)
            put("offset", offset)
            put("limit", limit)
            if (viewport != null) putJsonObject("bounds") {
                fun longitude(degrees: Double) = ((degrees + 180) % 360 + 360) % 360 - 180
                put("south", viewport.south)
                put("north", viewport.north)
                val fullWorld = viewport.east - viewport.west >= 360
                put("west", if (fullWorld) -180.0 else longitude(viewport.west))
                put("east", if (fullWorld) 180.0 else longitude(viewport.east))
                put("exact", viewport.zoom >= ExactAddressZoom)
                put("include_guesses", includeGuesses)
            }
        })
    }

/** Publish usable batches while reading one revision. A changed snapshot can restart once. */
internal suspend fun readWorldMarkers(
    viewport: PhotoCellQuery?,
    previous: Map<String, GraphMapPerson> = emptyMap(),
    fetch: suspend (revision: Long, offset: Int, limit: Int, viewport: PhotoCellQuery?) -> WorldMarkerPage?,
    onBatch: (state: String, markers: Map<String, GraphMapPerson>, complete: Boolean) -> Unit,
): Boolean {
    repeat(2) {
        val accumulated = LinkedHashMap<String, GraphMapPerson>()
        var offset = 0
        var limit = if (previous.isEmpty()) 128 else 1024
        var revision = 0L
        while (true) {
            val first = revision == 0L
            val page = fetch(revision, offset, limit, viewport.takeIf { first && previous.isEmpty() }) ?: return false
            if (page.restart) break
            val next = page.next
            if (!first && (page.revision != revision || (next != null && next <= offset))) return false
            val changed = withContext(Dispatchers.Default) {
                var added = false
                for (marker in page.markers) if (accumulated.put(marker.id.toString(), marker) != marker) added = true
                when {
                    next == null -> accumulated.toMap()
                    added -> previous + accumulated
                    else -> null
                }
            }
            if (changed != null) onBatch(page.state, changed, next == null)
            if (next == null) return true
            revision = page.revision
            offset = next
            limit = (limit * 4).coerceAtMost(1024)
        }
    }
    return false
}

/** A draw signal shared by the world markers and the focused contact's place pins. */
internal class InitialMapPhotos {
    private val contactPass = CompletableDeferred<Unit>()

    fun reportContactPass(visibleContact: Boolean, peoplePending: Boolean) {
        if (visibleContact || !peoplePending) contactPass.complete(Unit)
    }

    suspend fun awaitContactFrame(nextFrame: suspend () -> Unit) {
        contactPass.await()
        nextFrame()
    }
}
