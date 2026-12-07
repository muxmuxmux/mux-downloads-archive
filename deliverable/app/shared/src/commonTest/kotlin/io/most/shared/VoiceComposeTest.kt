package io.most.shared

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertContentEquals
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** A recorder driven by the test: [feed] stands in for the microphone. */
class FakeVoiceRecorder(override val available: Boolean = true) : VoiceRecorder {
    var format: VoiceFormat? = null
    var started = 0
    var paused = false
    var running = false
    var cancelled = 0
    val discarded = mutableListOf<String>()
    var nextLevel = 40
    var failStart: String? = null
    private val speech = SpeechBuffer()
    override var elapsedMs = 0L

    override fun start(format: VoiceFormat?, onStarted: () -> Unit, onError: (String) -> Unit) {
        failStart?.let { onError(it); return }
        this.format = format
        started++
        running = true
        onStarted()
    }
    override fun pause() { paused = true }
    override fun resume() { paused = false }
    override fun stop(): PickedFile? {
        if (!running) return null
        running = false
        val f = format ?: return null
        return if (elapsedMs < VoiceSession.MIN_VOICE_MS) null
        else PickedFile("/tmp/voice.${if (f == VoiceFormat.Mp4Aac) "m4a" else "ogg"}", f.mime, f.fileName, durationMs = elapsedMs.toInt())
    }
    override fun cancel() { running = false; cancelled++ }
    override fun discard(file: PickedFile) { discarded += file.path }
    override fun level() = if (paused) 0 else nextLevel
    override val speechSampleCount: Long get() = speech.size
    override fun speechSamples(from: Long) = speech.from(from)
    override fun speechChunk(from: Long, count: Int) = speech.from(from, count)
    override fun dropSpeechBefore(index: Long) = speech.dropBefore(index)

    /** [seconds] of speech arrive; ignored while paused or stopped, as on a phone. */
    fun feed(seconds: Double) {
        if (!running || paused) return
        speech.append(FloatArray((seconds * VoicePcm.SPEECH_RATE).toInt()) { 0.1f })
        elapsedMs += (seconds * 1000).toLong()
    }
}

/** Hears "w1 w2 …", one word per second of audio it is given (padding included). */
class FakeTranscriber(override var ready: Boolean = true) : LiveTranscriber {
    val passes = mutableListOf<Int>()
    var gate: CompletableDeferred<Unit>? = null
    /** The model is loading until this completes (talk-mode.md "Loading speech"). */
    var loadGate: CompletableDeferred<Unit>? = null
    /** An earlier, abandoned pass holds the engine until this completes. */
    var busy: CompletableDeferred<Unit>? = null
    var warmUps = 0
    override val loading: Boolean get() = loadGate?.isCompleted == false
    override fun warmUp() { warmUps++ }
    override suspend fun transcribe(samples: FloatArray, onInferenceStarted: () -> Unit): String {
        loadGate?.await()
        busy?.await()
        onInferenceStarted()
        gate?.await()
        passes += samples.size
        val words = samples.size / VoicePcm.SPEECH_RATE
        return (1..words).joinToString(" ") { "w$it" }
    }
}

@OptIn(ExperimentalCoroutinesApi::class)
class VoiceComposeTest {
    private val ogg = MediaFeatures(kinds = mapOf("voice" to MediaKind(mapOf("audio/ogg" to 2), maxDurationS = 60)))

    private fun TestScope.session(
        media: MediaFeatures? = ogg,
        recorder: FakeVoiceRecorder = FakeVoiceRecorder(),
        transcriber: FakeTranscriber = FakeTranscriber(),
    ): Triple<VoiceSession, FakeVoiceRecorder, FakeTranscriber> {
        val s = VoiceSession(recorder, voiceSendability(media), voiceMaxDurationMs(media), transcriber,
            CoroutineScope(StandardTestDispatcher(testScheduler)), testScheduler.timeSource)
        s.start()
        return Triple(s, recorder, transcriber)
    }

    // ---- capability gating ----

    @Test
    fun oggIsPreferredWhereTheChatTakesIt() {
        val both = MediaFeatures(kinds = mapOf("voice" to MediaKind(mapOf("audio/mp4" to 2, "audio/ogg" to 2))))
        assertEquals(VoiceSendability.Yes(VoiceFormat.OggOpus), voiceSendability(both))
        assertEquals(VoiceSendability.Yes(VoiceFormat.OggOpus), voiceSendability(MediaFeatures(kinds = mapOf("voice" to MediaKind(mapOf("audio/*" to 1))))))
    }

    @Test
    fun mp4IsUsedWhereTheChatTakesOnlyThat() {
        val mp4 = MediaFeatures(kinds = mapOf("voice" to MediaKind(mapOf("audio/mp4" to 2))))
        assertEquals(VoiceSendability.Yes(VoiceFormat.Mp4Aac), voiceSendability(mp4))
    }

