package io.most.shared

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Matrix
import android.media.ExifInterface
import java.io.File
import java.io.IOException

/** Bakes JPEG orientation into a private chat attachment before its dimensions are read. */
internal fun normalizeOutgoingPhoto(file: File, mime: String) {
    if (!mime.equals("image/jpeg", ignoreCase = true)) return
    try {
        val orientation = ExifInterface(file).getAttributeInt(ExifInterface.TAG_ORIENTATION, ExifInterface.ORIENTATION_NORMAL)
        val values = outgoingJpegTransform(orientation) ?: return
        val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeFile(file.path, options)
        if (options.outMimeType != "image/jpeg" || options.outWidth <= 0 || options.outHeight <= 0) return

        // Decoding and transforming can hold two bitmaps. Sample very large photos before decoding.
        val runtime = Runtime.getRuntime()
        val available = runtime.maxMemory() - (runtime.totalMemory() - runtime.freeMemory())
        val maxPixels = minOf(16_000_000L, available / 16)
        if (maxPixels < 1L) return
        options.inSampleSize = outgoingJpegSample(options.outWidth, options.outHeight, maxPixels)
        options.inJustDecodeBounds = false
        val source = BitmapFactory.decodeFile(file.path, options) ?: return
        try {
            val matrix = Matrix().apply { setValues(values) }
            val upright = Bitmap.createBitmap(source, 0, 0, source.width, source.height, matrix, false)
            try {
                // Replace the scratch copy only after the upright JPEG was completely written.
                val replacement = File.createTempFile("upright-", ".jpg", file.parentFile)
                try {
                    val written = replacement.outputStream().buffered().use {
                        upright.compress(Bitmap.CompressFormat.JPEG, 95, it)
                    }
                    if (written && replacement.length() > 0L) replacement.renameTo(file)
                } finally {
                    replacement.delete()
                }
            } finally {
                if (upright !== source) upright.recycle()
            }
        } finally {
            source.recycle()
        }
    } catch (_: IOException) {
        // Keep the original attachment if metadata or the replacement could not be read or written.
    } catch (_: IllegalArgumentException) {
        // A malformed image may be rejected by the platform decoder or transform.
    } catch (_: OutOfMemoryError) {
        // Native bitmap allocations can still fail after sampling under memory pressure.
    }
}

// Bitmap.createBitmap translates the transformed bounds to the output origin.
internal fun outgoingJpegTransform(orientation: Int): FloatArray? = when (orientation) {
    ExifInterface.ORIENTATION_FLIP_HORIZONTAL -> floatArrayOf(-1f, 0f, 0f, 0f, 1f, 0f, 0f, 0f, 1f)
    ExifInterface.ORIENTATION_ROTATE_180 -> floatArrayOf(-1f, 0f, 0f, 0f, -1f, 0f, 0f, 0f, 1f)
    ExifInterface.ORIENTATION_FLIP_VERTICAL -> floatArrayOf(1f, 0f, 0f, 0f, -1f, 0f, 0f, 0f, 1f)
    ExifInterface.ORIENTATION_TRANSPOSE -> floatArrayOf(0f, 1f, 0f, 1f, 0f, 0f, 0f, 0f, 1f)
    ExifInterface.ORIENTATION_ROTATE_90 -> floatArrayOf(0f, -1f, 0f, 1f, 0f, 0f, 0f, 0f, 1f)
    ExifInterface.ORIENTATION_TRANSVERSE -> floatArrayOf(0f, -1f, 0f, -1f, 0f, 0f, 0f, 0f, 1f)
    ExifInterface.ORIENTATION_ROTATE_270 -> floatArrayOf(0f, 1f, 0f, -1f, 0f, 0f, 0f, 0f, 1f)
    else -> null
}

internal fun outgoingJpegSample(width: Int, height: Int, maxPixels: Long): Int {
    var sample = 1
    while ((width.toLong() + sample - 1) / sample * ((height.toLong() + sample - 1) / sample) > maxPixels) {
        sample *= 2
    }
    return sample
}
