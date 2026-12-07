package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.ImageBitmap

// The platform side of the media viewer and document previews (views.md "Media viewer",
// "Attachments and emoji").

/** The photo viewer has a fixed edge-to-edge canvas, with bars controlled by its own window. */
@Composable
expect fun ViewerDialog(
    edgeToEdge: Boolean,
    hideSystemBars: Boolean,
    onDismiss: () -> Unit,
    content: @Composable () -> Unit,
)

/** Exports readable media to the platform's gallery destination. */
@Composable
internal expect fun rememberGallerySaver(): suspend (GalleryExport) -> GallerySave

/** Plays an animated picture (GIF, animated WebP sticker) or a looping silent video, fitted. */
@Composable
expect fun AnimatedMedia(path: String, isVideo: Boolean, modifier: Modifier)

/** Plays a video with the platform's controls, fitted. */
@Composable
internal expect fun VideoPlayer(
    path: String, modifier: Modifier, onPlayback: ((Boolean) -> Unit)? = null,
    photoPlayback: PhotoVideoPlayback? = null,
    waitForFirstFrame: Boolean = false,
    onPresented: (() -> Unit)? = null,
    playing: Boolean = true,
    onPlayerError: ((Int, Int) -> Unit)? = null,
    onProgress: ((positionMs: Long, durationMs: Long) -> Unit)? = null,
    onEnded: (() -> Unit)? = null,
)

/** The number of pages of a PDF, or 0 when it cannot be read. */
expect fun pdfPageCount(path: String): Int

/** One PDF page rendered [width] pixels wide on white, or null. */
expect fun renderPdfPage(path: String, index: Int, width: Int): ImageBitmap?

/** The size of a file in bytes, or 0. */
expect fun fileSizeOf(path: String): Long


internal enum class StoryVideoFailure {
    NoBlob, CacheLookup, CacheLookupTimeout, NativePlayer, FirstFrameTimeout,
}

/** What the story viewer does when a video has shown no frame in time (graph.md "Stories and statuses"). */
internal enum class StoryVideoStall { Retry, Unavailable }

/**
 * The x and y scale that fits a video of [videoW]×[videoH] inside a [viewW]×[viewH] view that
 * stretches it to fill, centred and keeping its aspect ratio.
 */
internal fun storyVideoFitScale(viewW: Int, viewH: Int, videoW: Int, videoH: Int): Pair<Float, Float> {
    if (viewW <= 0 || viewH <= 0 || videoW <= 0 || videoH <= 0) return 1f to 1f
    val scale = minOf(viewW.toFloat() / videoW, viewH.toFloat() / videoH)
    return videoW * scale / viewW to videoH * scale / viewH
}

/** A silent stall restarts the player once; a player error or a second silent stall is final. */
internal fun storyVideoStall(attempt: Int, playerError: Boolean): StoryVideoStall =
    if (!playerError && attempt == 0) StoryVideoStall.Retry else StoryVideoStall.Unavailable

internal expect suspend fun logStoryVideoFailure(
    stage: StoryVideoFailure, path: String?, mime: String, what: Int?, extra: Int?,
)