    @Test
    fun voiceIsRefusedWithAReason() {
        val none = voiceSendability(MediaFeatures(kinds = mapOf("file" to MediaKind(mapOf("*/*" to 2)))))
        assertEquals("This chat doesn't take voice messages", assertIs<VoiceSendability.No>(none).reason)
        assertIs<VoiceSendability.No>(voiceSendability(null))
        val amr = voiceSendability(MediaFeatures(kinds = mapOf("voice" to MediaKind(mapOf("audio/amr" to 2)))))
        assertEquals("This chat takes voice messages only as audio/amr", assertIs<VoiceSendability.No>(amr).reason)
    }

    @Test
    fun maximumDurationComesFromTheVoiceKind() {
        assertEquals(60_000, voiceMaxDurationMs(ogg))
        assertEquals(30 * 60_000L, voiceMaxDurationMs(null))
        assertEquals(30 * 60_000L, voiceMaxDurationMs(MediaFeatures(kinds = mapOf("voice" to MediaKind(mapOf("audio/ogg" to 2))))))
    }

    @Test
    fun aChatWithoutVoiceRecordsForTheTranscriptOnly() = runTest {
        val (s, rec) = session(media = MediaFeatures())
        assertNull(rec.format, "no voice-note encoder without a voice kind")
        rec.feed(3.0); s.tick()
        assertFalse(s.canSendVoice)
        s.transcribeIfDue(); advanceUntilIdle()
        assertTrue(s.canSendText)
    }

    @Test
    fun theRecorderGetsTheChosenFormat() = runTest {
        val (_, rec) = session(media = MediaFeatures(kinds = mapOf("voice" to MediaKind(mapOf("audio/mp4" to 2)))))
        assertEquals(VoiceFormat.Mp4Aac, rec.format)
    }

    // ---- state machine ----

    @Test
    fun recordShowsTimeLevelAndLiveTranscript() = runTest {
        val (s, rec, tr) = session()
        assertEquals(VoicePhase.Recording, s.phase)
        rec.feed(2.0); s.tick()
        assertEquals(2000, s.elapsedMs)
        assertEquals(40, s.levels.last())
        s.transcribeIfDue(); advanceUntilIdle()
        assertEquals("w1 w2", s.transcript)
        rec.feed(1.0); s.tick(); s.transcribeIfDue(); advanceUntilIdle()
        assertEquals("w1 w2 w3", s.transcript)
        assertEquals(2, tr.passes.size)
    }

    @Test
    fun noPassRunsWithoutNewAudioOrWhileOneRuns() = runTest {
        val (s, rec, tr) = session()
        rec.feed(2.0)
        tr.gate = CompletableDeferred()
        // runCurrent, not advanceUntilIdle: idling would skip past the pass timeout while gated.
        s.transcribeIfDue(); runCurrent()
        rec.feed(2.0)
        s.transcribeIfDue(); runCurrent()
        tr.gate!!.complete(Unit); advanceUntilIdle()
        assertEquals(1, tr.passes.size)
        s.transcribeIfDue(); advanceUntilIdle()
        s.transcribeIfDue(); advanceUntilIdle()
        assertEquals(2, tr.passes.size, "a pass with nothing new is skipped")
    }

    @Test
    fun aLongRecordingSettlesItsTailAndKeepsOnlyTheRestInMemory() = runTest {
        val (s, rec, tr) = session(media = MediaFeatures())
        rec.feed(30.0); s.tick()
        s.transcribeIfDue(); advanceUntilIdle()
        assertEquals(SpeechWindow.TAIL_SAMPLES, tr.passes.single(), "one pass covers at most 25 seconds")
        assertEquals(5 * VoicePcm.SPEECH_RATE, rec.speechSamples(0).size, "the settled audio is dropped")
        s.transcribeIfDue(); advanceUntilIdle()
        assertEquals((1..25).joinToString(" ") { "w$it" } + " w1 w2 w3 w4 w5", s.transcript)
    }

    @Test
    fun pauseStopsBothAndResumeContinues() = runTest {
        val (s, rec) = session()
        rec.feed(2.0); s.tick()
        s.pause(); advanceUntilIdle()
        assertEquals(VoicePhase.Paused, s.phase)
        assertTrue(rec.paused)
        assertEquals("w1 w2", s.transcript, "pausing finishes the transcript so far")
        rec.feed(5.0); s.tick()
        assertEquals(2000, s.elapsedMs, "nothing is recorded while paused")
        s.resume()
        assertEquals(VoicePhase.Recording, s.phase)
        assertFalse(rec.paused)
        rec.feed(1.0); s.tick(); s.transcribeIfDue(); advanceUntilIdle()
        assertEquals("w1 w2 w3", s.transcript)
    }

