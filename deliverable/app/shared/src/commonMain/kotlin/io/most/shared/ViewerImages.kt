package io.most.shared

import androidx.compose.ui.graphics.ImageBitmap
import kotlin.math.max
import kotlin.math.min

// The media viewer's pictures (views.md "Media viewer"): a picture is decoded at the screen's size,
// never at its full size, and sharper detail is decoded for the visible part only once the user
// zooms past what that copy holds. The sizes are worked out here; the decoding is the platform's.

/** The most pixels one decoded copy may hold (about 48 MB as ARGB), so a 50 MP photo never runs out of memory. */
const val ViewerMaxPixels = 12_000_000L

/** A picture's stored size and the clockwise rotation its EXIF orientation asks for (0, 90, 180, 270). */
data class ViewerImageInfo(val rawWidth: Int, val rawHeight: Int, val rotation: Int = 0) {
    /** The size as shown, upright. */
    val width: Int get() = if (rotation % 180 == 0) rawWidth else rawHeight
    val height: Int get() = if (rotation % 180 == 0) rawHeight else rawWidth
}

/** A rectangle of a picture in its pixels, right and bottom exclusive. */
data class SourceRect(val left: Int, val top: Int, val right: Int, val bottom: Int) {
    val width: Int get() = right - left
    val height: Int get() = bottom - top
    fun contains(o: SourceRect): Boolean = o.left >= left && o.top >= top && o.right <= right && o.bottom <= bottom
}

/** How much a picture of [imgW]×[imgH] is scaled to fit a [viewW]×[viewH] screen. */
fun fitScale(imgW: Int, imgH: Int, viewW: Int, viewH: Int): Float =
    if (imgW <= 0 || imgH <= 0 || viewW <= 0 || viewH <= 0) 1f else min(viewW.toFloat() / imgW, viewH.toFloat() / imgH)

/**
 * The sample size (a power of two, BitmapFactory's inSampleSize) that decodes a [srcW]×[srcH]
 * picture no smaller than it shows fitted on a [viewW]×[viewH] screen, and within [maxPixels].
 */
fun fitSampleSize(srcW: Int, srcH: Int, viewW: Int, viewH: Int, maxPixels: Long = ViewerMaxPixels): Int {
    if (srcW <= 0 || srcH <= 0) return 1
    var s = 1
    if (viewW > 0 && viewH > 0) {
        val fit = fitScale(srcW, srcH, viewW, viewH)
        // Halving once more must still leave at least the fitted size.
        while (fit * s * 2 <= 1f) s *= 2
    }
    while ((srcW / s).toLong() * (srcH / s) > maxPixels) s *= 2
    return s
}

/** The sample for detail shown at [shown] screen pixels per picture pixel: the coarsest that is still sharp. */
fun detailSampleSize(shown: Float): Int {
    if (shown <= 0f) return 1
    var s = 1
    while (shown * s * 2 <= 1f) s *= 2
    return s
}

/**
 * Whether a copy decoded at [baseSample] looks soft at [shown] screen pixels per picture pixel:
 * it is stretched by more than a tenth, and a finer sample exists.
 */
fun needsDetail(baseSample: Int, shown: Float): Boolean = baseSample > 1 && shown * baseSample > 1.1f

/**
 * The part of an [imgW]×[imgH] picture visible on a [viewW]×[viewH] screen, the picture fitted and
 * centred, then scaled by [scale] around the centre and moved by [offsetX], [offsetY] (the viewer's
 * graphics layer). Null when nothing of it is visible.
 */
fun visibleSourceRect(imgW: Int, imgH: Int, viewW: Int, viewH: Int, scale: Float, offsetX: Float, offsetY: Float): SourceRect? {
    if (imgW <= 0 || imgH <= 0 || viewW <= 0 || viewH <= 0 || scale <= 0f) return null
    val fit = fitScale(imgW, imgH, viewW, viewH)
    val cx = viewW / 2f
    val cy = viewH / 2f
    // A screen point back to the picture: undo the layer, then the fitting.
    fun x(sx: Float) = ((sx - cx - offsetX) / scale + imgW * fit / 2f) / fit
    fun y(sy: Float) = ((sy - cy - offsetY) / scale + imgH * fit / 2f) / fit
    val l = x(0f).toInt().coerceIn(0, imgW)
    val t = y(0f).toInt().coerceIn(0, imgH)
    val r = kotlin.math.ceil(x(viewW.toFloat())).toInt().coerceIn(0, imgW)
    val b = kotlin.math.ceil(y(viewH.toFloat())).toInt().coerceIn(0, imgH)
    return if (r <= l || b <= t) null else SourceRect(l, t, r, b)
}

/** [r] grown by [fraction] of its size on each side, within the picture, so small pans need no new decode. */
fun expandRect(r: SourceRect, fraction: Float, imgW: Int, imgH: Int): SourceRect {
    val dx = (r.width * fraction).toInt()
    val dy = (r.height * fraction).toInt()
    return SourceRect(max(0, r.left - dx), max(0, r.top - dy), min(imgW, r.right + dx), min(imgH, r.bottom + dy))
}

/** The sample for decoding [r] at [sample], coarser when the region would exceed [maxPixels]. */
fun cappedSample(r: SourceRect, sample: Int, maxPixels: Long = ViewerMaxPixels): Int {
    var s = max(1, sample)
    while ((r.width / s).toLong() * (r.height / s) > maxPixels) s *= 2
    return s
}

/** An upright rectangle in the stored picture's pixels, before its EXIF rotation. */
fun rawRect(r: SourceRect, info: ViewerImageInfo): SourceRect {
    val w = info.rawWidth
    val h = info.rawHeight
    return when (info.rotation) {
        90 -> SourceRect(r.top, h - r.right, r.bottom, h - r.left)
        180 -> SourceRect(w - r.right, h - r.bottom, w - r.left, h - r.top)
        270 -> SourceRect(w - r.bottom, r.left, w - r.top, r.right)
        else -> r
    }
}

/** A picture's size and EXIF rotation, by its file path or content URI; null when it can't be read. */
expect fun viewerImageInfo(path: String): ViewerImageInfo?

/** The whole picture decoded at [sample] and turned upright. */
expect fun decodeViewerImage(path: String, info: ViewerImageInfo, sample: Int): ImageBitmap?

/** Decodes parts of one picture at full detail (tiled decoding), until closed. */
interface ViewerRegionSource {
    /** The upright rectangle [r] of the picture, decoded at [sample] and turned upright. */
    fun decode(info: ViewerImageInfo, r: SourceRect, sample: Int): ImageBitmap?
    fun close()
}

/** A region decoder for the picture, or null when its format can't be decoded in parts. */
expect fun openViewerRegionSource(path: String): ViewerRegionSource?
