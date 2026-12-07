package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.put

// The rail's Photos view and an individual photo timeline (google-photos.md "Photos with a person").
// The imported index supplies metadata. MediaStore supplies thumbnails for local matches.

@Serializable
data class GPhotosPersonRow(val personId: Long = 0, val name: String = "", val avatar: String = "", val photos: Int = 0,
    val first: Long = 0, val last: Long = 0, val topPlace: String = "")

@Serializable
private data class GPhotosPeopleList(val people: List<GPhotosPersonRow> = emptyList())

suspend fun Api.gphotosPeople(sort: String = ""): List<GPhotosPersonRow> =
    client.request<GPhotosPeopleList>("gphotos.people", buildJsonObject { put("sort", sort) }).people

private val monthShort = listOf("Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec")

private fun monthLabel(ms: Long): String = localParts(ms).let { "${monthShort[it.month - 1]} ${it.year}" }

/** One day of a person's photos: "Vienna · 3 Aug 2026", its photos, and the others tagged that day. */
data class PhotoDay(val key: String, val label: String, val photos: List<GPhotosPersonPhoto>, val others: List<GPhotosPhotoPerson>)

/**
 * Groups a person's photos (newest first) by day, newest day first: each day is headed with its
 * most frequent place and its date, and lists everyone else tagged that day once.
 */
fun groupByDay(photos: List<GPhotosPersonPhoto>, personId: Long): List<PhotoDay> {
    val days = LinkedHashMap<String, MutableList<GPhotosPersonPhoto>>()
    for (p in photos) {
        val date = p.taken.takeIf { it > 0 }?.let { localParts(it) }
        val key = date?.let { "${it.year}-${it.month}-${it.day}" } ?: "undated"
        days.getOrPut(key) { mutableListOf() }.add(p)
    }
    return days.map { (key, list) ->
        val place = list.map { it.city }.filter { it.isNotBlank() }.groupingBy { it }.eachCount().maxByOrNull { it.value }?.key
        val others = list.flatMap { it.people }.filter { it.id != personId }.distinctBy { it.id }
        val label = listOfNotNull(place, photoCaptureDate(list.first().taken)).joinToString(" · ").ifBlank { "Date unknown" }
        PhotoDay(key, label, list, others)
    }
}

/** A row's line: "34 photos · Mar 2015 – Aug 2026 · Vienna". */
fun personRowLine(r: GPhotosPersonRow): String = listOfNotNull(
    if (r.photos == 1) "1 photo" else "${r.photos} photos",
    if (r.first > 0) listOf(monthLabel(r.first), monthLabel(r.last)).distinct().joinToString(" – ") else null,
    r.topPlace.ifBlank { null },
).joinToString(" · ")

private const val PhotoPreviewCount = 5
private const val PhotoPageSize = 5000

