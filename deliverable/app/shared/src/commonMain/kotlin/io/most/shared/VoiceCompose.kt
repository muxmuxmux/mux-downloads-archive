package io.most.shared

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.supervisorScope
import kotlinx.coroutines.launch
import kotlinx.coroutines.selects.select
import kotlinx.coroutines.withTimeoutOrNull
import kotlin.time.TimeMark
import kotlin.time.TimeSource

// The composer's inline voice panel (views.md "Composer", "Voice"): one recording that is a voice
// note and a live transcript at once, with Send voice and Send text.

/** A container the recorder can write a voice note in (chat-networks.md "Sending media"). */
enum class VoiceFormat(val mime: String, val fileName: String) {
    OggOpus("audio/ogg; codecs=opus", "Voice message.ogg"),
    Mp4Aac("audio/mp4", "Voice message.m4a"),
}

/** Whether a recording can go out as a voice note in this chat, and in which format, or why not. */
sealed class VoiceSendability {
    data class Yes(val format: VoiceFormat) : VoiceSendability()
    data class No(val reason: String) : VoiceSendability()
}

/** Ogg Opus where the chat's voice kind takes it, else AAC in MP4, else the reason it can't be sent. */
fun voiceSendability(media: MediaFeatures?): VoiceSendability {
    val kind = media?.kinds?.get("voice") ?: return VoiceSendability.No("This chat doesn't take voice messages")
    if (kind.takes("audio/ogg")) return VoiceSendability.Yes(VoiceFormat.OggOpus)
    if (kind.takes("audio/mp4")) return VoiceSendability.Yes(VoiceFormat.Mp4Aac)
    val only = kind.mimeTypes.keys.sorted().joinToString(", ")
    return VoiceSendability.No(if (only.isBlank()) "This chat doesn't take voice messages" else "This chat takes voice messages only as $only")
}

/** The longest recording: the voice kind's limit, else 30 minutes. */
fun voiceMaxDurationMs(media: MediaFeatures?): Long =
    media?.kinds?.get("voice")?.maxDurationS?.takeIf { it > 0 }?.let { it * 1000 } ?: (30 * 60_000L)

/** PCM helpers shared by the platform recorders; pure so they are tested in common code. */
object VoicePcm {
    const val CAPTURE_RATE = 48_000
    const val SPEECH_RATE = 16_000

    /**
     * 48 kHz PCM16 to 16 kHz floats in [-1, 1] for Whisper: each output sample is the mean of three
     * input samples, a box filter that keeps speech and drops what 16 kHz can't hold. [carry] holds
     * the 0–2 samples left over from the previous call so frames of any size join up exactly.
     */
    fun downsample(pcm: ShortArray, count: Int, carry: ShortArray = ShortArray(0)): Pair<FloatArray, ShortArray> {
        val total = carry.size + count
        val outN = total / 3
        val out = FloatArray(outN)
        fun at(i: Int): Int = if (i < carry.size) carry[i].toInt() else pcm[i - carry.size].toInt()
        for (o in 0 until outN) {
            val i = o * 3
            out[o] = (at(i) + at(i + 1) + at(i + 2)) / (3f * 32768f)
        }
        val rest = ShortArray(total - outN * 3) { at(outN * 3 + it).toShort() }
        return out to rest
    }

    /** The peak of a frame, 0–100, for the level display. */
    fun level(pcm: ShortArray, count: Int): Int {
        var peak = 0
        for (i in 0 until count) {
            val v = pcm[i].toInt()
            val a = if (v < 0) -v else v
            if (a > peak) peak = a
        }
        return (peak * 100 / 32767).coerceIn(0, 100)
    }

    /** About [bars] bars, 0–1024, as MSC1767 expects: the peaks of equal slices, scaled to the loudest. */
    fun waveform(levels: List<Int>, bars: Int = 60): List<Int> {
        if (levels.isEmpty()) return emptyList()
        val step = maxOf(1, (levels.size + bars - 1) / bars)
        val peaks = levels.chunked(step).map { it.max() }
        val top = maxOf(1, peaks.max())
        return peaks.take(bars).map { it * 1024 / top }
    }

    /** The presentation time of the sample after [samples] captured samples; pauses add nothing. */
    fun presentationUs(samples: Long, rate: Int = CAPTURE_RATE): Long = samples * 1_000_000L / rate
}

/**
 * The 16 kHz speech audio of one recording, for live transcription. Samples before the settled
 * point are dropped, so a long recording keeps only its tail in memory.
 */
