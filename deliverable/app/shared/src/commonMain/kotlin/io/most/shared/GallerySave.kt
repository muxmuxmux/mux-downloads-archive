package io.most.shared

import kotlinx.coroutines.CancellationException

internal data class GalleryExport(val path: String, val mime: String, val name: String, val dateTaken: Long)

internal enum class GallerySave { Saved, AlreadySaved, Unavailable, Failed }

internal suspend fun saveGalleryBatch(
    items: List<ViewerMedia>,
    resolve: suspend (String) -> String?,
    save: suspend (GalleryExport) -> GallerySave,
): String {
    val results = items.map { media ->
        try {
            val path = media.path.ifBlank { resolve(media.blobRef).orEmpty() }
            if (path.isBlank()) GallerySave.Unavailable else save(media.galleryExport(path))
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            GallerySave.Failed
        }
    }
    return buildList {
        add("Saved ${results.count { it == GallerySave.Saved }}")
        for ((status, label) in listOf(
            GallerySave.AlreadySaved to "already saved",
            GallerySave.Unavailable to "unavailable",
            GallerySave.Failed to "failed",
        )) {
            val count = results.count { it == status }
            if (count > 0) add("$count $label")
        }
    }.joinToString(" · ")
}

internal fun ViewerMedia.galleryExport(path: String) =
    GalleryExport(path, mime, name, photo?.taken?.takeIf { it > 0 } ?: ts)
