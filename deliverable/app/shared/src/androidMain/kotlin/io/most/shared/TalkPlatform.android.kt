package io.most.shared

import android.content.Context
import android.content.Intent
import android.media.AudioAttributes
import android.media.AudioFocusRequest
import android.media.AudioManager
import android.media.session.MediaSession
import android.media.session.PlaybackState
import android.os.Bundle
import android.speech.tts.TextToSpeech
import android.speech.tts.UtteranceProgressListener
import android.view.KeyEvent
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicInteger

/**
 * The system TextToSpeech for Talk mode (talk-mode.md): offline voices only, with transient
 * audio focus that lets other audio duck while it speaks, and that stops speaking when another
 * app takes focus.
 */
private class AndroidSpeechOutput(context: Context) : SpeechOutput {
    private val app = context.applicationContext
    private val audio = app.getSystemService(AudioManager::class.java)
    @Volatile private var ready = false
    private var failed = false
    private var generation = 0
    private val waiting = ArrayList<(Boolean) -> Unit>()
    private val done = ConcurrentHashMap<String, () -> Unit>()
    private val ids = AtomicInteger()
    private val attributes = AudioAttributes.Builder()
        .setUsage(AudioAttributes.USAGE_ASSISTANT)
        .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
        .build()
    private val focus = AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN_TRANSIENT_MAY_DUCK)
        .setAudioAttributes(attributes)
        .setOnAudioFocusChangeListener { change ->
            // A call or another player took over: stop reading (talk-mode.md "Audio, screen and battery").
            if (change == AudioManager.AUDIOFOCUS_LOSS || change == AudioManager.AUDIOFOCUS_LOSS_TRANSIENT) stop()
        }
        .build()
    private val tts: TextToSpeech = TextToSpeech(app) { status ->
        val run = synchronized(waiting) {
            ready = status == TextToSpeech.SUCCESS
            failed = !ready
            waiting.toList().also { waiting.clear() }
        }
        run.forEach { it(ready) }
    }

    init {
        tts.setAudioAttributes(attributes)
        tts.setOnUtteranceProgressListener(object : UtteranceProgressListener() {
            override fun onStart(utteranceId: String?) {}
            override fun onDone(utteranceId: String?) = finished(utteranceId)
            override fun onStop(utteranceId: String?, interrupted: Boolean) = finished(utteranceId)
            @Deprecated("Deprecated in Java")
            override fun onError(utteranceId: String?) = finished(utteranceId)
            override fun onError(utteranceId: String?, errorCode: Int) = finished(utteranceId)
        })
    }

    private fun finished(id: String?) {
        done.remove(id ?: return)?.invoke()
        if (done.isEmpty()) audio.abandonAudioFocusRequest(focus)
    }

    override val available: Boolean get() = ready

    private fun offline(): List<android.speech.tts.Voice> = runCatching { tts.voices.orEmpty() }.getOrDefault(emptySet()).filter { v ->
        !v.isNetworkConnectionRequired &&
            TextToSpeech.Engine.KEY_FEATURE_NOT_INSTALLED !in v.features.orEmpty() &&
            TextToSpeech.Engine.KEY_FEATURE_NETWORK_SYNTHESIS !in v.features.orEmpty()
    }

    override fun voices(): List<TalkVoice> {
        if (!ready) return emptyList()
        // "en-US-language" names are aliases of a locale's default voice; the real voices are listed too.
        return offline().filterNot { it.name.endsWith("-language") }.map { v ->
            val region = v.locale.getDisplayCountry(java.util.Locale.ENGLISH)
            // "en-us-x-iom-local" names the voice by its code, "iom".
            val code = v.name.removeSuffix("-local").substringAfterLast("-x-", v.name).uppercase()
            TalkVoice(v.name, listOf(region, "Voice $code").filter { it.isNotBlank() }.joinToString(" · "),
                language = v.locale.getDisplayLanguage(java.util.Locale.ENGLISH), languageCode = v.locale.language)
        }
    }

    override fun speak(text: String, voice: String, rate: Float, pitch: Float, onDone: () -> Unit) {
        // Nothing is read during a phone call (talk-mode.md "Audio, screen and battery").
        if (inCall(audio)) { onDone(); return }
        val queuedAt = synchronized(waiting) { generation }
        val go: (Boolean) -> Unit = { initialized ->
            synchronized(waiting) play@{
                if (queuedAt != generation) return@play
                val voices = if (initialized) offline() else emptyList()
                val default = if (initialized) tts.defaultVoice else null
                val pick = voices.firstOrNull { it.name == voice }
                    ?: voices.firstOrNull { it.name == default?.name }
                    ?: voices.firstOrNull { it.locale.language == default?.locale?.language }
                    ?: voices.firstOrNull()
                if (pick == null || tts.setVoice(pick) != TextToSpeech.SUCCESS) {
                    onDone()
                    return@play
                }
                tts.setSpeechRate(rate)
                tts.setPitch(pitch)
                val id = "talk-${ids.incrementAndGet()}"
                done[id] = onDone
                audio.requestAudioFocus(focus)
                if (tts.speak(text, TextToSpeech.QUEUE_ADD, Bundle(), id) != TextToSpeech.SUCCESS) finished(id)
            }
        }
        val initialized = synchronized(waiting) {
            if (ready || failed) ready else { waiting += go; null }
        }
        initialized?.let(go)
    }

    override fun stop() {
        val pending = synchronized(waiting) {
            generation++
            waiting.clear()
            runCatching { tts.stop() }
            done.values.toList().also { done.clear() }
        }
        pending.forEach { it() }
        audio.abandonAudioFocusRequest(focus)
    }

    fun release() {
        stop()
        runCatching { tts.shutdown() }
    }
}

