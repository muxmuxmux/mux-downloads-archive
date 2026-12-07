package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.absoluteOffset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.math.ln
import kotlin.math.roundToInt

@Serializable
internal data class PersonMapPlace(
    val id: String, val label: String, val lat: Double, val lon: Double,
    val city: String = "", val region: String = "", val country: String = "",
    val precision: String = "", val approximate: Boolean = true, val primary: Boolean = false,
    val tier: String = "", val source: String = "", val evidence: String = "",
    val coarseLat: Double? = null, val coarseLon: Double? = null,
    val redundantMarker: Boolean = false,
    val supportingEvidence: List<GraphEvidence> = emptyList(),
    val hasPhotoEvidence: Boolean = false,
    val address: String = "",
)

@Serializable
internal data class PersonMapBounds(val south: Double, val west: Double, val north: Double, val east: Double) {
    internal val corners: List<MapPoint> get() = listOf(MapPoint(south, west), MapPoint(north, east))
}

@Serializable
internal data class PersonMapFocus(
    val personId: Long, val name: String = "", val avatar: String = "",
    val places: List<PersonMapPlace> = emptyList(), val photos: List<GPhotosPersonPhoto> = emptyList(),
    val photoTotal: Int = 0, val photoBounds: PersonMapBounds? = null, val archived: Boolean = false,
) {
    @kotlinx.serialization.Transient
    val markerPlaces = places.filterNot { it.redundantMarker }
    val points: List<MapPoint> get() =
        markerPlaces.map { MapPoint(it.lat, it.lon) } + (photoBounds?.corners ?: photos.map { MapPoint(it.lat, it.lon) })
}

internal fun PersonMapFocus.onlyPlace(id: String): PersonMapFocus =
    copy(places = places.filter { it.id == id }.map { it.copy(redundantMarker = false) },
        photos = emptyList(), photoTotal = 0, photoBounds = null)

internal fun PersonMapFocus.exactAddress(value: String): PersonMapPlace? {
    fun key(s: String): String = s.replace(Regex("""[\s,]+"""), " ").trim().lowercase()
    val address = key(value)
    if (address.isEmpty()) return null
    return places.singleOrNull { !it.approximate && it.address.isNotBlank() && key(it.address) == address }
}

@Serializable
internal data class MapPersonMatch(
    val personId: Long, val name: String, val avatar: String = "", val place: String = "",
    val lat: Double? = null, val lon: Double? = null, val photo: Boolean = false, val archived: Boolean = false,
)

internal fun MapPersonMatch.searchMarker(known: GraphMapPerson?): GraphMapPerson? =
    known ?: if (lat != null && lon != null) GraphMapPerson(personId, name, avatar, lat, lon, city = place, archived = archived) else null

@Serializable
private data class MapPersonMatches(val people: List<MapPersonMatch> = emptyList())

internal suspend fun Api.personMapFocus(personId: Long, profileId: String = GlobalProfileId): PersonMapFocus =
    client.request("graph.map.person", buildJsonObject { put("person_id", personId); put("profile_id", profileId) })

internal suspend fun Api.mapPersonMatches(query: String, profileId: String = GlobalProfileId): List<MapPersonMatch> =
    client.request<MapPersonMatches>("graph.map.search_people", buildJsonObject { put("query", query); put("limit", 30); put("profile_id", profileId) }).people

@Composable
internal fun rememberProfileMap(api: Api, personId: Long, enabled: Boolean): PersonMapFocus? {
    val profileId = LocalProfiles.current?.active ?: GlobalProfileId
    val result by produceState<PersonMapFocus?>(null, api, personId, enabled, profileId) {
        value = null
        if (!enabled) return@produceState
        suspend fun load() {
            try { value = api.personMapFocus(personId, profileId) } catch (e: Exception) { e.rethrowCancellation() }
        }
        load()
        api.client.events.collect {
            if (it.type() == "graph.changed" || it.type() == "gphotos.changed" || personId in it.changedAvatarPeople()) load()
        }
    }
    return result
}

internal data class MapPoint(val lat: Double, val lon: Double)

