package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.*
import kotlin.io.encoding.Base64

@Serializable
private data class ApplePhoto(val id: String, val mediaType: String, val creationMs: Long? = null)

@Serializable
private data class ApplePhotoPage(val assets: List<ApplePhoto> = emptyList(), val nextCursor: String? = null)

@Composable
internal fun ApplePhotosAccountSection(api: Api, nativeState: String?) {
    if (nativeState !in setOf("ready", "catching_up") || !LocalWindowInfo.current.isWindowFocused) return
    val profile = LocalProfiles.current?.activeProfile?.id
    var photos by remember(profile) { mutableStateOf<List<ApplePhoto>>(emptyList()) }
    var next by remember(profile) { mutableStateOf<String?>(null) }
    var busy by remember(profile) { mutableStateOf(false) }
    var failed by remember(profile) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val permits = remember(api) { Semaphore(3) }

    suspend fun load(after: String?) {
        busy = true
        failed = false
        try {
            val page = api.client.request<ApplePhotoPage>("macphotos.list", buildJsonObject {
                put("limit", 36)
                profile?.let { put("profile_id", it) }
                after?.let { put("after", it) }
            })
            photos = if (after == null) page.assets else (photos + page.assets).distinctBy { it.id }
            next = page.nextCursor
        } catch (error: CancellationException) {
            throw error
        } catch (_: Exception) {
            failed = true
        } finally {
            busy = false
        }
    }

    LaunchedEffect(api, profile, nativeState) { load(null) }
    Text("Library", style = MaterialTheme.typography.titleMedium)
    if (busy) LinearProgressIndicator(Modifier.fillMaxWidth())
    if (failed) Text("Could not load Apple Photos", color = MaterialTheme.colorScheme.error)
    if (!busy && !failed && photos.isEmpty()) Text("No indexed items in this profile")
    if (photos.isNotEmpty()) {
        LazyVerticalGrid(
            columns = GridCells.Adaptive(100.dp), modifier = Modifier.fillMaxWidth().height(320.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            items(photos, key = { it.id }) { photo ->
                ApplePhotoTile(api, photo, permits)
            }
        }
    }
    if (next != null || failed) TextButton(enabled = !busy, onClick = { scope.launch { load(next) } }) {
        Text(if (failed) "Retry" else "Load more")
    }
}

@Composable
private fun ApplePhotoTile(api: Api, photo: ApplePhoto, permits: Semaphore) {
    val image by produceState<ImageBitmap?>(null, api, photo.id) {
        value = try {
            permits.withPermit {
                val encoded = api.client.call("desktop.photos.thumbnail", buildJsonObject {
                    put("id", photo.id)
                    put("size", 240)
                }).jsonPrimitive.contentOrNull
                encoded?.let { decodeImage(Base64.decode(it)) }
            }
        } catch (error: CancellationException) {
            throw error
        } catch (_: Exception) {
            null
        }
    }
    Column {
        Box(Modifier.fillMaxWidth().aspectRatio(1f), contentAlignment = Alignment.Center) {
            val preview = image
            if (preview != null) Image(preview, contentDescription = null,
                modifier = Modifier.fillMaxSize(), contentScale = ContentScale.Crop)
            else Icon(Glyphs.Gallery, contentDescription = "Preview unavailable")
        }
        Text(photo.creationMs?.let { friendlyTime(it, MinuteClock.now) } ?: if (photo.mediaType == "video") "Video" else "Photo",
            style = MaterialTheme.typography.labelSmall, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth())
    }
}