class SpeechBuffer {
    private var data = FloatArray(SpeechWindow.TAIL_SAMPLES)
    private var start = 0L
    private var length = 0

    /** Samples appended so far, counting the dropped ones. */
    val size: Long get() = start + length

    fun append(samples: FloatArray) {
        if (samples.isEmpty()) return
        if (length + samples.size > data.size) data = data.copyOf(maxOf(data.size * 2, length + samples.size))
        samples.copyInto(data, length)
        length += samples.size
    }

    /** Samples from [from] (absolute) to the end. */
    fun from(from: Long, count: Int = Int.MAX_VALUE): FloatArray {
        val off = (from - start).coerceIn(0L, length.toLong()).toInt()
        return data.copyOfRange(off, off + minOf(count, length - off))
    }

    /** Forgets every sample before [index] (absolute). */
    fun dropBefore(index: Long) {
        val n = (index - start).coerceIn(0L, length.toLong()).toInt()
        if (n == 0) return
        data.copyInto(data, 0, n, length)
        length -= n
        start += n
    }

    fun clear() {
        start = 0
        length = 0
    }
}

/**
 * Which audio a live pass transcribes (apps.md "Transcription"): the tail since the settled point,
 * at most [TAIL_SAMPLES]. A tail that reaches it is settled: its text joins [settled] and a new
 * tail starts where it ended.
 */
class SpeechWindow {
    companion object {
        /** 25 seconds at 16 kHz: under Whisper's 30-second window. */
        const val TAIL_SAMPLES = 25 * VoicePcm.SPEECH_RATE
    }

    private val committed = StringBuilder()
    private var lastChunk = ""
    val settled: String get() = committed.toString()
    var tail = ""
        private set
    /** The first sample of the tail. */
    var tailStart = 0L
        private set

    val text: String get() = joinText(settled, tail)
    val preview: String get() = joinText(lastChunk, tail)

    /** The samples the next pass covers, given everything recorded so far. */
    fun range(recorded: Long): LongRange = tailStart until minOf(recorded, tailStart + TAIL_SAMPLES)

    /** Records a pass over [range]; a full tail settles. */
    fun heard(range: LongRange, text: String) {
        tail = text.trim()
        if (range.last + 1 - range.first >= TAIL_SAMPLES) {
            if (tail.isNotEmpty()) {
                if (committed.isNotEmpty()) committed.append(' ')
                committed.append(tail)
                lastChunk = tail
            }
            tail = ""
            tailStart = range.last + 1
        }
    }

    /** The user's edit becomes the settled text; new speech continues after [recorded]. */
    fun replace(text: String, recorded: Long) {
        committed.clear()
        lastChunk = text.trim()
        committed.append(lastChunk)
        tail = ""
        tailStart = recorded
    }
}

private fun joinText(a: String, b: String): String = when {
    a.isBlank() -> b
    b.isBlank() -> a
    else -> "$a $b"
}

/**
 * Where a voice session's transcript sits in the composer's draft (views.md "Voice"): at the
 * cursor the session started at, joined to the user's own text by a space, which is never replaced.
 * [compose] puts a transcript in, [extract] reads it back after the user edited the draft, and
 * [clear] takes out only the session's text.
 */
class DraftSplice(base: String, cursor: Int) {
    val before: String = base.substring(0, cursor.coerceIn(0, base.length))
    val after: String = base.substring(cursor.coerceIn(0, base.length))

    private fun lead(t: String) = if (t.isBlank() || before.isEmpty() || before.last().isWhitespace()) "" else " "
    private fun trail(t: String) = if (t.isBlank() || after.isEmpty() || after.first().isWhitespace()) "" else " "

    fun compose(transcript: String): String {
        val t = transcript.trim()
        return before + lead(t) + t + trail(t) + after
    }

    /** The session's text inside [draft], or null when the user's own text around it changed. */
    fun extract(draft: String): String? {
        if (draft.length < before.length + after.length || !draft.startsWith(before) || !draft.endsWith(after)) return null
        return draft.substring(before.length, draft.length - after.length).trim()
    }

    /** [draft] without the session's text: the user's own text as it was, when it is still intact. */
    fun clear(draft: String): String = if (extract(draft) != null) before + after else draft
}