    @Test
    fun anEditSurvivesResumeAndNewSpeechFollowsIt() = runTest {
        val (s, rec) = session()
        rec.feed(2.0)
        s.pause(); advanceUntilIdle()
        s.edit("Hello there")
        assertTrue(s.edited)
        s.resume()
        rec.feed(1.0); s.tick(); s.transcribeIfDue(); advanceUntilIdle()
        assertEquals("Hello there w1", s.transcript)
    }

    @Test
    fun anEditWhileRecordingIsKeptAndSpeechContinuesAfterIt() = runTest {
        val (s, rec, tr) = session()
        rec.feed(2.0); s.transcribeIfDue(); advanceUntilIdle()
        s.edit("typed")
        assertEquals("typed", s.transcript)
        rec.feed(1.0); s.transcribeIfDue(); advanceUntilIdle()
        assertEquals("typed w1", s.transcript)
        assertEquals(VoicePcm.SPEECH_RATE, tr.passes.last(), "only the speech after the edit is transcribed")
    }

    @Test
    fun aPassThatStartedBeforeAnEditIsDropped() = runTest {
        val (s, rec, tr) = session()
        rec.feed(2.0)
        tr.gate = CompletableDeferred()
        s.transcribeIfDue(); runCurrent()
        s.edit("mine")
        tr.gate!!.complete(Unit); advanceUntilIdle()
        assertEquals("mine", s.transcript)
    }

    @Test
    fun clearDiscardsEverythingAndAsksOnlyWhenLong() = runTest {
        val (s, rec) = session()
        rec.feed(4.0); s.tick()
        assertFalse(s.clearNeedsConfirmation)
        rec.feed(7.0); s.tick()
        assertTrue(s.clearNeedsConfirmation, "more than 10 seconds asks first")
        s.clear()
        assertEquals(VoicePhase.Closed, s.phase)
        assertEquals(1, rec.cancelled)

        val (s2, rec2) = session()
        rec2.feed(1.0)
        s2.pause(); advanceUntilIdle()
        s2.edit("mine")
        assertTrue(s2.clearNeedsConfirmation, "an edited transcript asks first")
        s2.stop(); advanceUntilIdle()
        s2.clear()
        assertEquals(listOf("/tmp/voice.ogg"), rec2.discarded, "a stopped note is deleted on Clear")
    }

    @Test
    fun stopKeepsThePanelOpenWithTheNote() = runTest {
        val (s, rec) = session()
        rec.feed(3.0)
        s.stop(); advanceUntilIdle()
        assertEquals(VoicePhase.Stopped, s.phase)
        assertEquals("w1 w2 w3", s.transcript)
        assertTrue(s.canSendVoice)
        assertTrue(s.canSendText)
        assertFalse(rec.running)
    }

    @Test
    fun sendVoiceHandsOverTheNote() = runTest {
        val (s, rec) = session()
        rec.feed(3.0); s.tick()
        var file: PickedFile? = null
        launch { file = s.takeVoice() }
        advanceUntilIdle()
        assertEquals(VoiceFormat.OggOpus.mime, assertNotNull(file).mime)
        assertEquals(3000, file!!.durationMs)
        assertEquals(VoicePhase.Sending, s.phase)
        s.close()
        assertEquals(VoicePhase.Closed, s.phase)
    }

    @Test
    fun sendTextFinishesTheTranscriptFirst() = runTest {
        val (s, rec, tr) = session()
        rec.feed(2.0); s.transcribeIfDue(); advanceUntilIdle()
        rec.feed(2.0)
        var text: String? = null
        launch { text = s.takeText() }
        advanceUntilIdle()
        assertEquals("w1 w2 w3 w4", text)
        assertEquals(2, tr.passes.size)
        assertFalse(rec.running, "sending text stops the recording")
    }

    @Test
    fun sendTextSendsTheEditedText() = runTest {
        val (s, rec) = session()
        rec.feed(2.0)
        s.stop(); advanceUntilIdle()
        s.edit("  Edited message  ")
        var text: String? = null
        launch { text = s.takeText() }
        advanceUntilIdle()
        assertEquals("Edited message", text)
    }

    @Test
    fun aRefusedSendKeepsThePanel() = runTest {
        val (s, rec) = session()
        rec.feed(2.0); s.tick()
        launch { s.takeVoice() }
        advanceUntilIdle()
        s.sendFailed("No network")
        assertEquals(VoicePhase.Stopped, s.phase)
        assertEquals("No network", s.error)
        assertTrue(s.canSendVoice)
    }

