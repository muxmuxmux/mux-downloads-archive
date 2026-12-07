package io.most.shared

import android.content.Context
import android.media.AudioFormat
import android.media.MediaCodec
import android.media.MediaExtractor
import android.media.MediaFormat
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import java.io.File
import java.net.HttpURLConnection
import java.net.URL
import java.nio.ByteOrder
import java.security.MessageDigest
import java.util.Locale
import kotlin.coroutines.coroutineContext

actual fun platformLanguageName(code: String): String =
    Locale.forLanguageTag(code).getDisplayLanguage(Locale.ENGLISH).ifBlank { code }

/** JNI bindings of libmost_whisper.so (android/src/main/cpp/whisper_jni.c). */
internal object WhisperNative {
    init {
        System.loadLibrary("most_whisper")
    }

    @JvmStatic external fun nativeInit(modelPath: String): Long
    @JvmStatic external fun nativeFree(handle: Long)
    @JvmStatic external fun nativeTranscribe(handle: Long, samples: FloatArray, language: String, threads: Int): ByteArray
    /** A faster pass for the live transcript: encoder window sized to the audio, no fallback. */
    @JvmStatic external fun nativeTranscribeLive(handle: Long, samples: FloatArray, language: String, threads: Int): ByteArray
}

/**
 * whisper.cpp on the device (apps.md "On-device language tools"). Models live in the app's private
 * files under speech/; the loaded model is kept until another one is used or it is deleted. Callers
 * serialize calls (ItemTextState holds a lock).
 */
class AndroidSpeechEngine(context: Context) : SpeechEngine {
    private val dir = File(context.applicationContext.filesDir, "speech")
    @Volatile private var loadedId: String? = null
    private var handle = 0L

    override val available = true

    private fun file(id: String) = File(dir, "$id.bin")

    override fun installedModels(): List<String> =
        SpeechModels.all.filter { file(it.id).length() == it.sizeBytes }.map { it.id }

    override suspend fun download(model: SpeechModel, onProgress: (Long) -> Unit) = withContext(Dispatchers.IO) {
        dir.mkdirs()
        val part = File(dir, "${model.id}.part")
        try {
            var url = URL(model.url)
            var conn: HttpURLConnection
            var hops = 0
            while (true) {
                // Hugging Face redirects to its CDN; follow a few https redirects by hand.
                conn = url.openConnection() as HttpURLConnection
                conn.instanceFollowRedirects = false
                conn.connectTimeout = 20_000
                conn.readTimeout = 30_000
                val code = conn.responseCode
                if (code in 300..399 && hops++ < 5) {
                    val next = URL(url, conn.getHeaderField("Location") ?: break)
                    conn.disconnect()
                    if (next.protocol != "https") throw IllegalStateException("Refusing a non-https download")
                    url = next
                    continue
                }
                if (code != 200) throw IllegalStateException("Download failed (HTTP $code)")
                break
            }
            val digest = MessageDigest.getInstance("SHA-256")
            var received = 0L
            var reported = 0L
            conn.inputStream.use { input ->
                part.outputStream().use { out ->
                    val buf = ByteArray(256 * 1024)
                    while (true) {
                        coroutineContext.ensureActive()
                        val n = input.read(buf)
                        if (n < 0) break
                        out.write(buf, 0, n)
                        digest.update(buf, 0, n)
                        received += n
                        if (received - reported >= 1_000_000) {
                            reported = received
                            onProgress(received)
                        }
                    }
                }
            }
            conn.disconnect()
            onProgress(received)
            val hash = digest.digest().joinToString("") { "%02x".format(it) }
            if (received != model.sizeBytes || hash != model.sha256) throw IllegalStateException("The downloaded model failed its integrity check")
            if (!part.renameTo(file(model.id))) throw IllegalStateException("Could not store the model")
        } finally {
            part.delete()
        }
    }

    override fun delete(modelId: String) {
        synchronized(this) { if (loadedId == modelId) unload() }
        file(modelId).delete()
    }

    override fun isLoaded(modelId: String): Boolean = loadedId == modelId

    override suspend fun prepare(modelId: String) = withContext(Dispatchers.Default) {
        synchronized(this@AndroidSpeechEngine) { load(modelId) }
    }

    /** Memory pressure (talk-mode.md "Loading speech"): free the model unless it's kept or the pressure is critical. */
    override fun trim(critical: Boolean) {
        if (!critical && SpeechResidency.keep()) return
        synchronized(this) {
            if (handle != 0L) voiceLog("voice engine unload critical=$critical")
            unload()
        }
    }

    private fun load(modelId: String) {
        if (loadedId == modelId) return
        unload()
        val f = file(modelId)
        if (!f.exists()) throw IllegalStateException("The speech model is not installed")
        handle = WhisperNative.nativeInit(f.absolutePath)
        check(handle != 0L) { "The speech model could not be loaded" }
        loadedId = modelId
    }

    private fun unload() {
        if (handle != 0L) WhisperNative.nativeFree(handle)
        handle = 0L
        loadedId = null
    }

    override suspend fun transcribe(audioPath: String, modelId: String, language: String): Transcript = withContext(Dispatchers.Default) {
        val samples = AudioDecoder.decodeMono16k(audioPath)
        if (samples.isEmpty()) throw IllegalStateException("The voice note has no audio")
        run(samples, modelId, language)
    }