internal fun MapsTarget.mapPoint(): MapPoint? {
    val latitude = lat?.takeIf(Double::isFinite) ?: return null
    val longitude = lng?.takeIf(Double::isFinite) ?: return null
    return MapPoint(latitude, longitude)
}

/** Fits actual points into the interactive portion above a card or below a search panel. */
internal fun fitPersonMap(
    points: List<MapPoint>, width: Double, height: Double, tilePx: Double,
    margin: Double, topInset: Double = 0.0, bottomInset: Double = 0.0, singleZoom: Double = 12.0,
    photoBounds: PersonMapBounds? = null,
): GeoCamera? {
    if (width <= 0 || height <= 0 || tilePx <= 0) return null
    val known = points.filter { it.lat.isFinite() && it.lon.isFinite() }
    if (known.isEmpty()) return null
    val intervals = known.map {
        val x = MapProjection.worldX(it.lon).mod(1.0)
        x to x
    }.toMutableList()
    if (photoBounds != null) {
        val start = MapProjection.worldX(photoBounds.west).mod(1.0)
        val end = start + (photoBounds.east - photoBounds.west).mod(360.0) / 360.0
        intervals += start to minOf(1.0, end)
        if (end > 1.0) intervals += 0.0 to (end - 1.0)
    }
    val merged = mutableListOf<Pair<Double, Double>>()
    for ((start, end) in intervals.sortedBy { it.first }) {
        val previous = merged.lastOrNull()
        if (previous == null || start > previous.second) merged += start to end
        else merged[merged.lastIndex] = previous.first to maxOf(previous.second, end)
    }
    var largestGap = -1.0
    var left = merged.first().first
    for (i in merged.indices) {
        val next = if (i == merged.lastIndex) merged.first().first + 1 else merged[i + 1].first
        val gap = next - merged[i].second
        if (gap > largestGap) {
            largestGap = gap
            left = next
        }
    }
    val ys = known.map { MapProjection.worldY(it.lat) }
    val dx = (1 - largestGap).coerceAtLeast(0.0)
    val yMin = ys.min()
    val yMax = ys.max()
    val dy = yMax - yMin
    val freeWidth = (width - 2 * margin).coerceAtLeast(width * .25)
    val freeHeight = (height - topInset - bottomInset - 2 * margin).coerceAtLeast(height * .25)
    val scale = minOf(freeWidth / (dx.coerceAtLeast(1e-10) * tilePx), freeHeight / (dy.coerceAtLeast(1e-10) * tilePx))
    val zoom = (ln(scale) / ln(2.0)).coerceAtMost(singleZoom)
    val lon = MapProjection.lngOf((left + dx / 2).mod(1.0))
    val lat = MapProjection.latOf((yMax + yMin) / 2)
    val base = GeoCamera(lat, lon, zoom).capped()
    return MapProjection(base, tilePx, width, height).moved(0.0, (topInset - bottomInset) / 2)
}

internal data class ProfileMapFrame(val camera: GeoCamera, val places: List<PersonMapPlace>, val photos: List<GPhotosPersonPhoto>)

internal fun profileMapFrame(focus: PersonMapFocus, width: Double, height: Double, tile: Double, margin: Double): ProfileMapFrame? {
    val places = focus.markerPlaces.filter { it.lat.isFinite() && it.lon.isFinite() }
    val photos = focus.photos.filter { it.lat.isFinite() && it.lon.isFinite() }
    fun fit(pins: List<PersonMapPlace>, pictures: List<GPhotosPersonPhoto>) = fitPersonMap(
        pins.map { MapPoint(it.lat, it.lon) } + pictures.map { MapPoint(it.lat, it.lon) },
        width, height, tile, margin, singleZoom = 11.0,
    )
    val camera = fit(places, photos) ?: return null
    if (camera.zoom >= 4.0) return ProfileMapFrame(camera, places, photos)
    // At country scale keep the area around the contact's home, or their latest photo on a
    // photo-only profile. Open Map can fit the full library and any faraway places.
    val home = places.firstOrNull { it.primary } ?: places.firstOrNull()
    val latest = photos.maxByOrNull { it.taken }
    val anchor = home?.let { MapPoint(it.lat, it.lon) } ?: latest?.let { MapPoint(it.lat, it.lon) } ?: return null
    val regional = GeoCamera(anchor.lat, anchor.lon, 4.0)
    val projection = MapProjection(regional, tile, width, height)
    fun within(lat: Double, lon: Double): Boolean {
        val (x, y) = projection.point(lat, lon)
        return x in margin..(width - margin) && y in margin..(height - margin)
    }
    val localPlaces = places.filter { it == home || within(it.lat, it.lon) }
    val localPhotos = photos.filter { (home == null && it == latest) || within(it.lat, it.lon) }
    return ProfileMapFrame(fit(localPlaces, localPhotos) ?: regional, localPlaces, localPhotos)
}

