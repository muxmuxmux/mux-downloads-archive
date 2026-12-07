package io.most.shared

import android.content.Context
import android.media.AudioAttributes
import android.media.AudioFocusRequest
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioTrack
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import com.k2fsa.sherpa.onnx.OfflineTts
import com.k2fsa.sherpa.onnx.OfflineTtsConfig
import com.k2fsa.sherpa.onnx.OfflineTtsModelConfig
import com.k2fsa.sherpa.onnx.OfflineTtsVitsModelConfig
import java.io.File
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger

/** mux voices on Android (talk-mode.md "mux voices"): voice data under filesDir/voices. */
class AndroidMuxVoices(context: Context) : MuxVoicesPlatform {
    private val app = context.applicationContext
    private val root = File(app.filesDir, "voices")
    private val connectivity = app.getSystemService(ConnectivityManager::class.java)
    private fun installer(stop: () -> Boolean = { false }) =
        MuxVoicesInstaller(root, MuxVoicesCatalog.android, HttpRangeSource("mux"), stop)

    override val downloadBytes: Long get() = installer().totalDownloadBytes
    override fun isInstalled() = installer().isInstalled()
    override fun installedBytes() = installer().installedBytes()
    override fun downloadedBytes() = installer().downloadedBytes()
    override fun install(shouldStop: () -> Boolean, progress: (Long, Long) -> Unit) = installer(shouldStop).install(progress)
    override fun delete() {
        engine.release()
        installer().delete()
    }

    override fun metered(): Boolean = connectivity?.isActiveNetworkMetered ?: false

    override fun watchUnmetered(onUnmetered: () -> Unit): () -> Unit {
        val cm = connectivity ?: return {}
        var fired = false
        val cb = object : ConnectivityManager.NetworkCallback() {
            override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) {
                if (!fired && caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED) &&
                    caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED)) {
                    fired = true
                    onUnmetered()
                }
            }
        }
        cm.registerDefaultNetworkCallback(cb)
        return { runCatching { cm.unregisterNetworkCallback(cb) } }
    }

    private val engine by lazy { PiperSpeechOutput(File(root, "installed"), app) }
    override val output: SpeechOutput get() = engine
    override fun setFallback(fallback: SpeechOutput) { engine.fallback = fallback }
    override fun release() = engine.release()
    override fun warmUp(voice: String) = engine.warmUp(voice)
}

/**
 * The Kristin and John voices on sherpa-onnx's shared speech thread, one sentence at a time into an
 * AudioTrack (apps.md "Text to speech: sherpa-onnx"). A sentence with a word outside the lexicon is
 * read by [fallback], in order (talk-mode.md "Words outside the dictionary").
 */
private class PiperSpeechOutput(private val dir: File, context: Context) : SpeechOutput {
    @Volatile var fallback: SpeechOutput? = null
    private val audio = context.getSystemService(AudioManager::class.java)
    private val generation = AtomicInteger()
    // Touched only on SherpaRuntime's thread.
    private var engine: Pair<String, OfflineTts>? = null
    private var lexicon: Set<String>? = null
    private var track: AudioTrack? = null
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

    override val available: Boolean get() = File(dir, "version").isFile
    override fun voices() = emptyList<TalkVoice>()

    override fun speak(text: String, voice: String, rate: Float, pitch: Float, onDone: () -> Unit) {
        if (!available || inCall(audio)) { onDone(); return }
        val gen = generation.get()
        SherpaRuntime.executor.execute {
            try {
                if (generation.get() == gen) speakNow(text, voice, rate, gen)
            } catch (e: Throwable) {
                voiceLog("mux voice error=${e::class.simpleName}")
            } finally {
                onDone()
                audio.abandonAudioFocusRequest(focus)
            }
        }
    }

    override fun stop() {
        generation.incrementAndGet()
        track?.let { runCatching { it.pause(); it.flush() } }
        fallback?.stop()
        audio.abandonAudioFocusRequest(focus)
    }

    /** Loads [voice] and the lexicon on the speech thread, so the first reply doesn't wait for them. */
    fun warmUp(voice: String) {
        if (!available || !voice.startsWith("mux:")) return
        SherpaRuntime.executor.execute {
            try {
                words()
                tts(voice)
            } catch (e: Throwable) {
                voiceLog("mux voice warm error=${e::class.simpleName}")
            }
        }
    }

    /** Frees the loaded voice and lexicon (Talk mode closed, or the voices deleted). */
    fun release() {
        stop()
        SherpaRuntime.executor.execute {
            engine?.second?.release()
            engine = null
            lexicon = null
            track?.release()
            track = null
        }
    }