internal fun inCall(audio: AudioManager): Boolean =
    audio.mode == AudioManager.MODE_IN_CALL || audio.mode == AudioManager.MODE_IN_COMMUNICATION || audio.mode == AudioManager.MODE_RINGTONE

@Composable
actual fun rememberSpeechOutput(): SpeechOutput {
    val context = LocalContext.current
    val output = remember { AndroidSpeechOutput(context) }
    DisposableEffect(output) { onDispose { output.release() } }
    return output
}

@Composable
actual fun KeepScreenOn(enabled: Boolean) {
    val view = LocalView.current
    DisposableEffect(view, enabled) {
        view.keepScreenOn = enabled
        onDispose { view.keepScreenOn = false }
    }
}

/**
 * A media session that takes the headset's play/pause button while Talk mode is on. Android sends
 * media buttons to the session that played audio last; whether every headset reaches mux while
 * another app last played is unverified (talk-mode.md).
 */
@Composable
actual fun HeadsetTalkButton(enabled: Boolean, onPress: () -> Unit) {
    if (!enabled) return
    val context = LocalContext.current
    val press by rememberUpdatedState(onPress)
    DisposableEffect(context) {
        val session = MediaSession(context.applicationContext, "mux-talk")
        session.setCallback(object : MediaSession.Callback() {
            override fun onMediaButtonEvent(mediaButtonIntent: Intent): Boolean {
                @Suppress("DEPRECATION")
                val key = mediaButtonIntent.getParcelableExtra<KeyEvent>(Intent.EXTRA_KEY_EVENT) ?: return false
                if (key.action != KeyEvent.ACTION_DOWN || key.repeatCount > 0) return true
                return when (key.keyCode) {
                    KeyEvent.KEYCODE_HEADSETHOOK, KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE,
                    KeyEvent.KEYCODE_MEDIA_PLAY, KeyEvent.KEYCODE_MEDIA_PAUSE -> { press(); true }
                    else -> false
                }
            }
        })
        session.setPlaybackState(PlaybackState.Builder()
            .setActions(PlaybackState.ACTION_PLAY_PAUSE or PlaybackState.ACTION_PLAY or PlaybackState.ACTION_PAUSE)
            .setState(PlaybackState.STATE_PAUSED, 0, 1f)
            .build())
        session.isActive = true
        onDispose {
            session.isActive = false
            session.release()
        }
    }
}
