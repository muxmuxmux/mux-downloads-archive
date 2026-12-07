package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.ContentScale
import io.github.alexzhirkevich.compottie.Compottie
import io.github.alexzhirkevich.compottie.LottieCompositionCache
import io.github.alexzhirkevich.compottie.LottieCompositionSpec
import io.github.alexzhirkevich.compottie.rememberLottieComposition
import io.github.alexzhirkevich.compottie.rememberLottiePainter

// Animated custom emoji and stickers (chat-networks.md "Animated emoji and stickers").

/** How a media file moves. */
enum class MotionKind { Still, AnimatedImage, Lottie, Video }

/** The largest Lottie JSON played, once decompressed. */
const val MaxLottieBytes = 4 * 1024 * 1024

/** The first bytes of a file, or null when it cannot be read. */
expect fun readFileHeader(path: String, count: Int): ByteArray?

/** A Lottie file's JSON, gunzipped when it is a TGS; null when unreadable or over [maxBytes]. */
expect fun readLottieJson(path: String, maxBytes: Int): String?

/** Whether animations may play: the system's animations are on and Battery Saver is off. */
@Composable
expect fun rememberMotionAllowed(): Boolean

private fun ByteArray.at(i: Int, vararg expected: Int): Boolean =
    size >= i + expected.size && expected.withIndex().all { (k, b) -> (this[i + k].toInt() and 0xFF) == b }

/** Whether a WebP header is an animated WebP (VP8X with the animation flag). */
private fun isAnimatedWebp(h: ByteArray): Boolean =
    h.at(0, 0x52, 0x49, 0x46, 0x46) && h.at(8, 0x57, 0x45, 0x42, 0x50) && h.at(12, 0x56, 0x50, 0x38, 0x58) &&
        h.size > 20 && (h[20].toInt() and 0x02) != 0

/** The motion of a file from its MIME type, else from its first bytes (a reaction carries no type). */
fun motionKindOf(mime: String, header: ByteArray?): MotionKind {
    val m = mime.lowercase()
    when {
        m == "application/x-tgsticker" || m == "application/json" || m == "application/lottie+zip" -> return MotionKind.Lottie
        m.startsWith("video/") -> return MotionKind.Video
    }
    val h = header ?: return MotionKind.Still
    return when {
        h.at(0, 0x1F, 0x8B) -> MotionKind.Lottie
        h.isNotEmpty() && h[0].toInt() == '{'.code -> MotionKind.Lottie
        h.at(0, 0x47, 0x49, 0x46, 0x38) -> MotionKind.AnimatedImage
        isAnimatedWebp(h) -> MotionKind.AnimatedImage
        h.at(0, 0x1A, 0x45, 0xDF, 0xA3) -> MotionKind.Video
        else -> MotionKind.Still
    }
}

/** Bytes enough to tell the kinds apart. */
const val MotionHeaderBytes = 32

/** Decoded Lottie animations kept in memory. */
private val LottieCache = LottieCompositionCache(32)

/**
 * A Lottie animation from a file, looping while [playing], else held on its first frame. [fallback]
 * shows while it loads or when it cannot be decoded.
 */
@Composable
fun LottieMedia(path: String, playing: Boolean, modifier: Modifier, fallback: @Composable () -> Unit = {}) {
    val result = rememberLottieComposition(path, cache = LottieCache) {
        LottieCompositionSpec.JsonString(readLottieJson(path, MaxLottieBytes) ?: error("unreadable Lottie file"))
    }
    val composition = result.value
    if (composition == null) {
        fallback()
        return
    }
    val painter = rememberLottiePainter(composition, isPlaying = playing, iterations = Compottie.IterateForever, enableExpressions = false)
    Image(painter, contentDescription = null, contentScale = ContentScale.Fit, modifier = modifier)
}
