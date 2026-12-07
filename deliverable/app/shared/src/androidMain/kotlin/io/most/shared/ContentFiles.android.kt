package io.most.shared

import android.content.Context
import android.media.MediaMetadataRetriever
import android.net.Uri
import android.util.Size
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap

// Files referenced by a content URI instead of a stored copy: Quick Share arrivals (nearby-share.md).
// The media functions take such a URI wherever they take a path.

/** The application context, set by the app at start, for reading content URIs outside composition. */
object AndroidContent {
    @Volatile var context: Context? = null
}

fun isContentUri(path: String): Boolean = path.startsWith("content://")

/** A thumbnail of a picture or video by its content URI, at most [maxSize] on its long side. */
fun loadContentThumbnail(uri: String, maxSize: Int, video: Boolean): ImageBitmap? {
    val ctx = AndroidContent.context ?: return null
    val u = Uri.parse(uri)
    runCatching { ctx.contentResolver.loadThumbnail(u, Size(maxSize, maxSize), null) }.getOrNull()?.let { return it.asImageBitmap() }
    if (!video) return null
    return runCatching {
        val r = MediaMetadataRetriever()
        try {
            r.setDataSource(ctx, u)
            r.getScaledFrameAtTime(0, MediaMetadataRetriever.OPTION_CLOSEST_SYNC, maxSize, maxSize)?.asImageBitmap()
        } finally {
            r.release()
        }
    }.getOrNull()
}
