package io.most.shared

import java.nio.file.Files
import kotlin.test.Test
import kotlin.test.assertContentEquals
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith

class RecordedSpeechTest {
    @Test
    fun readsBoundedWindowsAndRetainsEarlierAudioAcrossAppends() {
        val directory = Files.createTempDirectory("talk-test").toFile()
        val recording = RecordedSpeech(directory)
        try {
            repeat(1_250) { recording.append(FloatArray(320) { 0.25f }) }
            recording.append(floatArrayOf(-1f, 0.5f))
            assertEquals(400_002L, recording.size)
            assertContentEquals(floatArrayOf(0.25f, -1f, 0.5f), recording.read(399_999, 3))
            recording.append(floatArrayOf(0.75f))
            assertContentEquals(floatArrayOf(0.25f, 0.25f), recording.read(0, 2))
            assertContentEquals(floatArrayOf(0.5f, 0.75f), recording.read(400_001, 2))
            assertFailsWith<IllegalStateException> { recording.read(400_001, 3) }
        } finally {
            recording.close()
            assertEquals(0, directory.listFiles()?.size)
            directory.delete()
        }
    }
}
