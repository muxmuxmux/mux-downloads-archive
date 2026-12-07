package io.most.shared

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import androidx.activity.compose.BackHandler
import androidx.activity.compose.PredictiveBackHandler
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap

actual fun decodeImage(bytes: ByteArray): ImageBitmap? =
    BitmapFactory.decodeByteArray(bytes, 0, bytes.size)?.asImageBitmap()

actual fun loadImageFile(path: String, maxSize: Int): ImageBitmap? {
    if (isContentUri(path)) return loadContentThumbnail(path, maxSize, video = false)
    return loadSampledImage(maxSize) { BitmapFactory.decodeFile(path, it) }
}

internal fun loadSampledImage(maxSize: Int, decode: (BitmapFactory.Options) -> Bitmap?): ImageBitmap? {
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    decode(bounds)
    if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
    var sample = 1
    while (maxOf(bounds.outWidth, bounds.outHeight) / (sample * 2) >= maxSize) sample *= 2
    val opts = BitmapFactory.Options().apply { inSampleSize = sample }
    return decode(opts)?.asImageBitmap()
}

@Composable
actual fun PlatformBackHandler(enabled: Boolean, onBack: () -> Unit) {
    BackHandler(enabled = enabled && LocalScreenActive.current, onBack = onBack)
}

@Composable
actual fun PlatformPredictiveBackHandler(enabled: Boolean, onProgress: (Float) -> Unit, onCancel: () -> Unit, onBack: () -> Unit) {
    PredictiveBackHandler(enabled = enabled) { events ->
        try {
            events.collect { onProgress(it.progress) }
            onBack()
        } catch (e: kotlin.coroutines.cancellation.CancellationException) {
            onCancel()
            throw e
        }
    }
}
