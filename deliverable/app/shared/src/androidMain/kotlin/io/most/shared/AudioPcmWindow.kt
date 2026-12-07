package io.most.shared

import java.nio.ByteBuffer

/**
 * Converts mono input frames to 16 kHz while retaining only the requested output window.
 * Codec buffers can end anywhere inside a resampling interval.
 */
internal class AudioPcmWindow(private val inputRate: Int, private val maxSamples: Int) {
    init {
        require(inputRate > 0 && maxSamples > 0)
    }

    private val lastPosition = (maxSamples - 1L) * inputRate
    private val durationFrames = (maxSamples.toLong() * inputRate + RATE - 1) / RATE
    // Linear interpolation may need the frame just beyond the last output position.
    private val maxFrames = if (inputRate < RATE) maxOf(durationFrames, (lastPosition + RATE - 1) / RATE + 1)
        else durationFrames
    private var output = FloatArray(minOf(RATE, maxSamples))
    private var size = 0
    var framesRead = 0L
        private set
    private var sum = 0f
    private var count = 0
    private var previous = 0f
    private var nextBoundary = inputRate.toLong() / RATE

    val remainingFrames: Long get() = maxFrames - framesRead

    /** Consumes complete interleaved frames, leaving any bytes beyond the requested window unread. */
    fun append(buffer: ByteBuffer, channels: Int, floatPcm: Boolean) {
        require(channels > 0)
        val frames = buffer.remaining() / ((if (floatPcm) 4 else 2) * channels)
        repeat(minOf(frames.toLong(), remainingFrames).toInt()) {
            var mono = 0f
            repeat(channels) { mono += if (floatPcm) buffer.float else buffer.short / 32768f }
            append(mono / channels)
        }
    }

    private fun append(frame: Float) {
        check(remainingFrames > 0)
        framesRead++
        if (inputRate >= RATE) {
            sum += frame
            count++
            if (size < maxSamples && framesRead == nextBoundary) {
                emit(sum / count)
                nextBoundary = (size + 1L) * inputRate / RATE
                sum = 0f
                count = 0
            }
        } else {
            val index = framesRead - 1
            while (size < maxSamples && size.toLong() * inputRate < index * RATE) {
                val fraction = (size.toLong() * inputRate % RATE).toFloat() / RATE
                emit(previous + (frame - previous) * fraction)
            }
            previous = frame
        }
    }

    fun finish(): FloatArray {
        val expected = minOf(maxSamples.toLong(), framesRead * RATE / inputRate).toInt()
        // A short upsampled tail uses its last frame for interpolation past the source.
        while (inputRate < RATE && size < expected) emit(previous)
        return if (expected == output.size) output else output.copyOf(expected)
    }

    private fun emit(sample: Float) {
        if (size == output.size) output = output.copyOf(minOf(maxSamples, size * 2))
        output[size++] = sample
    }

    companion object {
        const val RATE = 16_000
    }
}
