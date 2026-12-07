package io.most.app

import android.app.Activity
import android.app.Instrumentation
import android.os.Bundle
import io.most.shared.AudioDecoder
import io.most.shared.NoAudioTrackException
import kotlinx.coroutines.runBlocking
import java.io.File

/**
 * Decodes the Voice clone page's clip sources on the device (talk-mode.md "The Voice clone page"),
 * with synthetic two-second tones in androidTest/assets/voiceclone: a voice note as Ogg Opus and as
 * AAC, a video with a sound track, and a silent video. Each must decode to 16 kHz mono of about two
 * seconds, and the silent video must report that it has no sound. No account or chat is touched.
 *
 * adb shell am instrument -w io.most.app.test/io.most.app.VoiceCloneDecodeInstrumentation
 */
class VoiceCloneDecodeInstrumentation : Instrumentation() {
    override fun onCreate(arguments: Bundle?) {
        super.onCreate(arguments)
        start()
    }

    override fun onStart() = runBlocking {
        val results = Bundle()
        val failures = mutableListOf<String>()
        val dir = File(targetContext.cacheDir, "voiceclone-decode-test").apply { mkdirs() }
        try {
            fun fixture(name: String): String {
                val out = File(dir, name)
                context.assets.open("voiceclone/$name").use { input -> out.outputStream().use { input.copyTo(it) } }
                return out.path
            }
            for (name in listOf("voice.ogg", "voice.m4a", "video.mp4")) {
                val samples = try { AudioDecoder.decodeMono16k(fixture(name)) } catch (e: Exception) {
                    failures += "$name: ${e::class.simpleName}"; continue
                }
                val seconds = samples.size / 16_000.0
                results.putDouble(name, seconds)
                if (seconds !in 1.8..2.2) failures += "$name: $seconds s"
                if (samples.none { kotlin.math.abs(it) > 0.05f }) failures += "$name: silent"
                if (name == "video.mp4") {
                    val cap = 8_001 // Stops inside a codec buffer.
                    val prefix = AudioDecoder.decodeMono16k(File(dir, name).path, maxSamples = cap)
                    if (prefix.size != cap || !prefix.contentEquals(samples.copyOf(cap))) {
                        failures += "video.mp4: bounded decode did not preserve the prefix"
                    }
                }
            }
            try {
                AudioDecoder.decodeMono16k(fixture("video-silent.mp4"))
                failures += "video-silent.mp4: decoded without a sound track"
            } catch (e: NoAudioTrackException) {
                results.putString("video-silent.mp4", "no sound")
            }
        } catch (e: Exception) {
            failures += "setup: ${e::class.simpleName}"
        } finally {
            dir.deleteRecursively()
        }
        results.putString("result", if (failures.isEmpty()) "pass" else "fail: " + failures.joinToString("; "))
        finish(if (failures.isEmpty()) Activity.RESULT_OK else Activity.RESULT_CANCELED, results)
    }
}
