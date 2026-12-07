package io.most.shared

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertNull
import kotlin.test.assertTrue

class MuxOwnVoiceTest {
    private val mine = PersonVoice(personId = 1, identityIds = listOf(10), name = "Me", builtAt = 1, consentAt = 1,
        clips = 3, speechMs = 15_000, accepted = true, self = true)
    private val alice = PersonVoice(personId = 2, identityIds = listOf(20), name = "Alice", builtAt = 1, consentAt = 1,
        clips = 3, speechMs = 15_000, accepted = true)

    @Test
    fun onlyTheUsersOwnVoiceCanBeMuxsVoice() {
        assertEquals(mine, muxVoiceFor(listOf(alice, mine), TalkSettings.MUX_VOICE_SELF, ownerId = 1))
        // A friend's voice is never mux's voice, whatever is stored.
        assertNull(muxVoiceFor(listOf(alice), TalkSettings.MUX_VOICE_SELF, ownerId = 1))
        assertNull(muxVoiceFor(listOf(alice.copy(self = false, personId = 1)), TalkSettings.MUX_VOICE_SELF, ownerId = 1))
        assertNull(muxVoiceFor(listOf(mine.copy(enabled = false)), TalkSettings.MUX_VOICE_SELF, ownerId = 1))
        assertNull(muxVoiceFor(listOf(mine), "", ownerId = 1))
        assertNull(muxVoiceFor(listOf(mine), "mux:kristin", ownerId = 1))
        assertNull(muxVoiceFor(listOf(mine.copy(personId = 99)), TalkSettings.MUX_VOICE_SELF, ownerId = 1))
        assertNull(muxVoiceFor(listOf(mine), TalkSettings.MUX_VOICE_SELF, ownerId = null))
        // And the user's own voice never reads a friend's messages.
        assertNull(voiceFor(listOf(mine), senderIdentityId = 10, personId = 1))
        assertEquals(alice, voiceFor(listOf(mine, alice), senderIdentityId = 20))
        assertEquals(TalkSettings.MUX_VOICE_SELF, TalkSettings.from(mapOf(TalkSettings.MUX_VOICE to "self")).muxVoice)
        assertEquals("", TalkSettings.from(null).muxVoice)
    }

    private class Recorder : SpeechOutput {
        val calls = mutableListOf<String>()
        override val available = true
        override fun voices() = emptyList<TalkVoice>()
        override fun speak(text: String, voice: String, rate: Float, pitch: Float, onDone: () -> Unit) { calls += "[$voice] $text"; onDone() }
        override fun speakAs(clone: PersonVoice?, text: String, voice: String, rate: Float, pitch: Float,
            onStart: (PersonVoice?) -> Unit, onDone: () -> Unit) { calls += "<${clone?.name}> $text"; onStart(clone); onDone() }
        override fun stop() {}
    }

    private val conv = 7L
    private val start = 1_000_000_000L

    private fun reply(id: Long, text: String): JsonObject = buildJsonObject {
        put("type", "item.added"); put("conversation_id", conv)
        put("item", MostJson.encodeToJsonElement(Item.serializer(),
            textMessage(id, text, conv).copy(ts = start + 5_000, senderName = "mux")))
    }

    private fun reader(out: Recorder, muxVoice: String, voices: List<PersonVoice>, labels: MutableList<String?>) =
        TalkReader(out, conv, group = false, mux = true, startedAt = start,
            settings = { TalkSettings(voice = "talk-voice", muxVoice = muxVoice, muxSpeech = TalkMuxSpeech.Complete) },
            voices = { voices }, ownerId = { 1 }, onSynthetic = { labels += it })

    @Test
    fun muxRepliesUseTheChosenVoice() {
        val labels = mutableListOf<String?>()
        val own = Recorder()
        reader(own, TalkSettings.MUX_VOICE_SELF, listOf(alice, mine), labels).onEvent(reply(1, "Done, I booked it."))
        assertEquals(listOf("<Me> Done, I booked it."), own.calls)
        assertEquals(listOf("You", null), labels, "labelled as the user's synthetic voice")

        // Without the user's own voice, My voice falls back to the Talk voice; a friend's voice is never used.
        val friendOnly = Recorder()
        reader(friendOnly, TalkSettings.MUX_VOICE_SELF, listOf(alice), mutableListOf()).onEvent(reply(1, "Done."))
        assertEquals(listOf("[talk-voice] Done."), friendOnly.calls)

        val kristin = Recorder()
        reader(kristin, "mux:kristin", listOf(mine), mutableListOf()).onEvent(reply(1, "Done."))
        assertEquals(listOf("[mux:kristin] Done."), kristin.calls)

        val same = Recorder()
        reader(same, "", listOf(mine), mutableListOf()).onEvent(reply(1, "Done."))
        assertEquals(listOf("[talk-voice] Done."), same.calls)
    }

