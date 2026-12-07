package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
internal data class ComparisonPhotoPage(
    val enabled: Boolean = false,
    val photos: List<GPhotosPersonPhoto> = emptyList(),
    val total: Int = 0,
    @SerialName("next_cursor") val nextCursor: String = "",
    val cells: List<GPhotosMapCell> = emptyList(),
)

internal suspend fun Api.comparisonPhotos(
    profileId: String, ids: List<Long>, preview: Boolean = false, viewport: PhotoCellQuery? = null,
    cells: List<String> = emptyList(), cursor: String = "",
): ComparisonPhotoPage = client.request("people.compare_photos", buildJsonObject {
    put("profile_id", profileId)
    put("person_ids", longs(ids))
    if (preview) put("preview", true)
    if (cells.isNotEmpty()) put("cells", JsonArray(cells.map(::JsonPrimitive)))
    if (cursor.isNotBlank()) put("cursor", cursor)
    viewport?.let {
        put("zoom", it.zoom)
        put("south", it.south)
        put("west", it.west)
        put("north", it.north)
        put("east", it.east)
    }
})

internal val comparisonPhotoEvents = setOf(
    "gphotos.changed", "people.changed", "profiles.changed", "account.changed", "account.removed", "discovery.changed", "graph.changed",
)

@Composable
internal fun ComparisonPhotoCover(api: Api, data: ComparisonPhotoPage, open: () -> Unit) {
    val cover = data.photos.singleOrNull() ?: return
    Row(Modifier.fillMaxWidth().clickable(onClickLabel = "Open shared photos", onClick = open).padding(4.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        TimelineTile(api, cover)
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(photosTitle("", data.total, together = true), style = MaterialTheme.typography.titleMedium)
            val caption = photoCaption(cover)
            if (caption.isNotBlank()) Text(caption, style = MaterialTheme.typography.bodySmall)
        }
    }
}

@Composable
internal fun ComparisonPhotoGallery(api: Api, profileId: String, ids: List<Long>, cells: List<String>, revision: Int, close: () -> Unit) {
    val owner = remember(profileId, ids, cells) { "compare/$profileId/${ids.joinToString(",")}/" }
    val requests = remember(profileId, ids, cells, revision) { mutableStateOf("") }
    var page by remember(profileId, ids, cells, revision) { mutableStateOf<ComparisonPhotoPage?>(null) }
    var retry by remember { mutableIntStateOf(0) }
    var loading by remember { mutableStateOf(true) }
    var failed by remember { mutableStateOf(false) }
    DisposableEffect(owner, revision) {
        onDispose {
            if (MediaViewerState.start?.key?.startsWith(owner) == true) MediaViewerState.close()
        }
    }
    LaunchedEffect(api, profileId, ids, cells, revision, requests.value, retry) {
        val cursor = requests.value
        loading = true
        failed = false
        try {
            val next = api.comparisonPhotos(profileId, ids, cells = cells, cursor = cursor)
            val previous = page?.photos.orEmpty().takeIf { cursor.isNotBlank() }.orEmpty()
            page = next.copy(photos = (previous + next.photos).distinctBy { it.source to it.id })
        } catch (e: Exception) {
            e.rethrowCancellation()
            failed = true
        } finally {
            loading = false
        }
    }
    val photos = page?.photos.orEmpty()
    val days = remember(photos) { groupByDay(photos, 0L) }
    val viewer = remember(photos, owner) {
        viewerPhotos(photos, includeUnavailable = true).map { it.copy(key = owner + it.key) }
    }
    AlertDialog(onDismissRequest = close, title = { Text(page?.let { photosTitle("", it.total, together = true) } ?: "Shared photos") },
        text = {
            LazyColumn(Modifier.fillMaxWidth().heightIn(max = 455.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                itemsIndexed(days, key = { _, day -> day.key }) { _, day ->
                    Text(day.label, style = MaterialTheme.typography.titleSmall)
                    LazyRow(Modifier.padding(top = 4.dp), horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                        itemsIndexed(day.photos) { _, photo ->
                            TimelineTile(api, photo, onOpen = {
                                val index = viewer.indexOfFirst { it.photo == photo }
                                if (index >= 0) MediaViewerState.openList(viewer, index)
                            })
                        }
                    }
                }
                item("photo-page") {
                    when {
                        loading -> LinearProgressIndicator(Modifier.fillMaxWidth())
                        failed -> TextButton(onClick = { retry++ }) { Text("Couldn’t load photos. Retry") }
                        page?.enabled == false -> Text("Google Photos is unavailable in this profile.")
                        photos.isEmpty() -> Text("No shared photos in this selection.")
                        else -> page?.nextCursor?.takeIf(String::isNotBlank)?.let { cursor ->
                            TextButton(onClick = { requests.value = cursor }) { Text("Show more photos") }
                        }
                    }
                }
            }
        }, confirmButton = { TextButton(onClick = close) { Text("Done") } })
}
