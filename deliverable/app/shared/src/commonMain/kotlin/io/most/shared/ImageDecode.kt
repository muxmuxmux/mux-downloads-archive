package io.most.shared

import androidx.compose.ui.graphics.ImageBitmap
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/**
 * [loadImageFile] off the caller's thread. A `produceState` block runs on the main thread, where a
 * decode of a picture or a video frame stalls the frame being drawn.
 */
suspend fun decodeImageFile(path: String, maxSize: Int): ImageBitmap? =
    withContext(Dispatchers.Default) { loadImageFile(path, maxSize) }

/** [loadVideoFrame] off the caller's thread; see [decodeImageFile]. */
suspend fun decodeVideoFrame(path: String, maxSize: Int): ImageBitmap? =
    withContext(Dispatchers.Default) { loadVideoFrame(path, maxSize) }