internal data class MapLocationDetail(val title: String, val description: String, val target: MapsTarget)

internal fun homeMarkerCard(person: GraphMapPerson, exactShown: Boolean): MapPersonCard {
    val exact = exactShown && person.exact
    val lat = if (exact) person.exactLat else person.lat
    val lon = if (exact) person.exactLon else person.lon
    return MapPersonCard(person.id, person.name, person.avatar,
        listOf(person.city, person.tier.takeIf { it != "certain" }.orEmpty()).filter { it.isNotBlank() }.joinToString(" · "),
        MapsTarget(lat, lon, label = person.city, approximate = !exact))
}

internal fun PersonMapPlace.detail(): MapLocationDetail {
    val title = label.ifBlank { city.ifBlank { "$lat, $lon" } }
    val level = if (approximate) "Approximate ${precision.ifBlank { "location" }}" else "Exact address"
    val provenance = evidence.ifBlank { source.replace('_', ' ').replaceFirstChar { it.uppercase() } }
    val notes = listOf(if (primary) "Home" else "Other place", level, tier.replaceFirstChar { it.uppercase() }, provenance) +
        supportingEvidence.map { it.label }
    return MapLocationDetail(title, notes.filter { it.isNotBlank() }.distinct().joinToString(" · "),
        MapsTarget(lat, lon, label = if (approximate) city else title, approximate = approximate))
}

internal fun GPhotosPersonPhoto.mapLocationDetail(): MapLocationDetail {
    val label = city.ifBlank { "Photo location" }
    val precisionNote = when (coordinatePrecision) {
        "tenth_degree" -> "Rounded to 0.1°"
        "hundredth_degree" -> "Rounded to 0.01°"
        else -> ""
    }
    val notes = listOf("Approximate", precisionNote, photoSourceLabel(source).orEmpty(), if (taken > 0) friendlyDay(taken) else "")
    return MapLocationDetail(label, notes.filter { it.isNotBlank() }.joinToString(" · "),
        MapsTarget(lat, lon, label = label, approximate = true))
}

/** Changes the marker detail within the selected person's map without choosing another person. */
internal fun selectedMapLocation(
    focus: PersonMapFocus?, placeId: String?, photo: GPhotosPersonPhoto?, fallback: MapPersonCard?,
): MapLocationDetail? =
    photo?.mapLocationDetail()
        ?: focus?.places?.firstOrNull { it.id == placeId }?.detail()
        ?: fallback?.takeIf { it.live }?.let { MapLocationDetail("Live location", it.line, it.target) }
        ?: focus?.places?.firstOrNull()?.detail()
        ?: focus?.photos?.firstOrNull()?.mapLocationDetail()
        ?: fallback?.takeIf { it.target.usable }?.let {
            MapLocationDetail(it.line.ifBlank { "Location" }, if (it.target.approximate) "Approximate" else "", it.target)
        }

@Composable
internal fun MapLocationRow(detail: MapLocationDetail, expanded: Boolean = false, onExternal: () -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Icon(Glyphs.Place, null, Modifier.size(20.dp))
        Spacer(Modifier.width(8.dp))
        Column(Modifier.weight(1f)) {
            val lines = if (expanded) Int.MAX_VALUE else 2
            Text(detail.title, style = MaterialTheme.typography.bodyMedium, maxLines = lines, overflow = TextOverflow.Ellipsis)
            Text(detail.description, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = lines, overflow = TextOverflow.Ellipsis)
        }
        IconButton(onClick = onExternal) { Icon(Glyphs.OpenExternal, "Open in Maps", Modifier.size(20.dp)) }
    }
}

