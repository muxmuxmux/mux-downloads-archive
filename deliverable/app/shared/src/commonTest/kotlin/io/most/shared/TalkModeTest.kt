package io.most.shared

import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class FakeSpeechOutput : SpeechOutput {
    val spoken = mutableListOf<String>()
    val pending = mutableListOf<() -> Unit>()
    var stops = 0
    override val available = true
    override fun voices() = listOf(TalkVoice("en-us-x-1", "English (United States) · en-us-x-1"))
    override fun speak(text: String, voice: String, rate: Float, pitch: Float, onDone: () -> Unit) {
        spoken += text
        pending += onDone
    }
    override fun stop() {
        stops++
        pending.toList().also { pending.clear() }.forEach { it() }
    }
    fun finishAll() = pending.toList().also { pending.clear() }.forEach { it() }
}

class TalkModeTest {
    private val conv = 7L
    private val start = 1_000_000_000L

    private fun added(item: Item): JsonObject = buildJsonObject {
        put("type", "item.added"); put("conversation_id", item.conversationId)
        put("item", MostJson.encodeToJsonElement(Item.serializer(), item))
    }

    private fun delta(text: String, c: Long = conv) = buildJsonObject {
        put("type", "muxai.delta"); put("conversation_id", c); put("text", text)
    }

    private fun turn() = buildJsonObject { put("type", "muxai.turn"); put("conversation_id", conv) }

    private fun msg(id: Long, text: String, ts: Long = start + 5_000, sender: String = "Alice", fromMe: Boolean = false) =
        textMessage(id, text, conv, fromMe).copy(ts = ts, senderName = sender)

    private fun reader(out: FakeSpeechOutput, settings: TalkSettings = TalkSettings(), group: Boolean = false, mux: Boolean = false,
        notices: MutableList<String> = mutableListOf()) =
        TalkReader(out, conv, group, mux, start, { settings }, onNotice = { notices += it })

    // ---- settings ----

    @Test
    fun settingsDefaultAndParse() {
        assertEquals(TalkSettings(), TalkSettings.from(null))
        val t = TalkSettings.from(mapOf(TalkSettings.PRESS to "tap", TalkSettings.SENDS to "Both", TalkSettings.READ to "off",
            TalkSettings.RATE to "1.5", TalkSettings.PITCH to "9", TalkSettings.IDLE to "10", TalkSettings.HEADSET to "on",
            TalkSettings.FLOATING to "Talk", TalkSettings.MUX to "Complete", TalkSettings.SCREEN to "off", TalkSettings.VOICE to "v1"))
        assertEquals(TalkPress.Tap, t.press)
        assertEquals(TalkSends.Both, t.sends)
        assertFalse(t.readAloud)
        assertEquals(1.5f, t.rate)
        assertEquals(2f, t.pitch, "out-of-range values are clamped")
        assertEquals(10, t.idleMinutes)
        assertTrue(t.headset)
        assertEquals(FloatingMux.Talk, t.floating)
        assertEquals(TalkMuxSpeech.Complete, t.muxSpeech)
        assertFalse(t.keepScreenOn)
        assertEquals("v1", t.voice)
        assertEquals(5, TalkSettings.from(mapOf(TalkSettings.IDLE to "7")).idleMinutes, "only offered idle times")
        assertEquals(TalkPress.Hold, TalkSettings.from(mapOf(TalkSettings.PRESS to "sideways")).press)
    }

    // ---- what a press sends ----

