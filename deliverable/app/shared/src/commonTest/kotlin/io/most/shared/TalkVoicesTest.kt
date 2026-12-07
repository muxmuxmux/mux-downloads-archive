package io.most.shared

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

class FakeVoiceEngine(var installed: Boolean = true, var fails: Boolean = false) : VoiceCloneEngine {
    val spoken = mutableListOf<String>()
    val pending = mutableListOf<(Boolean) -> Unit>()
    var stored = listOf<PersonVoice>()
    var stops = 0
    override val available = true
    override fun modelInstalled() = installed
    override suspend fun download(onProgress: (Long) -> Unit) {}
    override fun deleteModel() {}
    override suspend fun analyze(path: String) = ClipQuality(0, NoiseLevel.Clean, null)
    override suspend fun build(personId: Long, identityIds: List<Long>, name: String, consentAt: Long, paths: List<String>): PersonVoice =
        throw VoiceCloneError("not in tests")
    override fun voices() = stored
    override fun save(voice: PersonVoice) { stored = stored.filterNot { it.personId == voice.personId } + voice }
    override fun deleteVoice(personId: Long, withSamples: Boolean) {}
    override fun deleteAllVoices() {}
    override fun samples(personId: Long) = emptyList<VoiceSample>()
    override fun addSample(personId: Long, file: PickedFile, source: String): VoiceSample = throw UnsupportedOperationException()
    override fun deleteSample(personId: Long, id: String) {}
    override fun selection(personId: Long): Set<String>? = null
    override fun setSelection(personId: Long, keys: Set<String>) {}
    override fun speak(voice: PersonVoice, text: String, rate: Float, onDone: (Boolean) -> Unit) {
        if (fails) { onDone(false); return }
        spoken += "${voice.name}: $text"
        pending += onDone
    }
    override fun stop() { stops++; pending.toList().also { pending.clear() }.forEach { it(true) } }
    override fun release() {}
    fun finishAll() = pending.toList().also { pending.clear() }.forEach { it(true) }
}

class TalkVoicesTest {
    private val alice = PersonVoice(personId = 1, identityIds = listOf(11), name = "Alice", builtAt = 1, consentAt = 1,
        clips = 3, speechMs = 15_000, accepted = true)

    /** English for texts with "the", Slovak for anything else. */
    private val identify: suspend (String) -> String? = { if (" the " in " $it ".lowercase()) "en" else "sk" }

    private fun router(system: FakeSpeechOutput, engine: FakeVoiceEngine) =
        TalkVoiceRouter(system, engine, CoroutineScope(Dispatchers.Unconfined), identify)

    @Test
    fun englishInTheirVoiceOtherLanguagesInTheSystemVoiceInOrder() {
        val system = FakeSpeechOutput()
        val engine = FakeVoiceEngine()
        val r = router(system, engine)
        val started = mutableListOf<String?>()
        val done = mutableListOf<String>()
        r.speakAs(alice, "See you at the station", "", 1f, 1f, onStart = { started += it?.name }) { done += "1" }
        r.speakAs(alice, "Ahoj, ako sa máš", "", 1f, 1f, onStart = { started += it?.name }) { done += "2" }
        r.speak("Bob says: ok", "", 1f, 1f) { done += "3" }
        // One at a time: the second waits for the first.
        assertEquals(listOf("Alice: See you at the station"), engine.spoken)
        assertTrue(system.spoken.isEmpty())
        engine.finishAll()
        assertEquals(listOf("Ahoj, ako sa máš"), system.spoken)
        system.finishAll()
        system.finishAll()
        assertEquals(listOf("Ahoj, ako sa máš", "Bob says: ok"), system.spoken)
        assertEquals(listOf("1", "2", "3"), done)
        assertEquals(listOf("Alice", null), started)
    }

    @Test
    fun withoutTheModelOrWhenSynthesisFailsTheSystemVoiceReads() {
        val system = FakeSpeechOutput()
        val missing = FakeVoiceEngine(installed = false)
        router(system, missing).speakAs(alice, "Meet me at the door", "", 1f, 1f)
        assertEquals(listOf("Meet me at the door"), system.spoken)
        assertTrue(missing.spoken.isEmpty())

        val system2 = FakeSpeechOutput()
        val failing = FakeVoiceEngine(fails = true)
        val started = mutableListOf<String?>()
        router(system2, failing).speakAs(alice, "Meet me at the door", "", 1f, 1f, onStart = { started += it?.name })
        assertEquals(listOf("Meet me at the door"), system2.spoken)
        assertEquals(listOf("Alice", null), started)
    }

    @Test
    fun stopDropsTheQueueAndEndsEveryUtterance() {
        val system = FakeSpeechOutput()
        val engine = FakeVoiceEngine()
        val r = router(system, engine)
        val done = mutableListOf<String>()
        r.speakAs(alice, "Look at the sky", "", 1f, 1f) { done += "1" }
        r.speak("next", "", 1f, 1f) { done += "2" }
        r.stop()
        assertEquals(listOf("1", "2"), done)
        assertEquals(1, engine.stops)
        engine.finishAll()
        assertTrue(system.spoken.isEmpty(), "nothing is read after stop")
    }

    // ---- TalkReader ----

    private val conv = 7L
    private val start = 1_000_000_000L

    private fun added(item: Item): JsonObject = buildJsonObject {
        put("type", "item.added"); put("conversation_id", item.conversationId)
        put("item", MostJson.encodeToJsonElement(Item.serializer(), item))
    }

    private fun msg(id: Long, text: String, identity: Long? = 11, sender: String = "Alice") =
        textMessage(id, text, conv).copy(ts = start + 5_000, senderName = sender, senderIdentityId = identity)