/** The Photos view in the hub (views.md "Channel rail"). */
@Composable
internal fun PhotosHubContent(
    api: Api, stats: GPhotosStats?, onOpenProfile: (Long) -> Unit, onOpenPhotos: (Long, String) -> Unit,
) {
    var sort by rememberSaveable { mutableStateOf("") }
    var revision by remember { mutableStateOf(0) }
    var retry by remember { mutableStateOf(0) }
    val mediaAccess by GPhotosHook.mediaAccess.collectAsState()
    LaunchedEffect(api) {
        api.client.events.collect { e ->
            if (e.type() == "people.changed" ||
                e.type() == "gphotos.changed" && (e["matched"] as? JsonPrimitive)?.booleanOrNull == true) revision++
        }
    }
    val people by produceState<Result<List<GPhotosPersonRow>>?>(null, api, sort, stats?.people, stats?.photos, revision, retry) {
        value = try { Result.success(api.gphotosPeople(sort)) }
        catch (e: Exception) { e.rethrowCancellation(); Result.failure(e) }
    }
    val list = people?.getOrNull()
    val listState = rememberLazyListState()

    LazyColumn(Modifier.fillMaxSize(), state = listState) {
        item(key = "sort") {
            Row(Modifier.horizontalScroll(rememberScrollState()).padding(horizontal = 12.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                for ((key, label) in listOf("" to "Most photos", "recent" to "Recent", "name" to "Name")) {
                    FilterChip(selected = sort == key, onClick = { sort = key }, label = { Text(label) })
                }
            }
        }
        if (!mediaAccess && GPhotosHook.matchPhotos != null && !list.isNullOrEmpty()) item(key = "access") {
            Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp), verticalAlignment = Alignment.CenterVertically) {
                Text("Allow photo access to see photos on this phone.", style = MaterialTheme.typography.bodySmall,
                    modifier = Modifier.weight(1f))
                TextButton(onClick = { GPhotosHook.matchPhotos?.invoke() }) { Text("Allow photo access") }
            }
        }
        when {
            people == null -> item(key = "loading") { LinearProgressIndicator(Modifier.fillMaxWidth()) }
            people?.isFailure == true -> item(key = "retry") {
                TextButton(onClick = { retry++ }) { Text("Couldn't load photos. Retry") }
            }
            list.isNullOrEmpty() -> item(key = "empty") {
                Text("No people in Photos yet. Name people in Google Photos, then import a Takeout export in Settings.",
                    modifier = Modifier.padding(16.dp))
            }
        }
        for (person in list.orEmpty()) {
            item(key = "person:${person.personId}") {
                if (person != list?.firstOrNull()) HorizontalDivider(Modifier.padding(horizontal = 16.dp))
                Row(Modifier.fillMaxWidth().clickable(onClickLabel = "Open ${person.name}'s profile") {
                    onOpenProfile(person.personId)
                }.padding(horizontal = 16.dp, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                    Avatar(person.name, GPhotosNetwork, person.avatar, api, size = 42)
                    Spacer(Modifier.width(12.dp))
                    Column(Modifier.weight(1f)) {
                        Text(person.name, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        Text(personRowLine(person), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                            maxLines = 2, overflow = TextOverflow.Ellipsis)
                    }
                }
                PhotoPreview(api, person, stats, revision, onOpen = { onOpenPhotos(person.personId, person.name) })
            }
        }
    }
}

@Composable
private fun PhotoPreview(api: Api, person: GPhotosPersonRow, stats: GPhotosStats?, revision: Int, onOpen: () -> Unit) {
    val photos by produceState<List<GPhotosPersonPhoto>>(emptyList(), api, person.personId, stats?.photos, revision) {
        value = try { api.gphotosPersonPhotos(person.personId, limit = PhotoPreviewCount).photos }
        catch (e: Exception) { e.rethrowCancellation(); emptyList() }
    }
    Column(Modifier.fillMaxWidth().heightIn(min = 48.dp)
        .clickable(role = Role.Button, onClickLabel = "View photos with ${person.name}", onClick = onOpen)
        .padding(start = 16.dp, end = 16.dp, bottom = 8.dp)) {
        if (photos.isNotEmpty()) Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            for (photo in photos) TimelineTile(api, photo,
                modifier = Modifier.weight(1f, fill = false).widthIn(max = 76.dp).aspectRatio(1f), preview = true)
        }
        Text("View photos", style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary,
            modifier = Modifier.padding(top = 5.dp, bottom = 3.dp))
    }
}