    @Test
    fun aTooShortRecordingCannotBeSentAsVoice() = runTest {
        val (s, rec) = session()
        rec.feed(0.2); s.tick()
        assertFalse(s.canSendVoice)
    }

    @Test
    fun withoutASpeechModelOnlyVoiceCanBeSent() = runTest {
        val (s, rec, tr) = session(transcriber = FakeTranscriber(ready = false))
        rec.feed(3.0); s.tick(); s.transcribeIfDue(); advanceUntilIdle()
        assertFalse(s.hasSpeechModel)
        assertTrue(tr.passes.isEmpty())
        assertFalse(s.canSendText)
        assertTrue(s.canSendVoice)
        assertEquals(0, rec.speechSamples(0).size, "speech is not kept without a model")
    }

    @Test
    fun theLimitStopsTheRecording() = runTest {
        val (s, rec) = session()
        rec.feed(61.0); s.tick()
        assertTrue(s.limitReached)
        assertEquals(VoicePhase.Stopped, s.phase)
        s.resume()
        assertEquals(VoicePhase.Stopped, s.phase)
    }

    @Test
    fun leavingTheAppPauses() = runTest {
        val (s, rec) = session()
        rec.feed(1.0)
        s.onBackground()
        assertEquals(VoicePhase.Paused, s.phase)
        assertTrue(rec.paused)
    }

    @Test
    fun aStartFailureClosesWithTheReason() = runTest {
        val (s) = session(recorder = FakeVoiceRecorder().apply { failStart = "mux needs the microphone to record" })
        assertEquals(VoicePhase.Closed, s.phase)
        assertEquals("mux needs the microphone to record", s.error)
    }

    // ---- format conversion ----

    @Test
    fun downsamplingAveragesTriplesAndCarriesTheRest() {
        val pcm = shortArrayOf(3000, 3000, 3000, -6000, -6000, -6000, 100)
        val (out, rest) = VoicePcm.downsample(pcm, pcm.size)
        assertEquals(2, out.size)
        assertEquals(3000f / 32768f, out[0], 1e-6f)
        assertEquals(-6000f / 32768f, out[1], 1e-6f)
        assertContentEquals(shortArrayOf(100), rest)
        val (next, rest2) = VoicePcm.downsample(shortArrayOf(200, 300, 9), 3, rest)
        assertEquals(200f / 32768f, next.single(), 1e-6f)
        assertContentEquals(shortArrayOf(9), rest2)
    }

    @Test
    fun downsamplingKeepsTheRateExactAcrossFrames() {
        var carry = ShortArray(0)
        var total = 0
        repeat(50) {
            val (out, rest) = VoicePcm.downsample(ShortArray(961), 961, carry)
            total += out.size
            carry = rest
        }
        assertEquals(50 * 961 / 3, total)
    }

    @Test
    fun levelIsThePeakOutOf100() {
        assertEquals(0, VoicePcm.level(ShortArray(10), 10))
        assertEquals(100, VoicePcm.level(shortArrayOf(0, Short.MIN_VALUE), 2))
        assertEquals(50, VoicePcm.level(shortArrayOf(100, -16384, 99), 3))
        assertEquals(0, VoicePcm.level(shortArrayOf(0, 32767), 1), "only the read samples count")
    }

    @Test
    fun waveformHasAtMost60BarsScaledTo1024() {
        assertEquals(emptyList(), VoicePcm.waveform(emptyList()))
        val w = VoicePcm.waveform(List(600) { it % 100 })
        assertTrue(w.size <= 60)
        assertEquals(1024, w.max())
        assertEquals(listOf(512, 1024), VoicePcm.waveform(listOf(10, 20), 60))
    }

    @Test
    fun timestampsIgnorePauses() {
        assertEquals(0, VoicePcm.presentationUs(0))
        assertEquals(20_000, VoicePcm.presentationUs(960))
        assertEquals(1_000_000, VoicePcm.presentationUs(48_000))
    }

    @Test
    fun speechBufferDropsAndReadsByAbsoluteIndex() {
        val b = SpeechBuffer()
        b.append(FloatArray(5) { it.toFloat() })
        b.dropBefore(2)
        assertEquals(5, b.size)
        assertContentEquals(floatArrayOf(3f, 4f), b.from(3))
        assertContentEquals(floatArrayOf(2f, 3f, 4f), b.from(0))
        b.append(FloatArray(SpeechWindow.TAIL_SAMPLES))
        assertEquals(5L + SpeechWindow.TAIL_SAMPLES, b.size)
    }

    @Test
    fun voiceNoteFilesAreNamedByFormat() {
        assertEquals("Voice message.ogg", VoiceFormat.OggOpus.fileName)
        assertEquals("audio/mp4", VoiceFormat.Mp4Aac.mime)
        assertTrue(MediaKind(mapOf("audio/ogg" to 2)).takes(VoiceFormat.OggOpus.mime))
    }

