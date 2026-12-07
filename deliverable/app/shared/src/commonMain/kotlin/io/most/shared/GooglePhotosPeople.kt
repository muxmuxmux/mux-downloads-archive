package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.foundation.Image
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Photos with a person (google-photos.md "Photos with a person"): the photos a person is tagged in,
// from the phone when matched, else a placeholder with the date and city.

@Serializable
data class GPhotosPhotoPerson(val id: Long = 0, val name: String = "", val avatar: String = "")

@Serializable
data class GPhotosPersonPhoto(val uri: String = "", val taken: Long = 0, val city: String = "",
    val people: List<GPhotosPhotoPerson> = emptyList(), val lat: Double = 0.0, val lon: Double = 0.0,
    val id: Long = 0L, val source: String = "", val coordinatePrecision: String = "")

internal suspend fun photoTileBitmap(api: Api, uri: String, px: Int): ImageBitmap? =
    loadPhotoTilePreview(uri,
        image = { avatarBitmap(api, "mxc://most.local/$it", px) },
        video = { path -> withContext(Dispatchers.Default) { loadVideoFrame(path, px) } },
    )

internal fun photoSourceLabel(source: String): String? = when (source) {
    "google_photos" -> "Google Photos (Takeout)"
    "device" -> "Phone photo library"
    else -> null
}

internal enum class PhotoAvailability { NoLocalMatch, Loading, Available, PreviewOnly, Unreadable }

/** The local match and what the viewer could actually open are different facts. */
internal fun photoAvailability(photo: GPhotosPersonPhoto, opened: Boolean?, preview: Boolean = false): PhotoAvailability = when {
    photo.uri.isBlank() -> PhotoAvailability.NoLocalMatch
    opened == null -> PhotoAvailability.Loading
    opened -> PhotoAvailability.Available
    preview -> PhotoAvailability.PreviewOnly
    else -> PhotoAvailability.Unreadable
}

/** Gallery entries, optionally including photos which only have details. */
fun viewerPhotos(photos: List<GPhotosPersonPhoto>, includeUnavailable: Boolean = false): List<ViewerMedia> =
    photos.mapIndexedNotNull { index, photo ->
        if (photo.uri.isBlank() && !includeUnavailable) return@mapIndexedNotNull null
        val key = if (includeUnavailable) "gp:${photo.source}:${photo.id}:$index" else "gp:${photo.uri}"
        ViewerMedia(key = key, path = photo.uri, mime = if ("/video/" in photo.uri) "video/*" else "image/*",
            name = "photo", ts = photo.taken, photo = photo)
    }

/** The viewer's photo actions, with media actions enabled only once the file opens. */
fun photoActions(photo: GPhotosPersonPhoto, canShowOnMap: Boolean, canReadMedia: Boolean = photo.uri.isNotBlank()): List<String> =
    (if (canReadMedia) listOf("share", "open_in") else emptyList()) +
        listOfNotNull("show_on_map".takeIf {
            canShowOnMap && photo.city.isNotBlank() && (photo.lat != 0.0 || photo.lon != 0.0)
        }) +
        (if (canReadMedia) photo.people.map { "set_photo:${it.id}" } else emptyList())

@Serializable
data class GPhotosPersonPhotos(val photos: List<GPhotosPersonPhoto> = emptyList(), val total: Int = 0)

/** A person's photos, or with [other] set the photos both are tagged in, or with [city] those taken there. */
suspend fun Api.gphotosPersonPhotos(personId: Long, other: Long = 0, limit: Int = 60, city: String = ""): GPhotosPersonPhotos =
    client.request("gphotos.person_photos", buildJsonObject {
        put("person_id", personId); put("other", other); put("limit", limit); put("city", city)
    })

