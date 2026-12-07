package io.most.shared

import android.content.Context
import android.media.AudioAttributes
import android.media.AudioFocusRequest
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioTrack
import android.os.Handler
import android.os.Looper
import com.k2fsa.sherpa.onnx.GenerationConfig
import com.k2fsa.sherpa.onnx.OfflineSpeechDenoiser
import com.k2fsa.sherpa.onnx.OfflineSpeechDenoiserConfig
import com.k2fsa.sherpa.onnx.OfflineSpeechDenoiserGtcrnModelConfig
import com.k2fsa.sherpa.onnx.OfflineSpeechDenoiserModelConfig
import com.k2fsa.sherpa.onnx.OfflineTts
import com.k2fsa.sherpa.onnx.OfflineTtsConfig
import com.k2fsa.sherpa.onnx.OfflineTtsModelConfig
import com.k2fsa.sherpa.onnx.OfflineTtsPocketModelConfig
import com.k2fsa.sherpa.onnx.SileroVadModelConfig
import com.k2fsa.sherpa.onnx.SpeakerEmbeddingExtractor
import com.k2fsa.sherpa.onnx.SpeakerEmbeddingExtractorConfig
import com.k2fsa.sherpa.onnx.Vad
import com.k2fsa.sherpa.onnx.VadModelConfig
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.builtins.MapSerializer
import kotlinx.serialization.builtins.SetSerializer
import kotlinx.serialization.builtins.serializer
import java.io.File
import java.io.RandomAccessFile
import java.net.HttpURLConnection
import java.net.URL
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.security.MessageDigest
import java.util.UUID
import java.util.concurrent.atomic.AtomicInteger
import kotlin.coroutines.coroutineContext
import kotlin.math.log10
import kotlin.math.sqrt

/** Installs friends' voices (talk-mode.md "Friends' voices") on Android's standard edition. */
fun installAndroidVoiceClone(context: Context) {
    VoiceCloning.engine = SherpaVoiceCloneEngine(context)
}

/**
 * Friends' voices on sherpa-onnx: Silero VAD, GTCRN and CAM++ prepare a reference clip from the
 * person's own speech, and Pocket TTS speaks in that voice. The model lives in files/voiceclone-model;
 * voices, samples and the selection in files/voiceclone/<person>, outside the Core's data directory,
 * so no backup, export, MCP or phone tool can reach them (safety.md "Synthetic voices").
 */
class SherpaVoiceCloneEngine(context: Context) : VoiceCloneEngine {
    private val app = context.applicationContext
    private val modelDir = File(app.filesDir, "voiceclone-model")
    private val voicesDir = File(app.filesDir, "voiceclone")
    private val audio = app.getSystemService(AudioManager::class.java)
    private val main = Handler(Looper.getMainLooper())

    /** Analysis and builds, one at a time on the native helpers. */
    private val prepLock = Mutex()
    private var vadConfig: VadModelConfig? = null
    private var extractor: SpeakerEmbeddingExtractor? = null
    private var denoiser: OfflineSpeechDenoiser? = null

    /** Synthesis runs on one thread; [generation] moves on at every stop, which ends the current utterance. */
    // The speech thread shared with the mux voices, so the two never synthesize at once (SherpaRuntime).
    // Read on use, so building the engine at app start creates nothing.
    private val speaker: java.util.concurrent.ExecutorService get() = SherpaRuntime.executor
    private var tts: OfflineTts? = null
    private val references = HashMap<Long, FloatArray>()
    private val generation = AtomicInteger()
    @Volatile private var track: AudioTrack? = null

