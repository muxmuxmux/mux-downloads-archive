package io.most.shared

import android.media.MediaExtractor
import android.media.MediaFormat
import android.util.Log
import java.io.DataInputStream
import java.io.File
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

internal actual suspend fun logStoryVideoFailure(
    stage: StoryVideoFailure, path: String?, mime: String, what: Int?, extra: Int?,
) = withContext(Dispatchers.IO) {
    val file = path?.let(::File)
    val cache = when {
        file == null -> "unresolved"
        !file.exists() -> "missing"
        !file.isFile || !file.canRead() -> "unreadable"
        file.length() == 0L -> "empty"
        else -> "readable"
    }
    val size = when (file?.takeIf { it.isFile }?.length()) {
        null -> "unknown"
        0L -> "empty"
        in 1L until 64L * 1024 -> "under_64k"
        in 64L * 1024 until 1024L * 1024 -> "64k_to_1m"
        in 1024L * 1024 until 16L * 1024 * 1024 -> "1m_to_16m"
        else -> "16m_or_more"
    }
    val localMedia = file?.takeIf { cache == "readable" }
    val container = localMedia?.let(::storyContainerClass) ?: "unknown"
    val codec = localMedia?.let(::storyCodecClass) ?: "unknown"
    val mimeClass = when (mime.substringBefore(';').trim().lowercase()) {
        "video/mp4" -> "mp4"
        "video/quicktime" -> "quicktime"
        "video/webm" -> "webm"
        "video/3gpp" -> "3gpp"
        "application/octet-stream" -> "octet_stream"
        "" -> "unknown"
        else -> "other"
    }
    val downloadStage = when (stage) {
        StoryVideoFailure.NoBlob -> "no_local_reference"
        StoryVideoFailure.CacheLookup, StoryVideoFailure.CacheLookupTimeout -> "local_lookup"
        StoryVideoFailure.NativePlayer, StoryVideoFailure.FirstFrameTimeout -> "local_path_resolved"
    }
    Log.w(
        "MuxStory",
        "stage=${stage.name} download_stage=$downloadStage cache=$cache size=$size " +
            "mime=$mimeClass container=$container codec=$codec what=${what ?: "none"} extra=${extra ?: "none"}",
    )
    Unit
}

private fun storyContainerClass(file: File): String = runCatching {
    val header = ByteArray(12)
    DataInputStream(file.inputStream()).use { it.readFully(header) }
    when {
        String(header, 4, 4, Charsets.US_ASCII) == "ftyp" -> "iso_bmff"
        header.copyOfRange(0, 4).contentEquals(byteArrayOf(0x1a, 0x45, 0xdf.toByte(), 0xa3.toByte())) -> "ebml"
        String(header, 0, 4, Charsets.US_ASCII) == "RIFF" &&
            String(header, 8, 4, Charsets.US_ASCII) == "AVI " -> "avi"
        else -> "other"
    }
}.getOrDefault("unknown")

private fun storyCodecClass(file: File): String = runCatching {
    val extractor = MediaExtractor()
    try {
        file.inputStream().use { stream ->
            extractor.setDataSource(stream.fd)
            for (index in 0 until extractor.trackCount) {
                val codec = extractor.getTrackFormat(index).getString(MediaFormat.KEY_MIME)
                when (codec) {
                    "video/avc" -> return "h264"
                    "video/hevc" -> return "hevc"
                    "video/x-vnd.on2.vp8" -> return "vp8"
                    "video/x-vnd.on2.vp9" -> return "vp9"
                    "video/av01" -> return "av1"
                    "video/mp4v-es" -> return "mpeg4"
                    "video/3gpp" -> return "h263"
                }
                if (codec?.startsWith("video/") == true) return "other"
            }
        }
        "unknown"
    } finally {
        extractor.release()
    }
}.getOrDefault("unknown")
