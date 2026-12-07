package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

/** How a file moves (chat-networks.md "Animated emoji and stickers"). */
class AnimatedEmojiTest {
    private fun bytes(vararg b: Int) = ByteArray(b.size) { b[it].toByte() }
    private fun ascii(s: String) = s.encodeToByteArray()

    @Test
    fun mimeDecidesFirst() {
        assertEquals(MotionKind.Lottie, motionKindOf("application/x-tgsticker", null))
        assertEquals(MotionKind.Lottie, motionKindOf("application/json", null))
        assertEquals(MotionKind.Video, motionKindOf("video/webm", null))
        assertEquals(MotionKind.Still, motionKindOf("image/png", null))
    }

    @Test
    fun headerDecidesWithoutMime() {
        assertEquals(MotionKind.Lottie, motionKindOf("", bytes(0x1F, 0x8B, 0x08)), "a TGS is gzip")
        assertEquals(MotionKind.Lottie, motionKindOf("", ascii("{\"v\":\"5.5.2\"")))
        assertEquals(MotionKind.AnimatedImage, motionKindOf("", ascii("GIF89a")))
        assertEquals(MotionKind.Video, motionKindOf("", bytes(0x1A, 0x45, 0xDF, 0xA3)))
        val webp = ascii("RIFF") + bytes(0, 0, 0, 0) + ascii("WEBPVP8X") + bytes(0, 0, 0, 0)
        assertEquals(MotionKind.AnimatedImage, motionKindOf("", webp + bytes(0x02)))
        assertEquals(MotionKind.Still, motionKindOf("", webp + bytes(0x10)), "a still WebP with alpha")
        assertEquals(MotionKind.Still, motionKindOf("", bytes(0x89, 0x50, 0x4E, 0x47)))
        assertEquals(MotionKind.Still, motionKindOf("", null))
    }
}
