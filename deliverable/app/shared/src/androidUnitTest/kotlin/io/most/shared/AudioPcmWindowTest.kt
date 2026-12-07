package io.most.shared

import java.nio.ByteBuffer
import kotlin.test.Test
import kotlin.test.assertContentEquals
import kotlin.test.assertEquals

class AudioPcmWindowTest {
    @Test
    fun longStereoAudioStopsAtBothVoiceLimitsWithoutReadingTheRest() {
        for (seconds in listOf(120, 180)) {
            val rate = 48_000
            val channels = 2
            val framesPerBuffer = 4096
            // Model the decoder buffers of a 45-minute video without storing its raw PCM.
            val totalFrames = rate * 45 * 60L
            val buffer = ByteBuffer.allocate(framesPerBuffer * channels * 2)
            repeat(framesPerBuffer) { buffer.putShort(8192); buffer.putShort(24576) }
            val window = AudioPcmWindow(rate, seconds * AudioPcmWindow.RATE)
            var suppliedFrames = 0L
            while (window.remainingFrames > 0 && suppliedFrames < totalFrames) {
                buffer.rewind()
                window.append(buffer, channels, floatPcm = false)
                suppliedFrames += framesPerBuffer
            }
            val result = window.finish()
            assertEquals(0L, window.remainingFrames)
            assertEquals(seconds * rate.toLong(), window.framesRead)
            assertEquals((seconds * rate % framesPerBuffer) * channels * 2, buffer.position())
            assertEquals(seconds * AudioPcmWindow.RATE, result.size)
            assertEquals(0.5f, result.first())
            assertEquals(0.5f, result.last())
        }
    }

    @Test
    fun resamplingSpansBuffersAndDiscardsAnIncompleteDownsampleInterval() {
        val window = AudioPcmWindow(44_100, 16_000)
        window.append(floatBuffer(0f), 1, floatPcm = true)
        window.append(floatBuffer(0.5f, 0.25f, 0.5f, 0.75f, 0.9f), 1, floatPcm = true)
        assertContentEquals(floatArrayOf(0.25f, 0.5f), window.finish())
    }

    @Test
    fun upsamplingReadsTheNeighborWhenTheWindowEndsBetweenFrames() {
        val window = AudioPcmWindow(8_000, 2)
        val buffer = floatBuffer(0.25f, 0.75f, 1f)
        window.append(buffer, 1, floatPcm = true)
        assertContentEquals(floatArrayOf(0.25f, 0.5f), window.finish())
        assertEquals(8, buffer.position())

        val short = AudioPcmWindow(8_000, 20)
        short.append(floatBuffer(0.3f), 1, floatPcm = true)
        assertContentEquals(floatArrayOf(0.3f, 0.3f), short.finish())
    }

    @Test
    fun emptyAndNativeRateAudioNeedNoExtrapolation() {
        val window = AudioPcmWindow(16_000, 2)
        assertContentEquals(floatArrayOf(), window.finish())
        val buffer = floatBuffer(0.25f, -0.5f, 1f)
        window.append(buffer, 1, floatPcm = true)
        assertContentEquals(floatArrayOf(0.25f, -0.5f), window.finish())
        assertEquals(8, buffer.position())
    }

    private fun floatBuffer(vararg values: Float): ByteBuffer =
        ByteBuffer.allocate(values.size * 4).also { buffer ->
            values.forEach { buffer.putFloat(it) }
            buffer.flip()
        }
}
