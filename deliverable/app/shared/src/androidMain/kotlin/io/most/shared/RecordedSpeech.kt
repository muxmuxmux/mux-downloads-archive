package io.most.shared

import java.io.File
import java.io.RandomAccessFile
import java.nio.ByteBuffer

/** Disk-backed 16 kHz PCM, with bounded reads and a reusable capture buffer. */
internal class RecordedSpeech(directory: File) {
    private val file = File.createTempFile("talk-", ".pcm", directory)
    private val pcm = try {
        RandomAccessFile(file, "rw")
    } catch (e: Exception) {
        file.delete()
        throw e
    }
    init {
        // Android keeps the open descriptor usable and frees the scratch bytes if the process exits.
        file.delete()
    }

    private val frame = ByteBuffer.allocate(2048)
    var size = 0L
        private set

    fun append(samples: FloatArray) {
        frame.clear()
        for (sample in samples) frame.putShort((sample * 32768).toInt().toShort())
        pcm.seek(size * 2)
        pcm.write(frame.array(), 0, frame.position())
        size += samples.size
    }

    fun read(from: Long, count: Int): FloatArray {
        check(from >= 0 && count >= 0 && from <= size && count <= size - from) { "Recorded audio is missing" }
        val bytes = ByteBuffer.allocate(count * 2)
        pcm.seek(from * 2)
        pcm.readFully(bytes.array())
        return FloatArray(count) { bytes.short / 32768f }
    }

    fun close() {
        try { pcm.close() } finally { file.delete() }
    }
}