    @Test
    fun sendPlanFollowsTheSettingAndTheChat() {
        val yes = VoiceSendability.Yes(VoiceFormat.OggOpus)
        val no = VoiceSendability.No("This chat doesn't take voice messages")
        assertEquals(TalkSendPlan(voice = false, text = true), talkSendPlan(TalkSends.Text, yes, "hi", true))
        assertEquals("Nothing heard", talkSendPlan(TalkSends.Text, yes, " ", true).note)
        assertEquals("A transcript needs a speech model", talkSendPlan(TalkSends.Text, yes, "", false).note)
        assertEquals(TalkSendPlan(voice = true, text = false), talkSendPlan(TalkSends.Voice, yes, "hi", true))
        val fallback = talkSendPlan(TalkSends.Voice, no, "hi", true)
        assertTrue(fallback.text && !fallback.voice && fallback.note != null, "text where voice notes aren't taken")
        assertFalse(talkSendPlan(TalkSends.Voice, no, "", true).let { it.text || it.voice })
        assertEquals(TalkSendPlan(voice = true, text = true), talkSendPlan(TalkSends.Both, yes, "hi", true))
        assertEquals(TalkSendPlan(voice = true, text = false), talkSendPlan(TalkSends.Both, yes, "", false), "voice still goes without a transcript")
        assertTrue(talkSendPlan(TalkSends.Both, no, "hi", true).let { it.text && !it.voice })
    }

    // ---- what is read aloud ----

    @Test
    fun speechForMessages() {
        assertEquals("Running late", talkSpeech(msg(1, "Running late"), group = false, sayNames = true))
        assertEquals("Alice says: Running late", talkSpeech(msg(1, "Running late"), group = true, sayNames = true))
        assertEquals("Running late", talkSpeech(msg(1, "Running late"), group = true, sayNames = false))
        assertNull(talkSpeech(msg(1, "mine", fromMe = true), false, true), "the user's own messages are not read")
        assertEquals("a voice message", talkSpeech(voiceNote(2, conv), false, true))
        val photo = msg(3, "IMG_1.jpg").copy(payload = buildJsonObject { put("msgtype", "m.image"); put("body", "IMG_1.jpg") })
        assertEquals("a photo", talkSpeech(photo, false, true))
        assertNull(talkSpeech(msg(4, "x").copy(kind = "reaction_activity"), false, true))
        val card = msg(5, "Calling a tool").copy(payload = buildJsonObject {
            put("msgtype", "m.text"); put("body", "Calling a tool")
            put("muxai", buildJsonObject { put("kind", "tool_call") })
        })
        assertNull(talkSpeech(card, false, true), "mux tool cards are not read")
    }

    // ---- streaming sentences ----

    @Test
    fun sentencesAreReadAsTheyComplete() {
        val s = SentenceStream()
        assertEquals(emptyList(), s.push("Hello the"))
        assertEquals(listOf("Hello there."), s.push("re. It is 3.5 deg"))
        assertEquals(listOf("It is 3.5 degrees!"), s.push("rees! And"))
        assertEquals("And then some", s.finish("Hello there. It is 3.5 degrees! And then some"))
        assertNull(SentenceStream().apply { push("Done. ") }.finish("Done."), "nothing left to read")
        assertEquals(listOf("Line one"), SentenceStream().push("Line one\nline two"))
    }

    // ---- the reader ----

    @Test
    fun readsNewIncomingMessagesOnce() {
        val out = FakeSpeechOutput()
        val r = reader(out)
        r.onEvent(added(msg(1, "Hello")))
        r.onEvent(added(msg(1, "Hello")))
        r.onEvent(added(msg(2, "mine", fromMe = true)))
        r.onEvent(added(msg(3, "elsewhere").copy(conversationId = 99)))
        r.onEvent(added(msg(4, "backfilled", ts = start - 10 * 60_000)))
        assertEquals(listOf("Hello"), out.spoken)
    }

    @Test
    fun readingOffReadsNothing() {
        val out = FakeSpeechOutput()
        reader(out, TalkSettings(readAloud = false)).onEvent(added(msg(1, "Hello")))
        assertTrue(out.spoken.isEmpty())
    }

    @Test
    fun groupsSayWhoIsSpeaking() {
        val out = FakeSpeechOutput()
        reader(out, group = true).onEvent(added(msg(1, "On my way", sender = "Bob")))
        assertEquals(listOf("Bob says: On my way"), out.spoken)
    }