    // ---- the composer draft (append at the cursor, clear only the session's text) ----

    @Test
    fun theTranscriptIsAddedAtTheCursorWithSpaces() {
        val sp = DraftSplice("Hi Bob,see you", 7)
        assertEquals("Hi Bob, running late see you", sp.compose("running late"))
        assertEquals("Hi Bob,see you", sp.compose(""), "nothing is added before speech")
        assertEquals("Hello there", DraftSplice("Hello", 5).compose(" there "))
        assertEquals("note", DraftSplice("", 0).compose("note"))
        assertEquals("Dear Alice,\nthanks", DraftSplice("Dear Alice,\n", 12).compose("thanks"), "no space after a newline")
        assertEquals("one two", DraftSplice("two", 0).compose("one"))
        assertEquals("abc tail", DraftSplice("abc", 99).compose("tail"), "a cursor past the end appends")
    }

    @Test
    fun theTranscriptIsReadBackOnlyWhileTheUsersTextIsIntact() {
        val sp = DraftSplice("Hi ,bye", 3)
        assertEquals("well then", sp.extract("Hi well then ,bye"))
        assertEquals("", sp.extract("Hi ,bye"))
        assertEquals(null, sp.extract("Hey well then ,bye"), "the user's own text changed")
    }

    @Test
    fun clearRemovesOnlyTheSessionsText() {
        val sp = DraftSplice("Typed first. And last", 12)
        val withSpeech = sp.compose("spoken words")
        assertEquals("Typed first. spoken words And last", withSpeech)
        assertEquals("Typed first. And last", sp.clear(withSpeech))
        assertEquals("Typed first. edited And last", "Typed first. edited And last".also { assertEquals("edited", sp.extract(it)) })
        assertEquals("Typed first. And last", sp.clear("Typed first. edited And last"), "an edited transcript is still the session's")
        assertEquals("Changed. spoken And last", sp.clear("Changed. spoken And last"), "never touches text it can't place")
    }

    private class FakeHost(var text: String, val caret: Int = text.length) {
        val host = ComposerVoiceHost(draft = { text }, cursor = { caret }, setDraft = { text = it }, send = null)
    }

    @Test
    fun theDraftFollowsTheTranscriptAndKeepsEarlierText() = runTest {
        val h = FakeHost("Typed already")
        val (s, rec) = session()
        val d = VoiceDraft(h.host, s)
        rec.feed(2.0); s.transcribeIfDue(); advanceUntilIdle()
        d.push(s.transcript)
        assertEquals("Typed already w1 w2", h.text)
        rec.feed(1.0); s.transcribeIfDue(); advanceUntilIdle()
        d.push(s.transcript)
        assertEquals("Typed already w1 w2 w3", h.text)
        d.clear()
        assertEquals("Typed already", h.text, "Clear leaves the typed text")
    }

    @Test
    fun theDraftInsertsAtTheCaret() = runTest {
        val h = FakeHost("Start end", caret = 5)
        val (s, rec) = session()
        val d = VoiceDraft(h.host, s)
        rec.feed(1.0); s.transcribeIfDue(); advanceUntilIdle()
        d.push(s.transcript)
        assertEquals("Start w1 end", h.text)
    }

    @Test
    fun aUserEditInsideTheTranscriptIsAdopted() = runTest {
        val h = FakeHost("Hi")
        val (s, rec) = session()
        val d = VoiceDraft(h.host, s)
        rec.feed(2.0); s.transcribeIfDue(); advanceUntilIdle()
        d.push(s.transcript)
        h.text = "Hi w1 and more "
        d.pull(h.text)
        assertEquals("w1 and more", s.transcript)
        d.push(s.transcript)
        assertEquals("Hi w1 and more ", h.text, "a trailing space the user is typing is not trimmed away")
        rec.feed(1.0); s.transcribeIfDue(); advanceUntilIdle()
        d.push(s.transcript)
        assertEquals("Hi w1 and more w1", h.text)
        d.clear()
        assertEquals("Hi", h.text)
    }

    @Test
    fun aUserEditToTheirOwnTextKeepsEverythingAndAppendsAfter() = runTest {
        val h = FakeHost("Hi")
        val (s, rec) = session()
        val d = VoiceDraft(h.host, s)
        rec.feed(1.0); s.transcribeIfDue(); advanceUntilIdle()
        d.push(s.transcript)
        h.text = "Hello w1"
        d.pull(h.text)
        assertEquals("", s.transcript)
        assertEquals("Hello w1", h.text)
        rec.feed(1.0); s.transcribeIfDue(); advanceUntilIdle()
        d.push(s.transcript)
        assertEquals("Hello w1 w1", h.text)
        d.clear()
        assertEquals("Hello w1", h.text, "Clear removes only what came after the user's edit")
    }

