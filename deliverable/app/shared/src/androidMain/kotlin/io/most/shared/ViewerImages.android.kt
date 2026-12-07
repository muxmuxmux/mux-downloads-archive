package io.most.shared

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.BitmapRegionDecoder
import android.graphics.Matrix
import android.graphics.Rect
import android.media.ExifInterface
import android.net.Uri
import android.os.Build
import android.os.ParcelFileDescriptor
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import java.io.File
import java.io.FileInputStream
import java.io.InputStream

// The media viewer's decoding (ViewerImages.kt): files and MediaStore content URIs alike, sampled to
// the size asked for, turned upright by their EXIF orientation, and in parts for zoomed detail.

private fun openStream(path: String): InputStream? = runCatching {
    if (isContentUri(path)) AndroidContent.context?.contentResolver?.openInputStream(Uri.parse(path))
    else FileInputStream(File(path))
}.getOrNull()

private fun exifRotation(path: String): Int = runCatching {
    openStream(path)?.use { s ->
        when (ExifInterface(s).getAttributeInt(ExifInterface.TAG_ORIENTATION, ExifInterface.ORIENTATION_NORMAL)) {
            ExifInterface.ORIENTATION_ROTATE_90, ExifInterface.ORIENTATION_TRANSPOSE -> 90
            ExifInterface.ORIENTATION_ROTATE_180 -> 180
            ExifInterface.ORIENTATION_ROTATE_270, ExifInterface.ORIENTATION_TRANSVERSE -> 270
            else -> 0
        }
    } ?: 0
}.getOrDefault(0)

private fun upright(bmp: Bitmap, rotation: Int): Bitmap {
    if (rotation == 0) return bmp
    val rotated = Bitmap.createBitmap(bmp, 0, 0, bmp.width, bmp.height, Matrix().apply { postRotate(rotation.toFloat()) }, true)
    if (rotated != bmp) bmp.recycle()
    return rotated
}

actual fun viewerImageInfo(path: String): ViewerImageInfo? {
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    val stream = openStream(path) ?: return null
    // A bounds-only decode fills the options and returns no bitmap.
    stream.use { BitmapFactory.decodeStream(it, null, bounds) }
    if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
    return ViewerImageInfo(bounds.outWidth, bounds.outHeight, exifRotation(path))
}

actual fun decodeViewerImage(path: String, info: ViewerImageInfo, sample: Int): ImageBitmap? = runCatching {
    val opts = BitmapFactory.Options().apply { inSampleSize = sample.coerceAtLeast(1) }
    openStream(path)?.use { BitmapFactory.decodeStream(it, null, opts) }?.let { upright(it, info.rotation).asImageBitmap() }
}.getOrNull()

private class AndroidRegionSource(private val decoder: BitmapRegionDecoder, private val fd: ParcelFileDescriptor?) : ViewerRegionSource {
    private var closed = false

    @Synchronized
    override fun decode(info: ViewerImageInfo, r: SourceRect, sample: Int): ImageBitmap? {
        if (closed) return null
        val raw = rawRect(r, info)
        val rect = Rect(raw.left, raw.top, raw.right, raw.bottom)
        if (!rect.intersect(0, 0, decoder.width, decoder.height)) return null
        return runCatching {
            val bmp = decoder.decodeRegion(rect, BitmapFactory.Options().apply { inSampleSize = sample.coerceAtLeast(1) })
            bmp?.let { upright(it, info.rotation).asImageBitmap() }
        }.getOrNull()
    }

    @Synchronized
    override fun close() {
        if (closed) return
        closed = true
        decoder.recycle()
        runCatching { fd?.close() }
    }
}

actual fun openViewerRegionSource(path: String): ViewerRegionSource? = runCatching {
    if (isContentUri(path)) {
        val fd = AndroidContent.context?.contentResolver?.openFileDescriptor(Uri.parse(path), "r") ?: return null
        val decoder = try {
            if (Build.VERSION.SDK_INT >= 31) BitmapRegionDecoder.newInstance(fd)
            else @Suppress("DEPRECATION") BitmapRegionDecoder.newInstance(fd.fileDescriptor, false)
        } catch (e: Exception) { fd.close(); throw e }
        AndroidRegionSource(decoder, fd)
    } else {
        val decoder = if (Build.VERSION.SDK_INT >= 31) BitmapRegionDecoder.newInstance(path)
            else @Suppress("DEPRECATION") BitmapRegionDecoder.newInstance(path, false)
        decoder?.let { AndroidRegionSource(it, null) }
    }
}.getOrNull()