    private class Recorder : SpeechOutput {
        val calls = mutableListOf<String>()
        override val available = true
        override fun voices() = emptyList<TalkVoice>()
        override fun speak(text: String, voice: String, rate: Float, pitch: Float, onDone: () -> Unit) { calls += "system: $text"; onDone() }
        override fun speakAs(clone: PersonVoice?, text: String, voice: String, rate: Float, pitch: Float,
            onStart: (PersonVoice?) -> Unit, onDone: () -> Unit) { calls += "${clone?.name}: $text"; onStart(clone); onDone() }
        override fun stop() {}
    }

    @Test
    fun theReaderUsesAVoiceOnlyForTheSendersOwnText() {
        val out = Recorder()
        var synthetic: String? = "unset"
        val r = TalkReader(out, conv, group = true, mux = false, startedAt = start, settings = { TalkSettings() },
            voices = { listOf(alice) }, onSynthetic = { synthetic = it })
        r.onEvent(added(msg(1, "See you at the station")))
        r.onEvent(added(msg(2, "IMG_1.jpg").copy(payload = buildJsonObject { put("msgtype", "m.image"); put("body", "IMG_1.jpg") })))
        r.onEvent(added(msg(3, "From Bob", identity = 22, sender = "Bob")))
        assertEquals(listOf("system: Alice says:", "Alice: See you at the station", "system: Alice says: a photo",
            "system: Bob says: From Bob"), out.calls)
        assertNull(synthetic, "the label clears when the synthetic voice is done")
    }

    @Test
    fun queuedContactSpeechRespectsTurningTheVoiceOffBeforePlayback() {
        val system = FakeSpeechOutput()
        val engine = FakeVoiceEngine().apply { stored = listOf(alice) }
        val output = router(system, engine)
        val reader = TalkReader(output, conv, group = false, mux = false, startedAt = start,
            settings = { TalkSettings() }, voices = engine::voices)
        reader.onEvent(added(msg(1, "Meet me at the station.")))
        reader.onEvent(added(msg(2, "I am by the stairs.")))
        assertEquals(listOf("Alice: Meet me at the station."), engine.spoken)
        engine.save(alice.copy(enabled = false))
        engine.finishAll()
        assertEquals(listOf("I am by the stairs."), system.spoken)
        assertEquals(1, engine.spoken.size)
    }

    @Test
    fun theSettingTurnsVoicesOff() {
        val out = Recorder()
        val r = TalkReader(out, conv, group = false, mux = false, startedAt = start,
            settings = { TalkSettings(clonedVoices = false) }, voices = { listOf(alice) })
        r.onEvent(added(msg(1, "See you at the station")))
        assertEquals(listOf("system: See you at the station"), out.calls)
        assertEquals(false, TalkSettings.from(mapOf(TalkSettings.CLONED to "off")).clonedVoices)
        assertEquals(true, TalkSettings.from(null).clonedVoices)
    }

    // ---- mux voices as the third engine (talk-mode.md "mux voices") ----

    private class MuxSide {
        val system = FakeSpeechOutput()
        val mux = FakeSpeechOutput()
        var installed = true
        val speech = TalkSpeechRouter(system, { mux }, { this.installed })
    }

    @Test
    fun repliesGoToTheMuxVoiceOnceInstalledAndToTheSystemVoiceBefore() {
        val m = MuxSide()
        val r = TalkVoiceRouter(m.speech, FakeVoiceEngine(), CoroutineScope(Dispatchers.Unconfined), identify)
        r.speak("See you at the station", "", 1f, 1f)
        m.mux.finishAll()
        m.installed = false
        r.speak("See you at the station", "", 1f, 1f)
        assertEquals(listOf("See you at the station"), m.mux.spoken)
        assertEquals(listOf("See you at the station"), m.system.spoken)
    }

    @Test
    fun aChosenSystemVoiceStaysTheSystemVoice() {
        val m = MuxSide()
        val r = TalkVoiceRouter(m.speech, FakeVoiceEngine(), CoroutineScope(Dispatchers.Unconfined), identify)
        r.speak("Running late", TalkSettings.SYSTEM_VOICE, 1f, 1f)
        assertEquals(listOf("Running late"), m.system.spoken)
        assertTrue(m.mux.spoken.isEmpty())
    }

    @Test
    fun aClonedVoiceStillWinsAndItsFallbackUsesTheMuxVoice() {
        val m = MuxSide()
        val engine = FakeVoiceEngine()
        val r = TalkVoiceRouter(m.speech, engine, CoroutineScope(Dispatchers.Unconfined), identify)
        r.speakAs(alice, "See you at the station", "mux:john", 1f, 1f, {}, {})
        assertEquals(listOf("Alice: See you at the station"), engine.spoken, "English in Alice's own voice")
        engine.finishAll()
        // Slovak isn't a language the cloned voice speaks: the chosen mux voice reads it.
        r.speakAs(alice, "Uvidime sa", "mux:john", 1f, 1f, {}, {})
        assertEquals(listOf("Uvidime sa"), m.mux.spoken)
        m.mux.finishAll()
        // A failed synthesis falls back to the same voice choice.
        engine.fails = true
        r.speakAs(alice, "See you at the station", "mux:john", 1f, 1f, {}, {})
        assertEquals(listOf("Uvidime sa", "See you at the station"), m.mux.spoken)
    }

    @Test
    fun stopSilencesEveryEngine() {
        val m = MuxSide()
        val engine = FakeVoiceEngine()
        val r = TalkVoiceRouter(m.speech, engine, CoroutineScope(Dispatchers.Unconfined), identify)
        r.speak("One", "", 1f, 1f)
        r.stop()
        assertEquals(1, m.mux.stops)
        assertEquals(1, m.system.stops)
        assertEquals(1, engine.stops)
    }
}