    @Test
    fun muxStreamsSentencesThenTheRestOfTheStoredReply() {
        val out = FakeSpeechOutput()
        val r = reader(out, mux = true)
        r.onEvent(delta("Sure. I found two "))
        r.onEvent(delta("emails. The first"))
        r.onEvent(added(msg(10, "Sure. I found two emails. The first is from Alice.", sender = "mux")))
        assertEquals(listOf("Sure.", "I found two emails.", "The first is from Alice."), out.spoken)
    }

    @Test
    fun muxTurnEndingFirstDoesNotRepeatTheReply() {
        val out = FakeSpeechOutput()
        val r = reader(out, mux = true)
        r.onEvent(delta("All done"))
        r.onEvent(turn())
        r.onEvent(added(msg(11, "All done", sender = "mux")))
        assertEquals(listOf("All done"), out.spoken)
    }

    @Test
    fun muxCompleteReadsTheStoredReplyOnly() {
        val out = FakeSpeechOutput()
        val r = reader(out, TalkSettings(muxSpeech = TalkMuxSpeech.Complete), mux = true)
        r.onEvent(delta("Partial. text"))
        r.onEvent(added(msg(12, "Partial. text", sender = "mux")))
        assertEquals(listOf("Partial. text"), out.spoken)
    }

    @Test
    fun muxApprovalCardsGiveANoticeNotSpeech() {
        val out = FakeSpeechOutput()
        val notices = mutableListOf<String>()
        val r = reader(out, mux = true, notices = notices)
        val card = msg(13, "Send this email?", sender = "mux").copy(payload = buildJsonObject {
            put("msgtype", "m.notice"); put("body", "Send this email?")
            put("muxai", buildJsonObject { put("kind", "card"); put("result", buildJsonObject { put("card", "approval"); put("state", "pending") }) })
        })
        r.onEvent(added(card))
        assertTrue(out.spoken.isEmpty())
        assertEquals(listOf("mux is asking for approval"), notices)
    }

    @Test
    fun stopSilencesAndReportsNotSpeaking() {
        val out = FakeSpeechOutput()
        var speaking = false
        val r = TalkReader(out, conv, false, false, start, { TalkSettings() }, onSpeaking = { speaking = it })
        r.onEvent(added(msg(1, "One")))
        r.onEvent(added(msg(2, "Two")))
        assertTrue(speaking)
        r.stop()
        assertFalse(speaking)
        assertEquals(1, out.stops)
    }

    @Test
    fun speakingEndsWhenTheQueueEmpties() {
        val out = FakeSpeechOutput()
        var speaking = false
        val r = TalkReader(out, conv, false, false, start, { TalkSettings() }, onSpeaking = { speaking = it })
        r.onEvent(added(msg(1, "One")))
        out.finishAll()
        assertFalse(speaking)
    }

    // ---- floating mux button ----

    @Test
    fun talkLaunchIsTakenOnceForItsConversation() {
        TalkLaunch.conversationId = 42
        assertFalse(TalkLaunch.take(41))
        assertTrue(TalkLaunch.take(42))
        assertFalse(TalkLaunch.take(42))
        assertFalse(TalkLaunch.take(null))
    }

    @Test
    fun talkSettingsAreFoundAndOpen() {
        assertTrue(searchSettings("push to talk").any { it.key == "talk" })
        assertEquals(SettingsTarget.Open(Screen.TalkSettings), settingsRoute("talk"))
        assertEquals("Talk mode", settingsRoute("talk")?.title())
    }

    // ---- sending a release never hangs ----

    private val note = PickedFile("/tmp/voice.ogg", VoiceFormat.OggOpus.mime, VoiceFormat.OggOpus.fileName, durationMs = 3000)