/** The live transcript's engine (apps.md "Transcription"). */
interface LiveTranscriber {
    /** Whether a speech model is installed. */
    val ready: Boolean
    /** Whether the model is being loaded into memory (talk-mode.md "Loading speech"). */
    val loading: Boolean get() = false
    /** Starts loading the model in the background, if it isn't loaded; returns at once. */
    fun warmUp() {}
    /** Transcribes 16 kHz mono samples, signaling immediately before inference starts. */
    suspend fun transcribe(samples: FloatArray, onInferenceStarted: () -> Unit): String
    suspend fun transcribeChunk(samples: FloatArray, onInferenceStarted: () -> Unit): String =
        transcribe(samples, onInferenceStarted)
}

/** Where the voice panel is. */
enum class VoicePhase { Starting, Recording, Paused, Stopped, Sending, Closed }

/**
 * One voice panel session: the recorder, the live transcript and the controls' rules. The panel
 * composable calls [tick] about ten times a second and [transcribeIfDue] about every two seconds;
 * the platform recorder does the capture.
 *
 * [transcriber] turns 16 kHz samples into text; it is not ready without a speech model.
 */
class VoiceSession(
    private val recorder: VoiceRecorder,
    val sendability: VoiceSendability,
    private val maxDurationMs: Long,
    private val transcriber: LiveTranscriber,
    private val scope: CoroutineScope,
    private val clock: TimeSource = TimeSource.Monotonic,
    private val talk: Boolean = false,
    private val captureFormat: VoiceFormat? = (sendability as? VoiceSendability.Yes)?.format,
) {
    var phase by mutableStateOf(VoicePhase.Starting)
        private set
    var elapsedMs by mutableLongStateOf(0L)
        private set
    /** The recent levels, oldest first, for the scrolling bars. */
    var levels by mutableStateOf(List(LEVEL_BARS) { 0 })
        private set
    /** The transcript shown: the user's edit, or the live text. */
    var transcript by mutableStateOf("")
        private set
    var edited by mutableStateOf(false)
        private set
    var transcribing by mutableStateOf(false)
        private set
    /** Set once the recording reached its limit. */
    var limitReached by mutableStateOf(false)
        private set
    var error by mutableStateOf<String?>(null)
    /** Set while a pass waits for the engine and prepares its model. */
    var waitingForModel by mutableStateOf(false)
        private set
    val hasSpeechModel: Boolean get() = transcriber.ready

    private val window = SpeechWindow()
    private var pass: SpeechPass? = null
    private var transcribedUpTo by mutableLongStateOf(-1L)
    private var file: PickedFile? = null
    /** Bumped by an edit, so a pass that started before it is dropped. */
    private var generation = 0

    val canSendVoice: Boolean
        get() = sendability is VoiceSendability.Yes && phase in setOf(VoicePhase.Recording, VoicePhase.Paused, VoicePhase.Stopped) && elapsedMs >= MIN_VOICE_MS
    val canSendText: Boolean
        get() = phase in setOf(VoicePhase.Recording, VoicePhase.Paused, VoicePhase.Stopped) && (transcript.isNotBlank() || (phase == VoicePhase.Recording && hasSpeechModel))

    fun start() {
        // The model loads while the user speaks, if it didn't already (talk-mode.md "Loading speech").
        transcriber.warmUp()
        val started = { if (phase == VoicePhase.Starting) phase = VoicePhase.Recording }
        val failed: (String) -> Unit = { error = it; close() }
        if (talk) recorder.startTalk(captureFormat, started, failed)
        else recorder.start(captureFormat, started, failed)
    }

    fun tick() {
        if (phase != VoicePhase.Recording) return
        elapsedMs = recorder.elapsedMs
        levels = levels.drop(1) + recorder.level()
        // Without a speech model nothing reads the speech audio, so none is kept.
        if (!talk && !transcriber.ready) recorder.dropSpeechBefore(recorder.speechSampleCount)
        if (talk && recorder.recordingError != null) {
            stopRecording()
            error = recorder.recordingError
            pass?.job?.cancel()
            return
        }
        if (!talk && elapsedMs >= maxDurationMs) {
            limitReached = true
            stop()
        }
    }

    /** Starts a live pass when new speech arrived and none is running. */
    fun transcribeIfDue() {
        if (!transcriber.ready || phase != VoicePhase.Recording) return
        if (recorder.speechSampleCount - window.tailStart < VoicePcm.SPEECH_RATE) return
        nextPass()
    }

    private class SpeechPass(val started: CompletableDeferred<TimeMark>, val job: Job) {
        suspend fun awaitInference(): Boolean = select {
            started.onAwait { true }
            job.onJoin { false }
        }
    }

    private fun nextPass(): SpeechPass? {
        pass?.takeIf { it.job.isActive }?.let { return it }
        val recorded = recorder.speechSampleCount
        if (recorded <= transcribedUpTo || recorded <= window.tailStart) return null
        return runPass(recorded).also { pass = it }
    }

    private fun runPass(recorded: Long): SpeechPass {
        val started = CompletableDeferred<TimeMark>()
        val job = scope.launch {
            val range = window.range(recorded)
            if (range.isEmpty()) return@launch
            transcribing = true
            waitingForModel = true
            error = null
            val gen = generation
            try {
                // Whisper drops input under a second, so a short last tail is padded with silence.
                val n = (range.last + 1 - range.first).toInt()
                val chunk = recorder.speechChunk(range.first, n)
                val samples = if (n < VoicePcm.SPEECH_RATE) chunk.copyOf(VoicePcm.SPEECH_RATE) else chunk
                val text = recognize(samples, started)
                voiceLog("voice pass samples_s=${n / VoicePcm.SPEECH_RATE} ms=${started.await().elapsedNow().inWholeMilliseconds} ok=true")
                if (phase == VoicePhase.Closed || gen != generation) return@launch
                window.heard(range, text)
                if (!talk) recorder.dropSpeechBefore(window.tailStart)
                transcribedUpTo = range.last + 1
                transcript = if (talk) window.preview else window.text
            } catch (e: Exception) {
                e.rethrowCancellation()
                voiceLog("voice pass error=${e::class.simpleName}")
                error = e.message ?: "Transcription failed"
            } finally {
                waitingForModel = false
                transcribing = false
            }
        }
        return SpeechPass(started, job)
    }

    private suspend fun recognize(samples: FloatArray, started: CompletableDeferred<TimeMark>): String = supervisorScope {
        val result = async {
            val signal: () -> Unit = { started.complete(clock.markNow()) }
            if (talk) transcriber.transcribeChunk(samples, signal) else transcriber.transcribe(samples, signal)
        }
        try {
            suspend fun waitForStart() = select<TimeMark> {
                started.onAwait { it }
                result.onAwait { error("The speech engine did not signal recognition") }
            }
            if (talk) {
                waitForStart()
                waitingForModel = false
                return@supervisorScope result.await()
            }
            val start = withTimeoutOrNull(LOAD_TIMEOUT_MS) { waitForStart() } ?: throw IllegalStateException("Speech preparation timed out. Check the speech model in Talk settings and retry.")
            waitingForModel = false
            val remaining = PASS_TIMEOUT_MS - start.elapsedNow().inWholeMilliseconds
            withTimeoutOrNull(remaining.coerceAtLeast(1)) { result.await() }
                ?: throw IllegalStateException("Transcription is taking too long")
        } finally {
            result.cancel()
        }
    }

    /** Finishes the remaining audio, spending the wait budget only during recognition. */
    private suspend fun finishTranscript(timeoutMs: Long? = null, keepTranscribing: Boolean = false) {
        var remaining = timeoutMs
        while (phase != VoicePhase.Closed && transcriber.ready && (remaining == null || remaining > 0)) {
            val before = transcribedUpTo
            val current = nextPass() ?: break
            val began = current.awaitInference()
            val budget = remaining
            if (budget == null || !began) {
                current.job.join()
            } else {
                val waited = clock.markNow()
                val done = withTimeoutOrNull(budget) { current.job.join(); true } == true
                if (!done) {
                    if (!keepTranscribing) current.job.cancel()
                    break
                }
                remaining = budget - waited.elapsedNow().inWholeMilliseconds
            }
            if (transcribedUpTo == before) break
        }
    }

    fun pause() {
        if (phase != VoicePhase.Recording) return
        recorder.pause()
        phase = VoicePhase.Paused
        elapsedMs = recorder.elapsedMs
        scope.launch { finishTranscript() }
    }

    fun resume() {
        if (phase != VoicePhase.Paused || limitReached) return
        recorder.resume()
        phase = VoicePhase.Recording
    }

    /** Ends the recording; the panel stays open with the voice note and transcript. */
    fun stop() {
        if (phase != VoicePhase.Recording && phase != VoicePhase.Paused) return
        stopRecording()
        scope.launch { finishTranscript() }
    }

    private fun stopRecording() {
        file = recorder.stop()
        elapsedMs = recorder.elapsedMs
        phase = VoicePhase.Stopped
    }

    val transcribedMs: Long get() = maxOf(0L, transcribedUpTo) / (VoicePcm.SPEECH_RATE / 1000)
    val captureError: String? get() = recorder.recordingError
    var completeTalkTranscript by mutableStateOf<String?>(null)
        private set

    /** Complete every pending chunk before Talk can submit the transcript. */
    suspend fun finishTalk(needsTranscript: Boolean): Boolean {
        if (phase == VoicePhase.Recording || phase == VoicePhase.Paused) stopRecording()
        if (phase == VoicePhase.Closed || captureError != null) return false
        phase = VoicePhase.Sending
        if (!needsTranscript) return true
        if (!hasSpeechModel) {
            error = "A transcript needs a speech model"
            return false
        }
        val complete = awaitTranscript(null)
        if (complete) {
            transcript = window.text
            completeTalkTranscript = transcript
        }
        return complete
    }

    fun cancelTranscription() {
        pass?.job?.cancel()
    }

    /**
     * The user changed the session's text (in the panel or the composer): it becomes the settled
     * transcript and new speech continues after it.
     */
    fun edit(text: String) {
        if (phase == VoicePhase.Closed || phase == VoicePhase.Sending || text == transcript) return
        transcript = text
        edited = true
        generation++
        window.replace(text, recorder.speechSampleCount)
        recorder.dropSpeechBefore(window.tailStart)
        transcribedUpTo = recorder.speechSampleCount
    }

    /** Clear asks first when there is more than 10 seconds of audio or an edited transcript. */
    val clearNeedsConfirmation: Boolean get() = elapsedMs > 10_000 || edited

    /** Discards the audio and the transcript and closes the panel. */
    fun clear() {
        error = null
        close()
    }

    /** Stops if needed and hands over the voice note; null when it was too short or failed. */
    suspend fun takeVoice(): PickedFile? {
        if (!canSendVoice) return null
        if (phase == VoicePhase.Recording || phase == VoicePhase.Paused) stop()
        val f = file ?: return null
        phase = VoicePhase.Sending
        return f
    }

    /** Stops if needed and finishes the transcript; the panel is then sending or inserting it. */
    suspend fun finish(keepTranscribing: Boolean = false, transcriptTimeoutMs: Long = FINISH_WAIT_MS): String {
        if (phase == VoicePhase.Recording || phase == VoicePhase.Paused) {
            stopRecording()
        }
        if (phase != VoicePhase.Stopped) return transcript.trim()
        phase = VoicePhase.Sending
        awaitTranscript(transcriptTimeoutMs, keepTranscribing)
        return transcript.trim()
    }

    /** Whether recorded speech still needs a pass after the last release or retry. */
    var transcriptIncomplete by mutableStateOf(false)
        private set

    /** Waits up to [timeoutMs] of inference, with a separate preparation deadline inside each pass. */
    suspend fun awaitTranscript(timeoutMs: Long?, keepTranscribing: Boolean = false): Boolean {
        finishTranscript(timeoutMs, keepTranscribing)
        transcriptIncomplete = (talk || transcriber.ready) && recorder.speechSampleCount > maxOf(0L, transcribedUpTo)
        voiceLog("voice finish complete=${!transcriptIncomplete}")
        return !transcriptIncomplete
    }

    /** [finish], for a composer without a draft of its own: the text to send, or null when empty. */
    suspend fun takeText(): String? {
        if (!canSendText) return null
        return finish().takeIf { it.isNotEmpty() }
    }

    /** The voice note once the recording stopped, for Talk mode's send after [finish]. */
    val recordedFile: PickedFile? get() = file

    /** A send was refused: the panel stays open, stopped, with the same audio and text. */
    fun sendFailed(message: String?) {
        if (phase == VoicePhase.Sending) phase = VoicePhase.Stopped
        error = message
    }

    /** Pauses on leaving the app (views.md "Voice"). */
    fun onBackground() = pause()

    /** Closes the panel and deletes the audio. */
    fun close() {
        if (phase == VoicePhase.Closed) return
        phase = VoicePhase.Closed
        pass?.job?.cancel()
        recorder.cancel()
        file?.let { recorder.discard(it) }
        file = null
    }

    companion object {
        const val LEVEL_BARS = 48
        const val MIN_VOICE_MS = 500L
        /** How long a release waits for the final transcript before sending what it has. */
        const val FINISH_WAIT_MS = 4_000L
        /** The longest one transcription pass may take, after the model is loaded. */
        const val PASS_TIMEOUT_MS = 30_000L
        /** The longest a pass may wait to acquire the engine and prepare its model. */
        const val LOAD_TIMEOUT_MS = 60_000L
    }
}