    @Test
    fun finishReturnsTheWholeTranscript() = runTest {
        val (s, rec) = session(media = MediaFeatures())
        rec.feed(3.0)
        var text = ""
        launch { text = s.finish() }
        advanceUntilIdle()
        assertEquals("w1 w2 w3", text)
        assertEquals(VoicePhase.Sending, s.phase)
    }

    // ---- never hang (talk-mode.md "What a press sends") ----

    @Test
    fun finishSendsWhatWasHeardWhenTheLastPassDoesNotReturn() = runTest {
        val (s, rec, tr) = session()
        rec.feed(2.0); s.transcribeIfDue(); advanceUntilIdle()
        assertEquals("w1 w2", s.transcript)
        rec.feed(2.0)
        tr.gate = CompletableDeferred() // the engine never answers again
        var text: String? = null
        launch { text = s.finish() }
        advanceTimeBy(VoiceSession.FINISH_WAIT_MS + 1)
        runCurrent()
        assertEquals("w1 w2", text, "the transcript so far, after a few seconds")
        assertTrue(s.transcriptIncomplete)
        assertFalse(s.transcribing, "the abandoned pass is cancelled")
    }

    @Test
    fun aLivePassThatNeverReturnsFailsWithAReason() = runTest {
        val (s, rec, tr) = session()
        tr.gate = CompletableDeferred()
        rec.feed(2.0); s.transcribeIfDue()
        advanceTimeBy(VoiceSession.PASS_TIMEOUT_MS + 1)
        runCurrent()
        assertFalse(s.transcribing)
        assertEquals("Transcription is taking too long", s.error)
        // The next pass can run once the engine answers again.
        tr.gate = null
        rec.feed(1.0); s.transcribeIfDue(); advanceUntilIdle()
        assertEquals("w1 w2 w3", s.transcript)
    }

    @Test
    fun finishCompletesWithoutASpeechModel() = runTest {
        val (s, rec) = session(transcriber = FakeTranscriber(ready = false))
        rec.feed(2.0)
        var text: String? = null
        launch { text = s.finish() }
        advanceUntilIdle()
        assertEquals("", text)
        assertFalse(s.transcriptIncomplete)
    }

    // ---- loading the model (talk-mode.md "Loading speech") ----

    @Test
    fun startingARecordingWarmsTheModelUp() = runTest {
        val (_, _, tr) = session()
        assertEquals(1, tr.warmUps)
    }

    @Test
    fun aSlowModelLoadDoesNotTimeOutTheFirstPress() = runTest {
        val tr = FakeTranscriber().apply { loadGate = CompletableDeferred() }
        val (s, rec) = session(transcriber = tr)
        rec.feed(3.0)
        var text: String? = null
        launch { text = s.finish() }
        // Far past the 4 s final-transcript wait and the 30 s pass bound: the load doesn't count.
        advanceTimeBy(VoiceSession.PASS_TIMEOUT_MS + 5_000)
        runCurrent()
        assertEquals(null, text, "still waiting for the model")
        assertTrue(s.waitingForModel)
        tr.loadGate!!.complete(Unit)
        advanceUntilIdle()
        assertEquals("w1 w2 w3", text)
        assertFalse(s.transcriptIncomplete)
        assertFalse(s.waitingForModel)
        assertNull(s.error)
    }

    @Test
    fun aLivePassWaitsForTheModelWithoutAnError() = runTest {
        val tr = FakeTranscriber().apply { loadGate = CompletableDeferred() }
        val (s, rec) = session(transcriber = tr)
        rec.feed(2.0); s.transcribeIfDue()
        advanceTimeBy(VoiceSession.PASS_TIMEOUT_MS + 1)
        runCurrent()
        assertNull(s.error, "loading isn't 'taking too long'")
        tr.loadGate!!.complete(Unit)
        advanceUntilIdle()
        assertEquals("w1 w2", s.transcript)
    }

    @Test
    fun aModelThatNeverLoadsGivesUpAfterItsOwnBound() = runTest {
        val tr = FakeTranscriber().apply { loadGate = CompletableDeferred() }
        val (s, rec) = session(transcriber = tr)
        rec.feed(2.0)
        var text: String? = null
        launch { text = s.finish() }
        advanceTimeBy(VoiceSession.LOAD_TIMEOUT_MS + 1)
        runCurrent()
        assertEquals("", text)
        assertTrue(s.transcriptIncomplete, "Retry is offered for the same audio")
        assertTrue(s.error.orEmpty().startsWith("Speech preparation timed out"))
        tr.loadGate!!.complete(Unit)
        assertTrue(s.awaitTranscript(VoiceSession.PASS_TIMEOUT_MS, keepTranscribing = true))
        assertEquals("w1 w2", s.transcript)
    }