    private val attributes = AudioAttributes.Builder()
        .setUsage(AudioAttributes.USAGE_ASSISTANT)
        .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
        .build()
    private val focus = AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN_TRANSIENT_MAY_DUCK)
        .setAudioAttributes(attributes)
        .setOnAudioFocusChangeListener { change ->
            if (change == AudioManager.AUDIOFOCUS_LOSS || change == AudioManager.AUDIOFOCUS_LOSS_TRANSIENT) stop()
        }
        .build()

    override val available = true

    private fun model(name: String) = File(modelDir, name)

    override fun modelInstalled(): Boolean = VoiceCloneModel.files.all { model(it.name).length() == it.sizeBytes }

    override suspend fun download(onProgress: (Long) -> Unit) = withContext(Dispatchers.IO) {
        modelDir.mkdirs()
        var done = 0L
        for (f in VoiceCloneModel.files) {
            val dest = model(f.name)
            if (dest.length() != f.sizeBytes) downloadVerified(f, dest) { onProgress(done + it) }
            done += f.sizeBytes
            onProgress(done)
        }
    }

    private suspend fun downloadVerified(f: VoiceCloneFile, dest: File, onBytes: (Long) -> Unit) {
        val part = File(dest.path + ".part")
        try {
            var url = URL(f.url)
            var conn: HttpURLConnection
            var hops = 0
            while (true) {
                // Hugging Face and GitHub redirect to their CDNs; follow a few https redirects by hand.
                conn = url.openConnection() as HttpURLConnection
                conn.instanceFollowRedirects = false
                conn.connectTimeout = 20_000
                conn.readTimeout = 30_000
                val code = conn.responseCode
                if (code in 300..399 && hops++ < 6) {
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
                        if (received > f.sizeBytes) throw IllegalStateException("The download is larger than expected")
                        if (received - reported >= 1_000_000) { reported = received; onBytes(received) }
                    }
                }
            }
            val sha = digest.digest().joinToString("") { "%02x".format(it) }
            if (received != f.sizeBytes || sha != f.sha256) throw IllegalStateException("The download did not match the expected file")
            if (!part.renameTo(dest)) throw IllegalStateException("Couldn't save the model")
        } finally {
            part.delete()
        }
    }

    override fun deleteModel() {
        release()
        modelDir.deleteRecursively()
    }

    // ---- preparing speech ----

    private fun requireModel() {
        if (!modelInstalled()) throw VoiceCloneError("Get the voice clone model first")
    }

    private fun vad(): Vad {
        val config = vadConfig ?: VadModelConfig(
            sileroVadModelConfig = SileroVadModelConfig(model = model("silero_vad.onnx").path, threshold = 0.5f,
                minSilenceDuration = 0.3f, minSpeechDuration = 0.3f, windowSize = 512, maxSpeechDuration = 8f),
            sampleRate = RATE, numThreads = 1,
        ).also { vadConfig = it }
        return Vad(null, config)
    }

    private fun extractor(): SpeakerEmbeddingExtractor = extractor ?: SpeakerEmbeddingExtractor(null,
        SpeakerEmbeddingExtractorConfig(model = model("campplus_en_voxceleb_16k.onnx").path, numThreads = 2)).also { extractor = it }

    private fun denoiser(): OfflineSpeechDenoiser = denoiser ?: OfflineSpeechDenoiser(null, OfflineSpeechDenoiserConfig(
        OfflineSpeechDenoiserModelConfig(gtcrn = OfflineSpeechDenoiserGtcrnModelConfig(model("gtcrn_simple.onnx").path), numThreads = 2),
    )).also { denoiser = it }

    /** A run of speech: where it starts in the clip, in samples, and its samples. */
    private class Speech(val start: Int, val samples: FloatArray)

    private fun speechOf(samples: FloatArray): List<Speech> {
        if (samples.isEmpty()) return emptyList()
        val vad = vad()
        val out = ArrayList<Speech>()
        fun collect() {
            while (!vad.empty()) {
                val segment = vad.front()
                val start = segment.start.toInt().coerceIn(0, samples.size)
                val count = minOf(samples.size - start, segment.samples.size)
                if (count > 0) out += Speech(start, segment.samples.let { if (it.size == count) it else it.copyOf(count) })
                vad.pop()
            }
        }
        try {
            var i = 0
            while (i < samples.size) {
                val end = minOf(i + WINDOW, samples.size)
                val frame = samples.copyOfRange(i, end)
                vad.acceptWaveform(if (frame.size == WINDOW) frame else frame.copyOf(WINDOW))
                collect()
                i = end
            }
            vad.flush()
            collect()
        } finally {
            vad.release()
        }
        return out
    }

    /** The speech-to-background level in dB: speech RMS over the median RMS of the frames between speech. */
    private fun snrDb(samples: FloatArray, speech: List<Speech>): Double {
        if (speech.isEmpty()) return 0.0
        val inSpeech = BooleanArray(samples.size)
        var sum = 0.0
        var n = 0L
        for (s in speech) {
            for (j in s.samples.indices) { sum += s.samples[j] * s.samples[j]; n++ }
            val end = (s.start + s.samples.size).coerceAtMost(samples.size)
            for (j in s.start.coerceAtLeast(0) until end) inSpeech[j] = true
        }
        val speechRms = sqrt(sum / n.coerceAtLeast(1))
        val frames = ArrayList<Double>()
        val all = ArrayList<Double>()
        var f = 0
        while (f + FRAME <= samples.size) {
            var e = 0.0
            for (j in f until f + FRAME) e += samples[j] * samples[j]
            val rms = sqrt(e / FRAME)
            all += rms
            if (!inSpeech[f] && !inSpeech[f + FRAME - 1]) frames += rms
            f += FRAME
        }
        // Without enough pauses, the quietest tenth of the clip stands in for its background.
        val background = if (frames.size >= 10) frames.sorted()[frames.size / 2] else all.sorted().getOrElse(all.size / 10) { 0.0 }
        return 20 * log10(speechRms / background.coerceAtLeast(1e-5))
    }

    private fun noiseOf(snr: Double) = when {
        snr >= CLEAN_DB -> NoiseLevel.Clean
        snr >= NOISY_DB -> NoiseLevel.Some
        else -> NoiseLevel.Noisy
    }

    private fun embedding(samples: FloatArray): FloatArray {
        val ex = extractor()
        val stream = ex.createStream()
        try {
            stream.acceptWaveform(samples, RATE)
            stream.inputFinished()
            return normalized(ex.compute(stream))
        } finally {
            stream.release()
        }
    }

    /** Speech cut into pieces of one to four seconds, each with its speaker embedding. */
    private class EmbeddedSpeech(val start: Int, val samples: FloatArray, val embedding: FloatArray)

    private fun pieces(speech: List<Speech>): List<EmbeddedSpeech> {
        val out = ArrayList<EmbeddedSpeech>()
        for (s in speech) {
            var i = 0
            while (s.samples.size - i >= RATE) {
                val remaining = s.samples.size - i
                val length = if (remaining > PIECE) minOf(PIECE, remaining - RATE) else remaining
                val end = i + length
                val piece = s.samples.copyOfRange(i, end)
                if (audibleVoice(piece)) out += EmbeddedSpeech(s.start + i, piece, embedding(piece))
                i = end
            }
        }
        return out
    }

    override suspend fun analyze(path: String): ClipQuality = withContext(Dispatchers.Default) {
        requireModel()
        val file = File(path)
        val key = "${file.absolutePath}|${file.length()}|${file.lastModified()}"
        qualityCache()[key]?.let { return@withContext it }
        prepLock.withLock {
            val samples = try {
                AudioDecoder.decodeMono16k(path, maxSamples = ANALYZE_SAMPLES)
            } catch (e: NoAudioTrackException) { FloatArray(0) }
            val speech = speechOf(samples).filter { audibleVoice(it.samples) }
            val speechMs = speech.sumOf { it.samples.size.toLong() } * 1000 / RATE
            val parts = pieces(speech).map { it.embedding }
            val oneSpeaker = if (parts.size < 2) null
                else dominantVoiceIndices(parts, SAME_SPEAKER).size == parts.size
            val quality = if (speech.isEmpty()) ClipQuality(0, NoiseLevel.Clean, null, noSound = true)
                else ClipQuality(speechMs, noiseOf(snrDb(samples, speech)), oneSpeaker,
                    embedding = if (parts.isEmpty()) null else centroid(parts).toList())
            quality.also { q ->
                val cache = qualityCache().toMutableMap()
                cache[key] = q
                writeJson(File(voicesDir, QUALITY_FILE), MapSerializer(String.serializer(), ClipQuality.serializer()), cache)
                qualityCacheValue = cache
            }
        }
    }

    @Volatile private var qualityCacheValue: Map<String, ClipQuality>? = null

    private fun qualityCache(): Map<String, ClipQuality> = qualityCacheValue
        ?: (File(voicesDir, "quality.json").delete().let { null } ?: readJson(File(voicesDir, QUALITY_FILE), MapSerializer(String.serializer(), ClipQuality.serializer())) ?: emptyMap())
            .also { qualityCacheValue = it }

    override suspend fun build(personId: Long, identityIds: List<Long>, name: String, consentAt: Long, paths: List<String>): PersonVoice =
        withContext(Dispatchers.Default) {
            requireModel()
            if (consentAt <= 0) throw VoiceCloneError("Confirm you have their permission first")
            if (paths.isEmpty()) throw VoiceCloneError("Select at least one clip")
            prepLock.withLock {
                class Piece(val reference: VoiceReferencePiece, val emb: FloatArray, val snr: Double)
                val all = ArrayList<Piece>()
                for ((clip, path) in paths.withIndex()) {
                    coroutineContext.ensureActive()
                    var samples = try {
                        AudioDecoder.decodeMono16k(path, maxSamples = BUILD_SAMPLES)
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        continue
                    }
                    var speech = speechOf(samples)
                    var snr = snrDb(samples, speech)
                    if (snr < CLEAN_DB) {
                        // Noise reduction only where it is needed: it can leave artifacts the voice would copy.
                        samples = denoiser().run(samples, RATE).samples
                        speech = speechOf(samples)
                        snr = snrDb(samples, speech)
                    }
                    for (piece in pieces(speech)) {
                        all += Piece(VoiceReferencePiece(clip, piece.start, piece.samples), piece.embedding, snr)
                    }
                }
                if (all.isEmpty()) throw VoiceCloneError("No clear, audible speech was found. Choose a clip with a louder voice and less background noise.")
                val kept = dominantVoiceIndices(all.map { it.emb }, SAME_SPEAKER).map(all::get)
                if (kept.isEmpty()) throw VoiceCloneError("Couldn't find one dominant speaker. Choose clips with only the target voice.")
                val c = centroid(kept.map { it.emb })
                val ranked = kept.sortedByDescending { cosine(it.emb, c) * (1 + it.snr.coerceIn(0.0, 40.0) / 40) }
                val reference = packVoiceReference(ranked.map { it.reference },
                    POCKET_REFERENCE_SECONDS * RATE, gapSamples = RATE / 5, minPieceSamples = RATE)
                val speechMs = reference.speechSamples * 1000L / RATE
                if (speechMs < CLONE_MIN_SPEECH_MS) {
                    throw VoiceCloneError("Only ${speechMs / 1000} seconds of clear speech were found. Select more clips or record a sample.")
                }
                val dir = personDir(personId).apply { mkdirs() }
                writeWav(File(dir, "reference.wav"), reference.samples)
                synchronized(references) { references.remove(personId) }
                val voice = PersonVoice(personId, identityIds.distinct(), name, nowMillis(), consentAt,
                    clips = reference.clips, speechMs = speechMs, accepted = false, enabled = true)
                save(voice)
                voice
            }
        }

    // ---- stored voices, samples and selections ----

    private fun personDir(personId: Long) = File(voicesDir, personId.toString())

    override fun voices(): List<PersonVoice> =
        voicesDir.listFiles().orEmpty().mapNotNull { readJson(File(it, "voice.json"), PersonVoice.serializer()) }

    override fun save(voice: PersonVoice) {
        writeJson(File(personDir(voice.personId).apply { mkdirs() }, "voice.json"), PersonVoice.serializer(), voice)
    }

    override fun deleteVoice(personId: Long, withSamples: Boolean) {
        stop()
        synchronized(references) { references.remove(personId) }
        val dir = personDir(personId)
        if (withSamples) dir.deleteRecursively() else {
            File(dir, "voice.json").delete()
            File(dir, "reference.wav").delete()
        }
    }

    override fun deleteAllVoices() {
        stop()
        synchronized(references) { references.clear() }
        voicesDir.deleteRecursively()
        qualityCacheValue = null
    }

    private val samplesSerializer = ListSerializer(VoiceSample.serializer())

    override fun samples(personId: Long): List<VoiceSample> =
        (readJson(File(personDir(personId), "samples.json"), samplesSerializer) ?: emptyList()).filter { File(it.path).exists() }

    override fun addSample(personId: Long, file: PickedFile, source: String): VoiceSample {
        val dir = File(personDir(personId), "samples").apply { mkdirs() }
        val id = UUID.randomUUID().toString()
        val ext = file.name.substringAfterLast('.', "m4a")
        val dest = File(dir, "$id.$ext")
        val src = File(file.path)
        if (!src.renameTo(dest)) { src.copyTo(dest, overwrite = true); src.delete() }
        val sample = VoiceSample(id, dest.absolutePath, file.durationMs.toLong(), nowMillis(), source,
            name = if (source == VoiceSample.DEVICE) file.name else "")
        writeJson(File(personDir(personId), "samples.json"), samplesSerializer, samples(personId) + sample)
        return sample
    }

    override fun deleteSample(personId: Long, id: String) {
        val list = samples(personId)
        list.filter { it.id == id }.forEach { File(it.path).delete() }
        writeJson(File(personDir(personId), "samples.json"), samplesSerializer, list.filter { it.id != id })
    }

    override fun selection(personId: Long): Set<String>? =
        readJson(File(personDir(personId), "selection.json"), SetSerializer(String.serializer()))

    override fun setSelection(personId: Long, keys: Set<String>) {
        writeJson(File(personDir(personId).apply { mkdirs() }, "selection.json"), SetSerializer(String.serializer()), keys)
    }

    // ---- speaking ----

    override fun speak(voice: PersonVoice, text: String, rate: Float, onDone: (Boolean) -> Unit) {
        val gen = generation.get()
        fun finish(ok: Boolean) = main.post { onDone(ok) }
        // Nothing is read during a phone call (talk-mode.md "Audio, screen and battery").
        if (inCall(audio) || text.isBlank()) { finish(text.isBlank()); return }
        speaker.execute {
            if (generation.get() != gen) { finish(true); return@execute }
            val ok = try { say(voice, text, rate, gen) } catch (e: Throwable) { false }
            finish(ok)
        }
    }

    /** Synthesizes [text] sentence by sentence into a streaming AudioTrack; false when it failed. */
    private fun say(voice: PersonVoice, text: String, rate: Float, gen: Int): Boolean {
        if (!modelInstalled()) return false
        val reference = referenceOf(voice.personId) ?: return false
        val engine = tts ?: OfflineTts(null, OfflineTtsConfig(model = OfflineTtsModelConfig(
            pocket = OfflineTtsPocketModelConfig(
                lmFlow = model("lm_flow.int8.onnx").path, lmMain = model("lm_main.int8.onnx").path,
                encoder = model("encoder.onnx").path, decoder = model("decoder.int8.onnx").path,
                textConditioner = model("text_conditioner.onnx").path, vocabJson = model("vocab.json").path,
                tokenScoresJson = model("token_scores.json").path, voiceEmbeddingCacheCapacity = 8,
            ),
            numThreads = 4,
        ))).also { tts = it }
        val rateHz = engine.sampleRate()
        val minBuf = AudioTrack.getMinBufferSize(rateHz, AudioFormat.CHANNEL_OUT_MONO, AudioFormat.ENCODING_PCM_FLOAT)
        val out = AudioTrack.Builder()
            .setAudioAttributes(attributes)
            .setAudioFormat(AudioFormat.Builder().setSampleRate(rateHz).setEncoding(AudioFormat.ENCODING_PCM_FLOAT)
                .setChannelMask(AudioFormat.CHANNEL_OUT_MONO).build())
            .setTransferMode(AudioTrack.MODE_STREAM)
            .setBufferSizeInBytes(maxOf(minBuf, rateHz * 4 / 2))
            .build()
        track = out
        audio.requestAudioFocus(focus)
        var written = 0L
        try {
            out.play()
            val config = GenerationConfig(speed = rate.coerceIn(0.5f, 2f), referenceAudio = reference, referenceSampleRate = RATE,
                numSteps = 3, extra = mapOf("max_reference_audio_len" to POCKET_REFERENCE_SECONDS.toString()))
            engine.generateWithConfigAndCallback(text, config, jniFloatCallback { chunk ->
                if (generation.get() != gen) return@jniFloatCallback 0
                var offset = 0
                while (offset < chunk.size && generation.get() == gen) {
                    val count = out.write(chunk, offset, chunk.size - offset, AudioTrack.WRITE_BLOCKING)
                    if (count <= 0) return@jniFloatCallback 0
                    offset += count
                    written += count
                }
                if (generation.get() == gen) 1 else 0
            })
            // Let the queued audio play out before the next utterance.
            while (generation.get() == gen && out.playbackHeadPosition < written) java.lang.Thread.sleep(20)
            return written > 0
        } finally {
            runCatching { out.stop() }
            out.release()
            if (track === out) track = null
            audio.abandonAudioFocusRequest(focus)
        }
    }

    private fun referenceOf(personId: Long): FloatArray? = synchronized(references) {
        references[personId] ?: readWav(File(personDir(personId), "reference.wav"))?.also { references[personId] = it }
    }

    override fun stop() {
        generation.incrementAndGet()
        track?.let { runCatching { it.pause(); it.flush() } }
    }

    override fun release() {
        stop()
        speaker.execute {
            tts?.release()
            tts = null
            synchronized(references) { references.clear() }
        }
        if (prepLock.tryLock()) {
            try {
                extractor?.release(); extractor = null
                denoiser?.release(); denoiser = null
            } finally { prepLock.unlock() }
        }
    }

    // ---- files ----

    private fun <T> readJson(f: File, s: kotlinx.serialization.KSerializer<T>): T? =
        if (!f.exists()) null else runCatching { MostJson.decodeFromString(s, f.readText()) }.getOrNull()

    private fun <T> writeJson(f: File, s: kotlinx.serialization.KSerializer<T>, value: T) {
        f.parentFile?.mkdirs()
        val tmp = File(f.path + ".tmp")
        tmp.writeText(MostJson.encodeToString(s, value))
        if (!tmp.renameTo(f)) { f.delete(); tmp.renameTo(f) }
    }

    companion object {
        private const val RATE = 16_000
        /** Recheck clips when the audio-quality rules change. */
        private const val QUALITY_FILE = "quality-v4.json"
        private const val WINDOW = 512
        private const val FRAME = 320
        private const val PIECE = 4 * RATE
        private const val ANALYZE_SAMPLES = 120 * RATE
        private const val BUILD_SAMPLES = 180 * RATE
        private const val CLEAN_DB = 20.0
        private const val NOISY_DB = 10.0
        /** CAM++ cosine similarity above which two pieces are taken as one speaker. */
        private const val SAME_SPEAKER = 0.45f

        fun normalized(v: FloatArray): FloatArray {
            var s = 0.0
            for (x in v) s += x * x
            val n = sqrt(s).toFloat().coerceAtLeast(1e-6f)
            return FloatArray(v.size) { v[it] / n }
        }

        fun centroid(vs: List<FloatArray>): FloatArray {
            val c = FloatArray(vs.first().size)
            for (v in vs) for (i in c.indices) c[i] += v[i]
            return normalized(c)
        }

        fun cosine(a: FloatArray, b: FloatArray): Float {
            var s = 0f
            for (i in a.indices) s += a[i] * b[i]
            return s
        }

        fun writeWav(f: File, samples: FloatArray) {
            val data = ByteBuffer.allocate(samples.size * 2).order(ByteOrder.LITTLE_ENDIAN)
            for (s in samples) data.putShort((s.coerceIn(-1f, 1f) * 32767).toInt().toShort())
            val header = ByteBuffer.allocate(44).order(ByteOrder.LITTLE_ENDIAN).apply {
                put("RIFF".toByteArray()); putInt(36 + data.capacity()); put("WAVE".toByteArray())
                put("fmt ".toByteArray()); putInt(16); putShort(1); putShort(1); putInt(RATE); putInt(RATE * 2)
                putShort(2); putShort(16); put("data".toByteArray()); putInt(data.capacity())
            }
            val tmp = File(f.path + ".tmp")
            tmp.outputStream().use { it.write(header.array()); it.write(data.array()) }
            if (!tmp.renameTo(f)) { f.delete(); tmp.renameTo(f) }
        }

        /** Reads a 16-bit mono WAV that [writeWav] wrote. */
        fun readWav(f: File): FloatArray? {
            if (!f.exists() || f.length() < 44) return null
            RandomAccessFile(f, "r").use { raf ->
                val bytes = ByteArray((f.length() - 44).toInt())
                raf.seek(44)
                raf.readFully(bytes)
                val b = ByteBuffer.wrap(bytes).order(ByteOrder.LITTLE_ENDIAN)
                return FloatArray(bytes.size / 2) { b.short / 32768f }
            }
        }
    }
}