    @OptIn(ExperimentalCoroutinesApi::class)
    @Test
    fun acceptingBuiltVoicePersistsSelectionAndUpdatesAlreadyQueuedReply() = runTest {
        val core = VoicePrefs()
        val state = ItemTextState(Api(core), this)
        state.loadGlobal()
        runCurrent()
        val system = FakeSpeechOutput()
        val built = mine.copy(accepted = false, builtAt = 2)
        val engine = FakeVoiceEngine().apply { stored = listOf(alice, built) }
        val router = TalkVoiceRouter(system, engine, this, identify = { "en" })
        val reader = TalkReader(router, conv, group = false, mux = true, startedAt = start,
            settings = { TalkSettings.from(state.globalPrefs) }, voices = engine::voices, ownerId = { 1 })

        reader.onEvent(reply(1, "First reply."))
        reader.onEvent(reply(2, "Queued reply."))
        runCurrent()
        assertEquals(listOf("First reply."), system.spoken)
        assertTrue(engine.spoken.isEmpty())

        useBuiltVoice(engine, built, 1, state::saveMuxVoice)
        assertEquals("self", core.saved)
        assertTrue(engine.voices().single { it.self }.active)
        system.finishAll()
        runCurrent()
        assertEquals(listOf("Me: Queued reply."), engine.spoken)
        engine.finishAll()
        runCurrent()

        val reopened = ItemTextState(Api(core), this)
        reopened.loadGlobal()
        runCurrent()
        assertEquals("self", TalkSettings.from(reopened.globalPrefs).muxVoice)

        state.saveMuxVoice("mux:kristin")
        reader.onEvent(reply(3, "After override."))
        runCurrent()
        assertEquals(listOf("First reply.", "After override."), system.spoken)
        router.stop()
    }

    @OptIn(ExperimentalCoroutinesApi::class)
    @Test
    fun aContactLeavesTheMuxChoiceAloneAndFailedPreferenceCanBeRetried() = runTest {
        val core = VoicePrefs()
        val state = ItemTextState(Api(core), this)
        val engine = FakeVoiceEngine()
        useBuiltVoice(engine, alice.copy(accepted = false), 1, state::saveMuxVoice)
        assertEquals("mux:john", core.saved)
        assertEquals(0, core.writes)
        state.loadGlobal()
        runCurrent()
        core.fail = true
        assertFailsWith<CoreError> { useBuiltVoice(engine, mine.copy(accepted = false), 1, state::saveMuxVoice) }
        assertEquals("mux:john", TalkSettings.from(state.globalPrefs).muxVoice)
        core.fail = false
        useBuiltVoice(engine, engine.voices().single { it.self }, 1, state::saveMuxVoice)
        assertEquals("self", core.saved)
    }

    @Test
    fun muxTrainingActivatesOnlyTheCurrentConsentedOwner() = runTest {
        val core = VoicePrefs()
        val state = ItemTextState(Api(core), this)
        val built = mine.copy(accepted = false)
        val engine = FakeVoiceEngine().apply { stored = listOf(built, alice) }
        suspend fun activate(owner: Long?, scope: Boolean, voice: PersonVoice = built): Boolean {
            val before = state.currentMuxVoice()
            return activateTrainedMuxVoice(engine, voice, owner, { scope }) {
                state.selectTrainedMuxVoice(before) { scope }
            }
        }

        assertEquals(false, activate(2, true))
        assertEquals(false, activate(1, false))
        assertEquals(false, activate(1, true, built.copy(consentAt = 0)))
        assertEquals(false, activate(2, true, alice))
        assertEquals("mux:john", core.saved)
        assertEquals(false, engine.voices().single { it.self }.active)

        assertTrue(activate(1, true))
        assertTrue(engine.voices().single { it.self }.active)
        assertEquals("self", core.saved)
    }

    @Test
    fun trainingDoesNotReplaceAChoiceChangedDuringTheBuild() = runTest {
        val core = VoicePrefs()
        val state = ItemTextState(Api(core), this)
        val previous = state.currentMuxVoice()
        state.saveMuxVoice("system")
        state.selectTrainedMuxVoice(previous) { true }
        assertEquals("system", core.saved)
    }

    private class VoicePrefs : CoreClient {
        override val events = MutableSharedFlow<JsonObject>()
        var saved = "mux:john"
        var fail = false
        var writes = 0
        override suspend fun call(method: String, params: JsonObject) = when (method) {
            "prefs.get" -> buildJsonObject { put(TalkSettings.MUX_VOICE, saved) }
            "prefs.set" -> {
                assertEquals(0L, params.long("conversation_id"))
                assertEquals(TalkSettings.MUX_VOICE, params["key"]?.jsonPrimitive?.contentOrNull)
                if (fail) throw CoreError("synthetic storage failure")
                saved = params.getValue("value").jsonPrimitive.content
                writes++
                JsonNull
            }
            else -> error("Unexpected method $method")
        }
    }

}