/**
 * A person's photo timeline: their photos by day, newest first (photos are browsed back in time,
 * unlike a chat), each day headed with its place and date and the others tagged that day.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun GPhotosTimelineScreen(api: Api, personId: Long, name: String, onBack: () -> Unit, onOpenProfile: (Long) -> Unit) {
    var limit by rememberSaveable(personId) { mutableStateOf(PhotoPageSize) }
    var retry by remember { mutableStateOf(0) }
    var data by remember(personId) { mutableStateOf<GPhotosPersonPhotos?>(null) }
    var loading by remember(personId) { mutableStateOf(true) }
    var failed by remember(personId) { mutableStateOf(false) }
    LaunchedEffect(api, personId, limit, retry) {
        loading = true
        failed = false
        try {
            data = api.gphotosPersonPhotos(personId, limit = limit)
        } catch (e: Exception) {
            e.rethrowCancellation()
            failed = true
        } finally {
            loading = false
        }
    }
    val photos = data?.photos.orEmpty()
    val viewable = remember(photos) { viewerPhotos(photos, includeUnavailable = true) }
    val days = remember(photos, personId) { groupByDay(photos, personId) }
    Scaffold(topBar = {
        TopAppBar(title = { Text("Photos with ${name.substringBefore(' ')}") }, navigationIcon = {
            IconButton(onClick = onBack) { Icon(Glyphs.Back, contentDescription = "Back", modifier = Modifier.size(22.dp)) }
        })
    }) { padding ->
        LazyColumn(Modifier.padding(padding).fillMaxSize()) {
            items(days, key = { it.key }) { day -> PhotoGalleryDay(api, day, viewable, onOpenProfile) }
            item(key = "load-photos") {
                when {
                    loading -> LinearProgressIndicator(Modifier.fillMaxWidth())
                    failed -> TextButton(onClick = { retry++ }) { Text("Couldn't load photos. Retry") }
                    photos.isEmpty() -> Text("No photos for this person.", modifier = Modifier.padding(16.dp))
                    photos.size < (data?.total ?: 0) -> TextButton(onClick = { limit += PhotoPageSize }) { Text("Show more photos") }
                }
            }
        }
    }
}

@Composable
private fun PhotoGalleryDay(api: Api, day: PhotoDay, viewable: List<ViewerMedia>, onOpenProfile: (Long) -> Unit) {
    Column(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 8.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(day.label, style = MaterialTheme.typography.titleSmall, modifier = Modifier.weight(1f))
            for (o in day.others.take(6)) {
                Box(Modifier.padding(start = 2.dp).clickable { onOpenProfile(o.id) }) { Avatar(o.name, "", o.avatar, api, size = 22) }
            }
        }
        LazyRow(Modifier.padding(top = 6.dp), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            items(day.photos) { photo ->
                TimelineTile(api, photo, onOpen = {
                    val index = viewable.indexOfFirst { it.photo == photo }
                    if (index >= 0) MediaViewerState.openList(viewable, index)
                })
            }
        }
    }
}

@Composable
internal fun TimelineTile(
    api: Api, p: GPhotosPersonPhoto, modifier: Modifier = Modifier.size(104.dp), preview: Boolean = false,
    onOpen: (() -> Unit)? = null,
) {
    val base = modifier.clip(RoundedCornerShape(6.dp)).background(MaterialTheme.colorScheme.surfaceVariant)
    val tile = if (onOpen != null) base.clickable(onClickLabel = "View photo details", onClick = onOpen) else base
    val image by produceState<ImageBitmap?>(null, p.uri, preview) {
        value = photoTileBitmap(api, p.uri, if (preview) 192 else 288)
    }
    Box(tile, contentAlignment = Alignment.Center) {
        val bitmap = image
        if (bitmap != null) {
            Image(bitmap, contentDescription = if (preview) null else photoCaption(p),
                contentScale = ContentScale.Crop, modifier = Modifier.fillMaxSize())
        } else {
            val others = if (!preview && p.people.size > 1) "\n" + p.people.joinToString(", ") { it.name.substringBefore(' ') } else ""
            Text(photoCaption(p).ifBlank { "Photo details" } + others, style = MaterialTheme.typography.labelSmall, textAlign = TextAlign.Center,
                color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = if (preview) 3 else Int.MAX_VALUE,
                overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(6.dp))
        }
    }
}