/** A "Places together" row's few photos, opening the in-app viewer. Nothing when none is on the phone. */
@Composable
fun PlacePhotoThumbs(api: Api, personId: Long, city: String) {
    val data by produceState<GPhotosPersonPhotos?>(null, personId, city) {
        value = runCatching { api.gphotosPersonPhotos(personId, limit = 4, city = city) }.getOrNull()
    }
    val photos = data?.photos.orEmpty().filter { it.uri.isNotBlank() }
    if (photos.isEmpty()) return
    val viewable = viewerPhotos(photos)
    Row(Modifier.padding(top = 4.dp), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
        for (p in photos) {
            val img by produceState<ImageBitmap?>(null, p.uri) { value = photoTileBitmap(api, p.uri, 144) }
            Box(Modifier.size(44.dp).clip(RoundedCornerShape(6.dp)).background(MaterialTheme.colorScheme.surfaceVariant)
                .clickable { MediaViewerState.openList(viewable, viewable.indexOfFirst { it.key == "gp:" + p.uri }) }) {
                img?.let { Image(it, contentDescription = photoCaption(p), contentScale = ContentScale.Crop, modifier = Modifier.size(44.dp)) }
            }
        }
    }
}

/** Accept (or Not right) on a person's city inferred from photos. */
suspend fun Api.graphPhotoHome(personId: Long, city: String, accept: Boolean) {
    client.call("graph.photo_home", buildJsonObject { put("person_id", personId); put("city", city); put("accept", accept) })
}

/** A placeholder's caption, from the source's known date and place. */
fun photoCaption(p: GPhotosPersonPhoto): String =
    listOfNotNull(photoCaptureDate(p.taken), p.city.ifBlank { null }).joinToString(" · ")

private val photoMonths = listOf("Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec")

internal fun photoCaptureDate(taken: Long): String? =
    taken.takeIf { it > 0 }?.let { localParts(it) }?.let { "${it.day} ${photoMonths[it.month - 1]} ${it.year}" }

/** The title of the strip: "Photos with Alice" or, for a link, "12 photos together". */
fun photosTitle(firstName: String, total: Int, together: Boolean): String = when {
    together -> if (total == 1) "1 photo together" else "$total photos together"
    else -> "Photos with $firstName · $total"
}

/** "Photos with <name>" on the profile, or the photos two people share with [other]. Nothing when there are none. */
@Composable
fun GPhotosPersonStrip(api: Api, personId: Long, name: String, other: Long = 0, showSummary: Boolean = false) {
    var showAll by remember(personId, other) { mutableStateOf(false) }
    val data by produceState<GPhotosPersonPhotos?>(null, personId, other, showAll) {
        value = runCatching { api.gphotosPersonPhotos(personId, other, if (showAll) 1000 else 60) }.getOrNull()
    }
    val media by GPhotosHook.mediaAccess.collectAsState()
    val d = data ?: return
    if (d.total == 0) return
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp)) {
        if (other != 0L || LocalShowSectionTitle.current) {
            Text(photosTitle(name.substringBefore(' '), d.total, other != 0L), style = MaterialTheme.typography.titleSmall)
        } else if (showSummary) {
            val newest = d.photos.maxByOrNull { it.taken }?.let { photoCaptureDate(it.taken) }
            Text(listOfNotNull("${d.total} photos", newest?.let { "Last together $it" }).joinToString(" · "),
                style = MaterialTheme.typography.bodyMedium)
            Text("Your Google Photos export", style = MaterialTheme.typography.labelSmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        if (!media && GPhotosHook.matchPhotos != null && d.photos.none { it.uri.isNotBlank() }) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text("Allow photo access to see the photos on this phone.", style = MaterialTheme.typography.bodySmall,
                    modifier = Modifier.weight(1f))
                TextButton(onClick = { GPhotosHook.matchPhotos?.invoke() }) { Text("Allow photo access") }
            }
        }
        Row(Modifier.horizontalScroll(rememberScrollState()).padding(top = 6.dp), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            val gallery = remember(d.photos) { viewerPhotos(d.photos, includeUnavailable = true) }
            for ((index, p) in d.photos.withIndex()) PhotoTile(api, p) {
                MediaViewerState.openList(gallery, index)
            }
        }
        if (!showAll && d.total > d.photos.size) TextButton(onClick = { showAll = true }) { Text("Show all ${d.total}") }
    }
}