    override suspend fun transcribeSamples(
        samples: FloatArray,
        modelId: String,
        language: String,
        livePreview: Boolean,
        onInferenceStarted: () -> Unit,
    ): Transcript = withContext(Dispatchers.Default) {
        val context = coroutineContext
        synchronized(this@AndroidSpeechEngine) {
            context.ensureActive()
            load(modelId)
            context.ensureActive()
            onInferenceStarted()
            recognize(samples, language, live = livePreview)
        }
    }

    // Synchronized with prepare and trim, so the model is never freed during a pass.
    @Synchronized
    private fun run(samples: FloatArray, modelId: String, language: String): Transcript {
        load(modelId)
        return recognize(samples, language, live = false)
    }

    private fun recognize(samples: FloatArray, language: String, live: Boolean): Transcript {
        val threads = Runtime.getRuntime().availableProcessors().coerceIn(1, 4)
        val bytes = if (live) WhisperNative.nativeTranscribeLive(handle, samples, language, threads)
            else WhisperNative.nativeTranscribe(handle, samples, language, threads)
        val raw = String(bytes, Charsets.UTF_8)
        val nl = raw.indexOf('\n')
        return Transcript(lang = raw.substring(0, nl.coerceAtLeast(0)), text = raw.substring(nl + 1).trim())
    }
}

/** A stored file with no sound track, such as a silent video. */
class NoAudioTrackException : IllegalStateException("The file has no sound")

/** Decodes a stored audio or video file with the platform decoders into 16 kHz mono float samples. */
object AudioDecoder {
    private const val DEFAULT_MAX_SAMPLES = 30 * 60 * AudioPcmWindow.RATE

    /** Stops extracting as soon as the requested 16 kHz output window has been filled. */
    suspend fun decodeMono16k(path: String, maxSamples: Int = DEFAULT_MAX_SAMPLES): FloatArray {
        require(maxSamples > 0)
        val extractor = MediaExtractor()
        try {
            extractor.setDataSource(path)
            val track = (0 until extractor.trackCount).firstOrNull {
                extractor.getTrackFormat(it).getString(MediaFormat.KEY_MIME)?.startsWith("audio/") == true
            } ?: throw NoAudioTrackException()
            extractor.selectTrack(track)
            val format = extractor.getTrackFormat(track)
            val codec = MediaCodec.createDecoderByType(format.getString(MediaFormat.KEY_MIME)!!)
            try {
                codec.configure(format, null, null, 0)
                codec.start()
                return readSamples(extractor, codec, format, maxSamples)
            } finally {
                try { runCatching { codec.stop() } } finally { codec.release() }
            }
        } finally {
            extractor.release()
        }
    }

    private suspend fun readSamples(
        extractor: MediaExtractor, codec: MediaCodec, format: MediaFormat, maxSamples: Int,
    ): FloatArray {
        var rate = format.getInteger(MediaFormat.KEY_SAMPLE_RATE)
        var channels = format.getInteger(MediaFormat.KEY_CHANNEL_COUNT)
        var floatPcm = false
        var pcm = AudioPcmWindow(rate, maxSamples)
        val info = MediaCodec.BufferInfo()
        var inputDone = false
        var idleAfterInput = 0
        while (pcm.remainingFrames > 0) {
            coroutineContext.ensureActive()
            if (!inputDone) {
                val input = codec.dequeueInputBuffer(10_000)
                if (input >= 0) {
                    val buffer = codec.getInputBuffer(input)!!
                    val bytes = extractor.readSampleData(buffer, 0)
                    if (bytes < 0) {
                        codec.queueInputBuffer(input, 0, 0, 0, MediaCodec.BUFFER_FLAG_END_OF_STREAM)
                        inputDone = true
                    } else {
                        codec.queueInputBuffer(input, 0, bytes, extractor.sampleTime, 0)
                        extractor.advance()
                    }
                }
            }
            val output = codec.dequeueOutputBuffer(info, 10_000)
            if (output == MediaCodec.INFO_TRY_AGAIN_LATER && inputDone) {
                if (++idleAfterInput > 200) break
                continue
            }
            idleAfterInput = 0
            if (output == MediaCodec.INFO_OUTPUT_FORMAT_CHANGED) {
                val nextFormat = codec.outputFormat
                val nextRate = nextFormat.getInteger(MediaFormat.KEY_SAMPLE_RATE)
                if (rate != nextRate) {
                    check(pcm.framesRead == 0L) { "The audio sample rate changed while decoding" }
                    rate = nextRate
                    pcm = AudioPcmWindow(rate, maxSamples)
                }
                channels = nextFormat.getInteger(MediaFormat.KEY_CHANNEL_COUNT)
                floatPcm = nextFormat.containsKey(MediaFormat.KEY_PCM_ENCODING) &&
                    nextFormat.getInteger(MediaFormat.KEY_PCM_ENCODING) == AudioFormat.ENCODING_PCM_FLOAT
            } else if (output >= 0) {
                try {
                    if (info.size > 0) {
                        val buffer = codec.getOutputBuffer(output)!!.order(ByteOrder.nativeOrder())
                        buffer.position(info.offset)
                        buffer.limit(info.offset + info.size)
                        pcm.append(buffer, channels, floatPcm)
                    }
                } finally {
                    codec.releaseOutputBuffer(output, false)
                }
                if (info.flags and MediaCodec.BUFFER_FLAG_END_OF_STREAM != 0) break
            }
        }
        return pcm.finish()
    }
}
