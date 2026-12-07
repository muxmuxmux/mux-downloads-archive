package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.graphics.ImageBitmap
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.uuid.ExperimentalUuidApi
import kotlin.uuid.Uuid

internal data class StoryMediaSource(val blobRef: String, val kind: String)

internal fun GraphStory.mediaSource(): StoryMediaSource? =
    StoryMediaSource(blobRef, kind).takeIf { !stub && blobRef.isNotBlank() && (kind == "image" || kind == "video") }

internal data class StoryMedia(
    val path: String?,
    val image: ImageBitmap? = null,
    val lookupFailure: StoryVideoFailure? = null,
)

internal suspend fun resolveStoryMedia(api: Api, source: StoryMediaSource): StoryMedia {
    val lookup = withTimeoutOrNull(8_000) {
        try {
            api.mediaPath("mxc://most.local/${source.blobRef}").orEmpty()
        } catch (e: Exception) {
            e.rethrowCancellation()
            ""
        }
    }
    val path = lookup?.takeIf { it.isNotBlank() }
    if (path == null) {
        return StoryMedia(null, lookupFailure = if (lookup == null) StoryVideoFailure.CacheLookupTimeout else StoryVideoFailure.CacheLookup)
    }
    val image = if (source.kind == "image") withContext(Dispatchers.Default) {
        loadImageUpright(path, 2048) ?: loadImageFile(path, 2048)
    } else null
    return StoryMedia(path, image)
}

internal data class StoryProviderTarget(val key: String, val personId: Long)

internal fun GraphStory.providerPrefetchTarget(): StoryProviderTarget? =
    if (stub && personId > 0 && key.isNotBlank() && (network == "messenger" || network == "instagram"))
        StoryProviderTarget(key, personId) else null

/** Resolving the current stub can free the provider read slot for the next item. */
internal data class StoryMediaInterest(val currentKey: String, val currentIsStub: Boolean, val next: StoryProviderTarget?)

@OptIn(ExperimentalUuidApi::class)
@Composable
internal fun rememberStoryMediaCache(api: Api): StoryMediaCache {
    val profiles = LocalProfiles.current
    val profileId = profiles?.scopeId
    val activeProfile = profiles?.active ?: GlobalProfileId
    val cache = remember(api, profileId, activeProfile) { StoryMediaCache() }
    val foreground by AppForeground.visible.collectAsState()
    val enabled = foreground && profiles?.loaded != false
    LaunchedEffect(cache, enabled) {
        if (!enabled) return@LaunchedEffect
        val viewer = Uuid.random().toString()
        var issued = false
        try {
            snapshotFlow { cache.interest }.collect { interest ->
                if (interest?.next == null && !issued) return@collect
                issued = true
                try {
                    api.client.call("graph.story.prefetch", buildJsonObject {
                        put("viewer", viewer)
                        put("active_profile_id", activeProfile)
                        if (profileId != null) put("profile_id", profileId)
                        if (interest != null) put("current_key", interest.currentKey)
                        interest?.next?.let { next ->
                            put("key", next.key)
                            put("person_id", next.personId)
                        }
                    })
                } catch (e: Exception) {
                    e.rethrowCancellation()
                }
            }
        } finally {
            if (issued) withContext(NonCancellable) {
                runCatching { api.client.call("graph.story.prefetch.cancel", buildJsonObject { put("viewer", viewer) }) }
            }
        }
    }
    return cache
}

/** Keeps only the media the viewer can reach next, without mounting another player. */
internal class StoryMediaCache {
    private val prepared = mutableStateMapOf<StoryMediaSource, StoryMedia>()
    var interest by mutableStateOf<StoryMediaInterest?>(null)

    fun get(source: StoryMediaSource): StoryMedia? = prepared[source]

    fun retain(sources: List<StoryMediaSource>) {
        for (source in prepared.keys.toSet() - sources.toSet()) prepared.remove(source)
    }

    suspend fun prepare(api: Api, sources: List<StoryMediaSource>) {
        for (source in sources) {
            if (source in prepared) continue
            val media = resolveStoryMedia(api, source)
            if (media.path != null && (source.kind == "video" || media.image != null)) prepared[source] = media
        }
    }
}