    @Test
    fun retryAfterATimeoutTranscribesTheSameAudio() = runTest {
        val tr = FakeTranscriber()
        val (s, rec) = session(transcriber = tr)
        rec.feed(3.0)
        // The first pass hangs (the engine is still working on it) past the final-transcript wait.
        tr.gate = CompletableDeferred()
        var first: String? = null
        launch { first = s.finish() }
        advanceTimeBy(VoiceSession.FINISH_WAIT_MS + 1)
        runCurrent()
        assertEquals("", first)
        assertTrue(s.transcriptIncomplete)
        // That abandoned pass still holds the engine when Retry is tapped.
        tr.gate = null
        tr.busy = CompletableDeferred()
        var done: Boolean? = null
        launch { done = s.awaitTranscript(15_000) }
        advanceTimeBy(20_000)
        runCurrent()
        assertEquals(null, done, "Retry waits for the engine instead of saying nothing was heard")
        tr.busy!!.complete(Unit)
        advanceUntilIdle()
        assertEquals(true, done)
        assertEquals("w1 w2 w3", s.transcript, "the same recording, kept for Retry")
        assertFalse(s.transcriptIncomplete)
    }

    @Test
    fun talkRetryUsesThePassThatOutlastedTheInitialWait() = runTest {
        val (s, rec, tr) = session()
        rec.feed(3.0)
        tr.gate = CompletableDeferred()
        var initial: String? = null
        launch { initial = s.finish(keepTranscribing = true) }
        advanceTimeBy(VoiceSession.FINISH_WAIT_MS + 1)
        runCurrent()
        assertEquals("", initial)
        assertTrue(s.transcriptIncomplete)
        assertTrue(s.transcribing)
        var recovered: Boolean? = null
        launch { recovered = s.awaitTranscript(15_000, keepTranscribing = true) }
        runCurrent()
        tr.gate!!.complete(Unit)
        advanceUntilIdle()
        assertEquals(true, recovered)
        assertEquals("w1 w2 w3", s.transcript)
        assertEquals(1, tr.passes.size)
    }

    @Test
    fun talkReleaseWhileALivePassWaitsForTheEngineCountsOnlyInference() = runTest {
        val (s, rec, tr) = session()
        tr.busy = CompletableDeferred()
        tr.gate = CompletableDeferred()
        rec.feed(2.0)
        s.transcribeIfDue()
        runCurrent()
        assertFalse(tr.loading, "a queued pass need not have a warm-up in flight")
        var text: String? = null
        launch { text = s.finish(keepTranscribing = true, transcriptTimeoutMs = VoiceSession.PASS_TIMEOUT_MS) }
        advanceTimeBy(35_000)
        runCurrent()
        assertNull(text)
        assertTrue(s.waitingForModel)

        tr.busy!!.complete(Unit)
        advanceTimeBy(VoiceSession.PASS_TIMEOUT_MS - 1)
        runCurrent()
        assertNull(text, "the whole recognition budget starts once the engine is ready")
        assertFalse(s.waitingForModel)
        advanceTimeBy(2)
        runCurrent()
        assertEquals("", text)
        assertTrue(s.transcriptIncomplete)
        assertEquals("Transcription is taking too long", s.error)

        tr.gate = null
        assertTrue(s.awaitTranscript(VoiceSession.PASS_TIMEOUT_MS, keepTranscribing = true))
        assertEquals("w1 w2", s.transcript)
        assertEquals(1, tr.passes.size)
    }