@Composable
private fun PhotoTile(api: Api, p: GPhotosPersonPhoto, onOpen: () -> Unit) {
    val image by produceState<ImageBitmap?>(null, p.uri) {
        value = photoTileBitmap(api, p.uri, 288)
    }
    Box(Modifier.size(96.dp).clip(RoundedCornerShape(8.dp)).background(MaterialTheme.colorScheme.surfaceVariant)
        .clickable(onClickLabel = "View photo details", onClick = onOpen), contentAlignment = Alignment.Center) {
        val bitmap = image
        if (bitmap != null) {
            Image(bitmap, contentDescription = photoCaption(p), contentScale = ContentScale.Crop, modifier = Modifier.size(96.dp))
        } else {
            Text(photoCaption(p).ifBlank { "Photo details" }, style = MaterialTheme.typography.labelSmall, textAlign = TextAlign.Center,
                color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(6.dp))
        }
    }
}

internal fun photoMetadataLine(photo: GPhotosPersonPhoto): String =
    listOfNotNull(photoCaptureDate(photo.taken), photoSourceLabel(photo.source), photo.city.ifBlank { null })
        .joinToString(" · ")

/** The people tagged in the current photo, each opening their profile. */
@Composable
internal fun PhotoPeopleRow(api: Api, people: List<GPhotosPhotoPerson>) {
    if (people.isEmpty()) return
    Row(Modifier.padding(horizontal = 12.dp, vertical = 4.dp).horizontalScroll(rememberScrollState()),
        horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) {
        for (person in people) {
            Row(Modifier.clickable(onClickLabel = "Open ${person.name}'s profile") {
                MediaViewerState.close()
                AppNavigation.request(NavRequest.Profile(person.id))
            }, verticalAlignment = Alignment.CenterVertically) {
                Avatar(person.name, "", person.avatar, api, size = 24)
                Text(" " + person.name.substringBefore(' '), color = androidx.compose.ui.graphics.Color.White,
                    style = MaterialTheme.typography.labelMedium)
            }
        }
    }
}

/** The viewer's photo menu: Show on map, and Set as each tagged person's photo, cropped to the face. */
@Composable
fun PhotoMenu(api: Api, photo: GPhotosPersonPhoto, canReadMedia: Boolean, onNote: (String) -> Unit) {
    var open by remember { mutableStateOf(false) }
    val scope = androidx.compose.runtime.rememberCoroutineScope()
    val actions = photoActions(photo, GPhotosHook.showOnMap != null, canReadMedia)
        .filter { it == "show_on_map" || it.startsWith("set_photo:") }
    if (actions.isEmpty()) return
    Box {
        TextButton(onClick = { open = true }) { Text("Photo", color = androidx.compose.ui.graphics.Color.White) }
        androidx.compose.material3.DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            for (a in actions) {
                val person = a.removePrefix("set_photo:").toLongOrNull()?.let { id -> photo.people.firstOrNull { it.id == id } }
                when {
                    a == "show_on_map" -> androidx.compose.material3.DropdownMenuItem(text = { Text("Show on map") }, onClick = {
                        open = false
                        MediaViewerState.close()
                        GPhotosHook.showOnMap?.invoke(photo)
                    })
                    person != null -> androidx.compose.material3.DropdownMenuItem(text = { Text("Set as ${person.name.substringBefore(' ')}'s photo") }, onClick = {
                        open = false
                        scope.launch {
                            onNote(try {
                                setPhotoFromFace(api, person.id, photo.uri)
                            } catch (e: Exception) { e.rethrowCancellation(); e.message ?: "Could not set the photo" })
                        }
                    })
                }
            }
        }
    }
}

/**
 * Sets a person's photo from a photo on the phone: copied for cropping, framed on the largest face
 * on-device detection finds (detection only), cut square. Without a face, the centre.
 */
suspend fun setPhotoFromFace(api: Api, personId: Long, uri: String): String {
    val path = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.Default) { copyContentPhoto(uri) } ?: return "Could not open this photo"
    val img = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.Default) { loadImageUpright(path, 2048) } ?: return "Could not open this photo"
    val face = findFace(path)
    val view = 1000f
    val (zoom, ox, oy) = if (face != null) faceFraming(img.width, img.height, view, face) else Triple(1f, 0f, 0f)
    val r = cropRect(img.width, img.height, view, zoom, ox, oy)
    val out = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.Default) { writeSquareCrop(path, r.left, r.top, r.width, r.height, 512) }
        ?: return "Could not crop this photo"
    api.setPersonPhoto(personId, path = out)
    return if (face != null) "Set as their photo" else "Set as their photo (no face found; the centre is used)"
}

