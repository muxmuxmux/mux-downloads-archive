package io.most.shared

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** A speech engine that "hears" a fixed text; nothing is downloaded or decoded. */
class FakeSpeech(var heard: String = "Ahoj, ako sa máš", var lang: String = "sk") : SpeechEngine {
    val installed = mutableListOf<String>()
    val calls = mutableListOf<Triple<String, String, String>>()
    override val available = true
    override fun installedModels() = installed.toList()
    override suspend fun download(model: SpeechModel, onProgress: (Long) -> Unit) {
        onProgress(model.sizeBytes / 2)
        onProgress(model.sizeBytes)
        installed += model.id
    }
    override fun delete(modelId: String) { installed -= modelId }
    override suspend fun transcribe(audioPath: String, modelId: String, language: String): Transcript {
        calls += Triple(audioPath, modelId, language)
        return Transcript(if (language == "auto") lang else language, heard)
    }
}

fun voiceNote(id: Long, conv: Long = 7, blob: String = "ab".repeat(32)) = Item(
    id = id, conversationId = conv, kind = "message", summary = "Voice message", blobRef = blob,
    payload = buildJsonObject {
        put("msgtype", "m.audio"); put("body", "Voice message")
        put("org.matrix.msc3245.voice", buildJsonObject {})
    },
)

fun textMessage(id: Long, text: String, conv: Long = 7, fromMe: Boolean = false) = Item(
    id = id, conversationId = conv, kind = "message", summary = text, fromMe = fromMe,
    payload = buildJsonObject { put("msgtype", "m.text"); put("body", text) },
)

@OptIn(ExperimentalCoroutinesApi::class)
class TranscriptionTest {
    @AfterTest
    fun reset() {
        LanguageTools.speech = NoSpeechEngine
    }

    private fun TestScope.setup(speech: FakeSpeech = FakeSpeech()): Triple<FakeCore, ItemTextState, FakeSpeech> {
        LanguageTools.speech = speech
        val core = FakeCore()
        val st = ItemTextState(Api(core), CoroutineScope(StandardTestDispatcher(testScheduler)))
        return Triple(core, st, speech)
    }

    @Test
    fun voiceNotesAreRecognizedByTheirVoiceFlag() {
        assertTrue(isVoiceNote(voiceNote(1)))
        assertFalse(isVoiceNote(textMessage(2, "hi")))
        val audioFile = voiceNote(3).copy(payload = buildJsonObject { put("msgtype", "m.audio"); put("body", "song.mp3") })
        assertFalse(isVoiceNote(audioFile), "an audio file is not a voice note")
    }

    @Test
    fun transcribeStoresTheTranscriptWithItsLanguageAndEngine() = runTest {
        val (core, st, speech) = setup()
        val item = voiceNote(1)
        core.media["mxc://most.local/${item.blobRef}"] = "/blobs/ab/voice"
        assertNull(st.activeModel, "no model before a download")
        st.transcribe(item)
        advanceUntilIdle()
        assertTrue(speech.calls.isEmpty(), "nothing runs without a model")

        st.startDownload(SpeechModels.Base)
        advanceUntilIdle()
        assertEquals(SpeechModels.Base.id, st.activeModel)
        assertEquals(SpeechModels.Base.id, core.prefs[0]?.get(PrefKeys.TRANSCRIBE_MODEL), "the downloaded model becomes the chosen one")
        assertNull(st.download)

        st.transcribe(item)
        advanceUntilIdle()
        assertEquals(listOf(Triple("/blobs/ab/voice", SpeechModels.Base.id, "auto")), speech.calls)
        val saved = core.texts[1L to "transcript"]
        assertEquals("Ahoj, ako sa máš", saved?.text)
        assertEquals("sk", saved?.lang)
        assertEquals("whisper/ggml-base-q5_1", saved?.engine)
        assertEquals(saved?.text, st.text(1, "transcript")?.text)
        assertTrue(st.busy.isEmpty())

        // Transcribe again as English replaces it.
        speech.heard = "Hi, how are you"
        st.transcribe(item, "en")
        advanceUntilIdle()
        assertEquals("en", core.texts[1L to "transcript"]?.lang)
    }

    @Test
    fun failuresAreShownNotStored() = runTest {
        val speech = FakeSpeech().also { it.installed += SpeechModels.Small.id }
        val (core, st, _) = setup(speech)
        st.transcribe(voiceNote(1, blob = ""))
        advanceUntilIdle()
        assertEquals("The voice note's audio is not on this device", st.errors[1])

        val item = voiceNote(2)
        core.media["mxc://most.local/${item.blobRef}"] = "/x"
        speech.heard = "   "
        st.transcribe(item)
        advanceUntilIdle()
        assertEquals("No speech was recognized", st.errors[2])
        assertTrue(core.texts.isEmpty())
    }

    @Test
    fun autoTranscribeRunsOnceOnlyWhenOnWithAModel() = runTest {
        val speech = FakeSpeech().also { it.installed += SpeechModels.Small.id }
        val (core, st, _) = setup(speech)
        val item = voiceNote(1)
        core.media["mxc://most.local/${item.blobRef}"] = "/x"
        st.loadGlobal(); st.load(1)
        advanceUntilIdle()
        st.autoTranscribe(item)
        advanceUntilIdle()
        assertTrue(speech.calls.isEmpty(), "auto-transcribe is off by default")

        st.setGlobal(PrefKeys.TRANSCRIBE_AUTO, "1")
        st.autoTranscribe(item)
        advanceUntilIdle()
        assertEquals(1, speech.calls.size)
        assertEquals(SpeechModels.Small.id, speech.calls[0].second)
        st.forget(1, "transcript")
        st.autoTranscribe(item)
        advanceUntilIdle()
        assertEquals(1, speech.calls.size, "an item is auto-transcribed at most once per run")
    }

    @Test
    fun deletingTheChosenModelClearsTheChoice() = runTest {
        val (core, st, speech) = setup()
        st.startDownload(SpeechModels.Small)
        advanceUntilIdle()
        st.deleteModel(SpeechModels.Small.id)
        advanceUntilIdle()
        assertTrue(speech.installed.isEmpty())
        assertNull(st.activeModel)
        assertNull(core.prefs[0]?.get(PrefKeys.TRANSCRIBE_MODEL))
    }

    @Test
    fun sizesAndLanguageNames() {
        assertEquals("60 MB", formatSize(SpeechModels.Base.sizeBytes))
        assertEquals("190 MB", formatSize(SpeechModels.Small.sizeBytes))
        assertEquals("Slovak", languageName("sk"))
        assertEquals("Mongolian", languageName("mn"))
        assertEquals("Auto", languageName("auto"))
    }
}