    @Test
    fun longTalkSendsEveryChunkIncludingTheSubSecondEnd() = runTest {
        val fullChunks = 72
        val totalSamples = fullChunks.toLong() * SpeechWindow.TAIL_SAMPLES + 8_000
        val reads = mutableListOf<Pair<Long, Int>>()
        val rec = object : VoiceRecorder by FakeVoiceRecorder() {
            override val elapsedMs = 1_800_500L
            override val speechSampleCount = totalSamples
            override fun speechSamples(from: Long): FloatArray = error("Talk must read bounded chunks")
            override fun speechChunk(from: Long, count: Int): FloatArray {
                check(count <= SpeechWindow.TAIL_SAMPLES)
                reads += from to count
                return FloatArray(count) { 0.25f }
            }
        }
        val preparing = CompletableDeferred<Unit>()
        val recognizing = CompletableDeferred<Unit>()
        val parts = List(fullChunks) { "chunk $it " + "alpha ".repeat(30).trimEnd() } + "final words"
        var pass = 0
        val tr = object : LiveTranscriber {
            override val ready = true
            override suspend fun transcribe(samples: FloatArray, onInferenceStarted: () -> Unit): String {
                preparing.await()
                onInferenceStarted()
                val index = pass++
                if (index == parts.lastIndex) {
                    assertEquals(VoicePcm.SPEECH_RATE, samples.size)
                    assertEquals(8_000, samples.count { it != 0f })
                    recognizing.await()
                } else assertEquals(SpeechWindow.TAIL_SAMPLES, samples.size)
                return parts[index]
            }
        }
        val session = VoiceSession(rec, voiceSendability(ogg), 10_000, tr, this, talk = true, captureFormat = null)
        session.start()
        session.tick()
        assertFalse(session.limitReached)
        val submitted = mutableListOf<String>()
        val sender = TalkSender({ error("Text mode must not send audio") }, { submitted += it; null })
        val release = launch { assertFalse(sendTalkRecording(session, TalkSends.Text, 10_000, sender).failed) }
        advanceTimeBy(90_000)
        assertTrue(session.waitingForModel)
        assertTrue(submitted.isEmpty())
        preparing.complete(Unit)
        advanceTimeBy(90_000)
        assertEquals(List(fullChunks) { it.toLong() * SpeechWindow.TAIL_SAMPLES to SpeechWindow.TAIL_SAMPLES } +
            (fullChunks.toLong() * SpeechWindow.TAIL_SAMPLES to 8_000), reads)
        assertEquals(1_800_000L, session.transcribedMs)
        assertTrue(submitted.isEmpty())
        recognizing.complete(Unit)
        release.join()
        assertEquals(listOf(parts.joinToString(" ")), submitted)
        session.close()
    }

    @Test
    fun retryResumesAfterTheLastSettledChunkWithoutSendingAPrefix() = runTest {
        val rec = FakeVoiceRecorder()
        var calls = 0
        val tr = object : LiveTranscriber {
            override val ready = true
            override suspend fun transcribe(samples: FloatArray, onInferenceStarted: () -> Unit): String {
                onInferenceStarted()
                return when (++calls) {
                    1 -> "first"
                    2 -> error("Synthetic engine error")
                    3 -> "last"
                    else -> error("Unexpected pass")
                }
            }
        }
        val session = VoiceSession(rec, voiceSendability(ogg), Long.MAX_VALUE, tr, this, talk = true)
        session.start()
        rec.feed(26.0)
        val submitted = mutableListOf<String>()
        val sender = TalkSender({ error("Text mode must not send audio") }, { submitted += it; null })
        val failure = sendTalkRecording(session, TalkSends.Text, null, sender)
        assertEquals("Synthetic engine error", failure.notice)
        assertTrue(failure.failed)
        assertTrue(submitted.isEmpty())
        assertEquals(0, rec.cancelled)
        assertFalse(sendTalkRecording(session, TalkSends.Text, null, sender).failed)
        assertEquals(listOf("first last"), submitted)
        session.close()
    }

    @Test
    fun cancelledTalkRetainsAudioAndCanRetryPreparation() = runTest {
        val rec = FakeVoiceRecorder()
        val tr = FakeTranscriber().apply { loadGate = CompletableDeferred() }
        val session = VoiceSession(rec, voiceSendability(ogg), Long.MAX_VALUE, tr, this, talk = true)
        session.start()
        rec.feed(2.0)
        val submitted = mutableListOf<String>()
        val sender = TalkSender({ error("Text mode must not send audio") }, { submitted += it; null })
        val release = launch { assertTrue(sendTalkRecording(session, TalkSends.Text, null, sender).failed) }
        runCurrent()
        session.cancelTranscription()
        release.join()
        assertTrue(submitted.isEmpty())
        assertEquals(0, rec.cancelled)
        tr.loadGate!!.complete(Unit)
        assertFalse(sendTalkRecording(session, TalkSends.Text, null, sender).failed)
        assertEquals(listOf("w1 w2"), submitted)
        session.close()
    }

    @Test
    fun theModelStaysLoadedWhileHeldAndForTheGracePeriod() {
        SpeechResidency.reset()
        assertFalse(SpeechResidency.keep(now = SpeechResidency.GRACE_MS + 1), "nothing holds it")
        SpeechResidency.hold()
        assertTrue(SpeechResidency.keep(now = 10 * SpeechResidency.GRACE_MS))
        SpeechResidency.release()
        val released = nowMillis()
        assertTrue(SpeechResidency.keep(now = released + 1_000), "kept for the grace period after Talk mode closes")
        assertFalse(SpeechResidency.keep(now = released + SpeechResidency.GRACE_MS + 1))
        SpeechResidency.reset()
    }
}