internal const val PlacePinTargetDp = 48f

internal fun positionedPlacePins(places: List<PersonMapPlace>, projection: MapProjection, density: Float,
    compact: Boolean = false,
): List<Pair<PersonMapPlace, Offset>> {
    val step = PlacePinTargetDp * density
    return places.groupBy { it.lat to it.lon }.flatMap { (anchor, group) ->
        val (x, y) = projection.point(anchor.first, anchor.second)
        val width = projection.width.toFloat()
        val height = projection.height.toFloat()
        val left = minOf(step / 2, width / 2)
        val verticalInset = minOf(step / 2, height / 2)
        val gap = if (compact && group.size > 1) minOf(step, (width - 2 * left) / (group.size - 1)) else step
        val spread = (group.size - 1) * gap
        val start = x.toFloat() - spread / 2
        val first = if (compact) start.coerceIn(left, maxOf(left, width - left - spread)) else start
        val top = if (compact) y.toFloat().coerceIn(verticalInset, height - verticalInset) else y.toFloat()
        group.mapIndexed { index, place -> place to Offset(first + index * gap, top) }
    }
}

@Composable
internal fun PersonMapPins(
    places: List<PersonMapPlace>, camera: GeoCamera, selectedId: String?, onSelect: (PersonMapPlace) -> Unit,
    modifier: Modifier = Modifier, onVisiblePinDrawn: (() -> Unit)? = null, compact: Boolean = false,
) {
    val density = LocalDensity.current
    BoxWithConstraints(modifier.clipToBounds()) {
        val target = PlacePinTargetDp.dp
        val radius = with(density) { target.toPx() / 2 }
        val w = with(density) { maxWidth.toPx() }
        val h = with(density) { maxHeight.toPx() }
        val tile = with(density) { 256.dp.toPx() }
        val projection = MapProjection(camera, tile.toDouble(), w.toDouble(), h.toDouble())
        val pins = remember(places, camera, w, h, density, compact) { positionedPlacePins(places, projection, density.density, compact) }
        val symbol = (mapPersonDp(camera.zoom) * .55f).coerceIn(16f, 24f).dp
        val colors = MaterialTheme.colorScheme
        for ((place, point) in pins) {
            if (point.x !in -radius..(w + radius) || point.y !in -radius..(h + radius)) continue
            val selected = selectedId == place.id
            Box(Modifier.absoluteOffset { IntOffset((point.x - radius).roundToInt(), (point.y - radius).roundToInt()) }
                .size(target).clickable(onClickLabel = place.label) { onSelect(place) }, contentAlignment = Alignment.Center) {
                val visiblePin = if (onVisiblePinDrawn != null && point.x in 0f..w && point.y in 0f..h) {
                    Modifier.drawWithContent {
                        drawContent()
                        onVisiblePinDrawn()
                    }
                } else Modifier
                Box(Modifier.size(symbol).then(visiblePin).clip(CircleShape)
                    .background(if (selected) colors.primary else colors.surface), contentAlignment = Alignment.Center) {
                    Icon(Glyphs.Place, place.label, Modifier.size(symbol * .8f),
                        tint = if (selected) colors.onPrimary else colors.primary)
                }
            }
        }
    }
}