@Serializable
data class GPhotosSuggestion(val photo: GPhotosPersonPhoto = GPhotosPersonPhoto(), val personId: Long = 0, val name: String = "",
    val reason: String = "")

@Serializable
private data class GPhotosSuggestions(val suggestions: List<GPhotosSuggestion> = emptyList())

/** Phone photos a person may be in, or with [uri] the people who may be in that photo. */
suspend fun Api.gphotosSuggestions(personId: Long = 0, uri: String = ""): List<GPhotosSuggestion> =
    client.request<GPhotosSuggestions>("gphotos.suggestions", buildJsonObject { put("person_id", personId); put("uri", uri) }).suggestions

suspend fun Api.gphotosDecide(uri: String, personId: Long, accept: Boolean) {
    client.call("gphotos.decide", buildJsonObject { put("uri", uri); put("person_id", personId); put("accept", accept) })
}

/** "Photos taken near Alice": phone photos to review, each with its reason, Accept and Not right. */
@Composable
fun GPhotosNearStrip(api: Api, personId: Long, name: String) {
    var reload by remember { mutableStateOf(0) }
    val list by produceState<List<GPhotosSuggestion>>(emptyList(), personId, reload) {
        value = runCatching { api.gphotosSuggestions(personId) }.getOrDefault(emptyList())
    }
    if (list.isEmpty()) return
    val scope = androidx.compose.runtime.rememberCoroutineScope()
    val viewable = viewerPhotos(list.map { it.photo })
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp)) {
        Text("Photos taken near ${name.substringBefore(' ')}", style = MaterialTheme.typography.titleSmall)
        Row(Modifier.horizontalScroll(rememberScrollState()).padding(top = 6.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            for (sg in list) {
                Column(Modifier.width(120.dp)) {
                    PhotoTile(api, sg.photo) { MediaViewerState.openList(viewable, viewable.indexOfFirst { it.key == "gp:" + sg.photo.uri }) }
                    Text(sg.reason.substringAfter(" · "), style = MaterialTheme.typography.labelSmall, maxLines = 2)
                    Row {
                        TextButton(onClick = { scope.launch { runCatching { api.gphotosDecide(sg.photo.uri, personId, true) }; reload++ } }) { Text("Accept") }
                        TextButton(onClick = { scope.launch { runCatching { api.gphotosDecide(sg.photo.uri, personId, false) }; reload++ } }) { Text("Not right") }
                    }
                }
            }
        }
    }
}

/** In the viewer, under a phone photo nobody is tagged in: who may be in it, with Accept and Not right. */
@Composable
fun PhotoSuggestionsRow(api: Api, uri: String) {
    var reload by remember { mutableStateOf(0) }
    val list by produceState<List<GPhotosSuggestion>>(emptyList(), uri, reload) {
        value = runCatching { api.gphotosSuggestions(uri = uri) }.getOrDefault(emptyList())
    }
    val scope = androidx.compose.runtime.rememberCoroutineScope()
    for (sg in list) {
        Row(Modifier.padding(horizontal = 12.dp), verticalAlignment = Alignment.CenterVertically) {
            Text(sg.reason, color = androidx.compose.ui.graphics.Color.White, style = MaterialTheme.typography.labelMedium,
                modifier = Modifier.weight(1f))
            TextButton(onClick = { scope.launch { runCatching { api.gphotosDecide(uri, sg.personId, true) }; reload++ } }) {
                Text("Accept", color = androidx.compose.ui.graphics.Color.White)
            }
            TextButton(onClick = { scope.launch { runCatching { api.gphotosDecide(uri, sg.personId, false) }; reload++ } }) {
                Text("Not right", color = androidx.compose.ui.graphics.Color.White)
            }
        }
    }
}