    @Test
    fun aVoiceSendThatNeverAnswersKeepsTheNoteAndBlocksBlindRetry() = kotlinx.coroutines.test.runTest {
        val sender = TalkSender(sendVoice = { kotlinx.coroutines.awaitCancellation() }, sendText = { null })
        var result: TalkSendResult? = null
        launch { result = sender.send(TalkSendPlan(voice = true, text = true), note, "hello") }
        testScheduler.advanceTimeBy(TalkSender.VOICE_TIMEOUT_MS + 1)
        testScheduler.runCurrent()
        assertEquals("Voice-note delivery is unconfirmed. Check the chat before sending again.", result?.notice)
        assertEquals(TalkRetry(note, "hello", unconfirmed = true), result?.retry)
        assertTrue(sender.retry(result!!.retry!!).failed)
    }

    @Test
    fun aTextSendErrorKeepsTheTextForRetry() = kotlinx.coroutines.test.runTest {
        val sender = TalkSender(sendVoice = { null }, sendText = { "No network" })
        val r = sender.send(TalkSendPlan(voice = false, text = true), null, "hello")
        assertEquals("No network", r.notice)
        assertEquals(TalkRetry(null, "hello"), r.retry)
        assertTrue(r.failed)
    }

    @Test
    fun aTextSendThatNeverAnswersTimesOut() = kotlinx.coroutines.test.runTest {
        val sender = TalkSender(sendVoice = { null }, sendText = { kotlinx.coroutines.awaitCancellation() })
        var result: TalkSendResult? = null
        launch { result = sender.send(TalkSendPlan(voice = false, text = true), null, "hi") }
        testScheduler.advanceTimeBy(TalkSender.TEXT_TIMEOUT_MS + 1)
        testScheduler.runCurrent()
        assertEquals("Text delivery is unconfirmed. Check the chat before sending again.", result?.notice)
        assertEquals(TalkRetry(null, "hi", unconfirmed = true), result?.retry)
    }

    @Test
    fun retrySendsWhatWasKept() = kotlinx.coroutines.test.runTest {
        val sent = mutableListOf<String>()
        val sender = TalkSender(sendVoice = { sent += "voice:${it.name}"; null }, sendText = { sent += "text:$it"; null })
        val r = sender.retry(TalkRetry(note, "hello"))
        assertFalse(r.failed)
        assertEquals(listOf("voice:Voice message.ogg", "text:hello"), sent)
    }

    @Test
    fun aSuccessfulSendShowsThePlansNote() = kotlinx.coroutines.test.runTest {
        val sender = TalkSender(sendVoice = { null }, sendText = { null })
        val r = sender.send(TalkSendPlan(voice = false, text = true, note = "This chat doesn't take voice messages, so the text was sent"), null, "hi")
        assertFalse(r.failed)
        assertEquals("This chat doesn't take voice messages, so the text was sent", r.notice)
    }

    @Test
    fun aMissingNoteIsReportedNotRetried() = kotlinx.coroutines.test.runTest {
        val r = TalkSender(sendVoice = { null }, sendText = { null }).send(TalkSendPlan(voice = true, text = false), null, "")
        assertEquals("The recording was too short", r.notice)
        assertFalse(r.failed)
    }

    // ---- the voice picker ----

    @Test
    fun voicesAreGroupedByLanguageWithTheDevicesFirstAndNoDuplicates() {
        val voices = listOf(
            TalkVoice("sk-sk-x-a", "Slovakia · Voice A", "Slovak", "sk"),
            TalkVoice("en-us-x-b", "United States · Voice B", "English", "en"),
            TalkVoice("de-de-x-c", "Germany · Voice C", "German", "de"),
            TalkVoice("en-gb-x-a", "United Kingdom · Voice A", "English", "en"),
            TalkVoice("en-us-x-b", "United States · Voice B", "English", "en"),
        )
        val groups = talkVoiceGroups(voices, "sk")
        assertEquals(listOf("Slovak", "English", "German"), groups.map { it.first })
        assertEquals(listOf("United Kingdom · Voice A", "United States · Voice B"), groups[1].second.map { it.label })
        assertEquals(listOf("English", "German", "Slovak"), talkVoiceGroups(voices, "fr").map { it.first })
        assertTrue(talkVoiceGroups(emptyList(), "en").isEmpty())
    }
}
