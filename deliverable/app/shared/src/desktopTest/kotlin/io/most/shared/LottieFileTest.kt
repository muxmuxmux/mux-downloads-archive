package io.most.shared

import java.io.File
import java.util.zip.GZIPOutputStream
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

/** TGS and Lottie JSON files (chat-networks.md "Animated emoji and stickers"). */
class LottieFileTest {
    private val json = """{"v":"5.5.2","fr":60,"ip":0,"op":180,"w":512,"h":512,"layers":[]}"""

    @Test
    fun readsTgsAndPlainLottie() {
        val tgs = File.createTempFile("sticker", ".tgs").apply { deleteOnExit() }
        GZIPOutputStream(tgs.outputStream()).use { it.write(json.encodeToByteArray()) }
        assertEquals(json, readLottieJson(tgs.path, MaxLottieBytes))
        assertEquals(MotionKind.Lottie, motionKindOf("", readFileHeader(tgs.path, MotionHeaderBytes)))
        val plain = File.createTempFile("sticker", ".json").apply { deleteOnExit(); writeText(json) }
        assertEquals(json, readLottieJson(plain.path, MaxLottieBytes))
    }

    @Test
    fun refusesOversizedAndNonLottieFiles() {
        val tgs = File.createTempFile("big", ".tgs").apply { deleteOnExit() }
        GZIPOutputStream(tgs.outputStream()).use { it.write(json.encodeToByteArray()) }
        assertNull(readLottieJson(tgs.path, 16), "over the cap once decompressed")
        val png = File.createTempFile("still", ".png").apply { deleteOnExit(); writeBytes(byteArrayOf(0x89.toByte(), 0x50, 0x4E, 0x47)) }
        assertNull(readLottieJson(png.path, MaxLottieBytes))
        assertNull(readLottieJson("/nonexistent/mux-sticker.tgs", MaxLottieBytes))
    }
}