    private fun words(): Set<String> = lexicon ?: run {
        val started = System.nanoTime()
        val set = HashSet<String>(200_000)
        File(dir, "lexicon-en-us.txt").forEachLine { line ->
            if (!line.startsWith("#")) {
                val w = line.substringBefore(" ||", "").trim().lowercase()
                if (w.isNotEmpty() && ' ' !in w) set += w
            }
        }
        voiceLog("mux voice lexicon words=${set.size} ms=${(System.nanoTime() - started) / 1_000_000}")
        set.also { lexicon = it }
    }

    private fun tts(voice: String): OfflineTts {
        engine?.takeIf { it.first == voice }?.let { return it.second }
        engine?.second?.release()
        engine = null
        val name = voice.removePrefix("mux:")
        val started = System.nanoTime()
        val tts = OfflineTts(null, OfflineTtsConfig(model = OfflineTtsModelConfig(
            vits = OfflineTtsVitsModelConfig(
                model = File(dir, "$name/model.onnx").path,
                tokens = File(dir, "$name/tokens.txt").path,
                lexicon = File(dir, "lexicon-en-us.txt").path,
            ),
            numThreads = 2,
        )))
        voiceLog("mux voice load voice=$name ms=${(System.nanoTime() - started) / 1_000_000}")
        engine = voice to tts
        return tts
    }

    private fun speakNow(text: String, voice: String, rate: Float, gen: Int) {
        val known = words()
        val plan = planMuxSpeech(text) { it in known }
        // Only a count, never the words (talk-mode.md "Words outside the dictionary").
        val fallbacks = plan.count { !it.mux }
        if (fallbacks > 0) voiceLog("mux voice system_fallback_parts=$fallbacks of ${plan.size}")
        for (part in plan) {
            if (generation.get() != gen) return
            if (part.mux) synthesize(part.text, voice, rate, gen)
            else speakWithFallback(part.text, rate, gen)
        }
    }

    /** Hands a sentence to the system voice and waits for it, so the order stays. */
    private fun speakWithFallback(text: String, rate: Float, gen: Int) {
        val fb = fallback ?: return
        val done = CountDownLatch(1)
        fb.speak(text, "", rate, 1f) { done.countDown() }
        while (generation.get() == gen && !done.await(100, TimeUnit.MILLISECONDS)) Unit
    }

    private fun synthesize(text: String, voice: String, rate: Float, gen: Int) {
        val tts = tts(voice)
        val sampleRate = tts.sampleRate()
        val t = track?.takeIf { it.sampleRate == sampleRate } ?: AudioTrack.Builder()
            .setAudioAttributes(attributes)
            .setAudioFormat(AudioFormat.Builder().setEncoding(AudioFormat.ENCODING_PCM_FLOAT)
                .setSampleRate(sampleRate).setChannelMask(AudioFormat.CHANNEL_OUT_MONO).build())
            .setTransferMode(AudioTrack.MODE_STREAM)
            .setBufferSizeInBytes(AudioTrack.getMinBufferSize(sampleRate, AudioFormat.CHANNEL_OUT_MONO, AudioFormat.ENCODING_PCM_FLOAT) * 4)
            .build().also { track?.release(); track = it }
        audio.requestAudioFocus(focus)
        t.play()
        val started = System.nanoTime()
        var samples = 0L
        var writing = 0L
        var firstChunkMs = -1L
        tts.generateWithCallback(text, sid = 0, speed = rate, callback = jniFloatCallback { chunk ->
            if (generation.get() != gen) return@jniFloatCallback 0
            if (firstChunkMs < 0) firstChunkMs = (System.nanoTime() - started) / 1_000_000
            samples += chunk.size
            val w = System.nanoTime()
            t.write(chunk, 0, chunk.size, AudioTrack.WRITE_BLOCKING)
            writing += System.nanoTime() - w
            if (generation.get() != gen) 0 else 1
        })
        // The real-time factor for the docs (talk-mode.md "Speed and memory"): generation time
        // without the blocking writes, over the audio's length; no text is logged.
        val genMs = (System.nanoTime() - started - writing) / 1_000_000
        val audioMs = samples * 1000 / sampleRate
        voiceLog("mux voice spoke audio_ms=$audioMs gen_ms=$genMs first_ms=$firstChunkMs rtf=${if (audioMs > 0) "%.3f".format(genMs.toDouble() / audioMs) else "-"}")
    }
}