@Composable
internal fun ProfileMapPreview(api: Api, focus: PersonMapFocus, onOpenMap: () -> Unit) {
    val density = LocalDensity.current
    val opens = rememberMapsOpener()
    var note by remember(focus.personId) { mutableStateOf<String?>(null) }
    var activePlaceId by remember(focus.personId) { mutableStateOf<String?>(null) }
    var activePhoto by remember(focus.personId) { mutableStateOf<GPhotosPersonPhoto?>(null) }
    Column(Modifier.fillMaxWidth().padding(horizontal = 12.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        BoxWithConstraints(Modifier.fillMaxWidth().height(205.dp).clip(RoundedCornerShape(12.dp))) {
            val frame = remember(focus, maxWidth, maxHeight, density) {
                with(density) {
                    profileMapFrame(focus, maxWidth.toPx().toDouble(), maxHeight.toPx().toDouble(),
                        256.dp.toPx().toDouble(), 32.dp.toPx().toDouble())
                }
            }
            if (frame != null) {
                val previewCells = remember(frame.photos) { frame.photos.mapIndexed { i, p ->
                    GPhotosMapCell(key = i.toString(), lat = p.lat, lon = p.lon, count = 1, uri = p.uri, taken = p.taken, city = p.city)
                } }
                WorldPeopleMap(api, GraphMapData(), frame.camera, onCamera = {}, modifier = Modifier.matchParentSize(),
                    photos = previewCells, interactive = false, cachedTilesOnly = true, placePins = frame.places, onPhotos = { cells ->
                        activePhoto = cells.firstOrNull()?.key?.toIntOrNull()?.let { frame.photos.getOrNull(it) }
                        activePlaceId = null
                    })
                PersonMapPins(frame.places, frame.camera, activePlaceId, onSelect = {
                    activePlaceId = it.id
                    activePhoto = null
                }, modifier = Modifier.matchParentSize(), compact = true)
            }
        }
        val detail = activePhoto?.mapLocationDetail() ?: focus.places.firstOrNull { it.id == activePlaceId }?.detail()
        if (detail != null) MapLocationRow(detail) { note = opens.show(detail.target) }
        note?.let { Text(it, style = MaterialTheme.typography.bodySmall) }
        TextButton(onClick = onOpenMap, modifier = Modifier.align(Alignment.End)) { Text("Open Map") }
    }
}

internal sealed interface MapCardSelection {
    data class Place(val id: String) : MapCardSelection
    data class Location(val detail: MapLocationDetail) : MapCardSelection
    data class Photos(val keys: Set<String>, val photos: List<GPhotosPersonPhoto>? = null) : MapCardSelection
}

@Composable
internal fun PersonMapCard(
    api: Api, person: MapPersonCard?, focus: PersonMapFocus?, fallback: MapPersonCard?, selection: MapCardSelection?,
    bodyHeight: Dp, evidenceRevision: Int,
    onProfile: (() -> Unit)?, onPhotos: () -> Unit, onSelectPlace: (PersonMapPlace) -> Unit,
    onClose: () -> Unit, onExternal: (MapsTarget) -> Unit, onFit: (() -> Unit)? = null, modifier: Modifier = Modifier,
) {
    Surface(modifier, shape = RoundedCornerShape(16.dp), tonalElevation = 4.dp, shadowElevation = 2.dp) {
        Column(Modifier.padding(horizontal = 12.dp, vertical = 6.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                if (person != null) {
                    Row(Modifier.weight(1f).then(if (onProfile != null) Modifier.clickable(onClickLabel = "Open profile", onClick = onProfile) else Modifier).padding(vertical = 4.dp),
                        verticalAlignment = Alignment.CenterVertically) {
                        Avatar(person.name, "", person.avatar, api, size = 36)
                        Spacer(Modifier.width(8.dp))
                        Text(person.name, style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                    if (onFit != null) IconButton(onClick = onFit) {
                        Icon(FitGlyph, "Fit person on map", Modifier.size(20.dp))
                    }
                } else {
                    val title = when (selection) {
                        is MapCardSelection.Photos -> selection.photos?.let { if (it.size == 1) "Photo" else "Photos" } ?: "Photos"
                        else -> "Location"
                    }
                    Text(title, Modifier.weight(1f), style = MaterialTheme.typography.titleMedium)
                }
                IconButton(onClick = onClose) {
                    Icon(Glyphs.Close, if (person != null) "Close person" else "Close detail", Modifier.size(18.dp))
                }
            }
            Column(if (person == null) Modifier else Modifier.height(bodyHeight)) {
                when (selection) {
                    is MapCardSelection.Place -> focus?.markerPlaces?.firstOrNull { it.id == selection.id }?.let { place ->
                        val detail = place.detail()
                        Column(Modifier.verticalScroll(rememberScrollState())) {
                            MapLocationRow(detail, expanded = true) { onExternal(detail.target) }
                            if (place.hasPhotoEvidence && !focus.archived) androidx.compose.runtime.key(focus.personId, place.id, evidenceRevision) {
                                PlacePhotoEvidence(api, focus.personId, place.id)
                            }
                        }
                    }
                    is MapCardSelection.Location -> MapLocationRow(selection.detail) { onExternal(selection.detail.target) }
                    is MapCardSelection.Photos -> {
                        val photos = selection.photos
                        if (photos == null) {
                            LinearProgressIndicator(Modifier.fillMaxWidth().height(2.dp))
                        } else if (photos.isEmpty()) {
                            Text("No photos at this location", style = MaterialTheme.typography.bodySmall)
                        } else {
                            if (person == null && photos.size == 1) {
                                val detail = photos.single().mapLocationDetail()
                                MapLocationRow(detail) { onExternal(detail.target) }
                            }
                            androidx.compose.runtime.key(selection.keys) {
                                PhotoGrid(api, photos, Modifier.heightIn(max = 168.dp))
                            }
                        }
                    }
                    null -> if (person != null) {
                        val places = focus?.markerPlaces.orEmpty()
                        Column(Modifier.weight(1f, fill = false).verticalScroll(rememberScrollState())) {
                            if (fallback?.live == true || places.isEmpty()) {
                                selectedMapLocation(null, null, null, fallback)?.let { detail ->
                                    MapLocationRow(detail) { onExternal(detail.target) }
                                }
                            }
                            for (place in places) {
                                val detail = place.detail()
                                Box(Modifier.clickable(onClickLabel = "Show location") { onSelectPlace(place) }) {
                                    MapLocationRow(detail) { onExternal(detail.target) }
                                }
                            }
                        }
                        val previews = focus?.takeUnless { it.archived }?.photos.orEmpty()
                        if (previews.isNotEmpty()) {
                            val thumbnails = previews.filter { it.uri.isNotBlank() }.distinctBy { it.uri }.take(3)
                            Row(Modifier.fillMaxWidth().clickable(onClickLabel = "Photos with ${person.name}", onClick = onPhotos)
                                .padding(vertical = 6.dp),
                                horizontalArrangement = Arrangement.spacedBy(5.dp), verticalAlignment = Alignment.CenterVertically) {
                                for (photo in thumbnails) {
                                    MapPhotoThumbnail(api, photo, size = 36.dp)
                                }
                                Text("Photos with ${person.name.substringBefore(' ')}", style = MaterialTheme.typography.bodySmall,
                                    maxLines = 1, overflow = TextOverflow.Ellipsis)
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun MapPhotoThumbnail(api: Api, photo: GPhotosPersonPhoto, size: Dp, modifier: Modifier = Modifier) {
    val thumbnail by androidx.compose.runtime.key(api, photo.uri) {
        produceState<ImageBitmap?>(null, photo.uri) { value = photoTileBitmap(api, photo.uri, 144) }
    }
    Box(modifier.size(size).clip(RoundedCornerShape(6.dp)).background(MaterialTheme.colorScheme.surfaceVariant),
        contentAlignment = Alignment.Center) {
        val image = thumbnail
        if (image != null) Image(image, photoCaption(photo), Modifier.matchParentSize(), contentScale = ContentScale.Crop)
        else Icon(Glyphs.Gallery, photoCaption(photo), Modifier.size(18.dp))
    }
}

@Composable
private fun PlacePhotoEvidence(api: Api, personId: Long, placeId: String) {
    val photos by produceState(emptyList<GPhotosPersonPhoto>(), api, personId, placeId) {
        try {
            value = api.client.request<GPhotosPersonPhotos>("graph.map.place_photos", buildJsonObject {
                put("person_id", personId)
                put("place_id", placeId)
            }).photos.filter { it.uri.isNotBlank() }.distinctBy { it.uri }
        } catch (e: Exception) {
            e.rethrowCancellation()
        }
    }
    if (photos.isEmpty()) return
    val viewer = remember(photos) { viewerPhotos(photos) }
    Row(Modifier.horizontalScroll(rememberScrollState()).padding(vertical = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        for ((index, photo) in photos.withIndex()) {
            MapPhotoThumbnail(api, photo, size = 48.dp,
                modifier = Modifier.clickable(onClickLabel = "View supporting photo") { MediaViewerState.openList(viewer, index) })
        }
    }
}
