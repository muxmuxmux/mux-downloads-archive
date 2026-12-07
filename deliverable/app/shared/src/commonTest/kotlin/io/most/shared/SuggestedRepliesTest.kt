package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class SuggestedRepliesTest {
    private val on = ReplySettings(learned = true)
    private val dm = Conversation(id = 1, network = "whatsapp", kind = "dm", title = "Alice")
    private val theirs = listOf(Item(id = 1, summary = "Hi"), Item(id = 2, summary = "Are you free tonight?"))
    private val mine = theirs + Item(id = 3, summary = "Yes", fromMe = true)

    @Test
    fun languageModelLineFollowsItsState() {
        assertEquals(null, languageModelLine(LanguageModelStatus()))
        assertEquals("Waiting for Wi-Fi", languageModelLine(LanguageModelStatus(state = "waiting_wifi")))
        assertEquals("Downloading… 45%", languageModelLine(LanguageModelStatus(state = "downloading", done = 45, total = 100)))
        assertEquals("Preparing…", languageModelLine(LanguageModelStatus(state = "preparing")))
        assertEquals("Ready · 31 MB", languageModelLine(LanguageModelStatus(state = "ready", size = 30_755_145)))
        assertEquals("Download failed: no network", languageModelLine(LanguageModelStatus(state = "failed", error = "no network")))
        assertFalse(ReplySettings().languageModel, "off by default")
    }

    @Test
    fun diagnosticSaysWhatItLearnedFromAndHowOftenItShowed() {
        val st = ReplyStatus(settings = ReplySettings(minConfidence = 25), learnedFrom = 160,
            learnedByNetwork = listOf(ReplyNetworkUses("whatsapp", 120), ReplyNetworkUses("telegram", 40)), shownWeek = 7)
        assertEquals(listOf("Learned from 160 of your replies across: WhatsApp 120, Telegram 40", "Shown 7 times this week",
            "Showing suggestions at least 25% sure"), replyDiagnosticLines(st))
        assertEquals(listOf("Learned from 1 of your replies", "Shown 1 time this week", "Showing suggestions at least 10% sure"),
            replyDiagnosticLines(ReplyStatus(learnedFrom = 1, shownWeek = 1)))
    }

    @Test
    fun chipRowShowsOnlyWhenTheLastMessageIsTheirs() {
        assertTrue(replyChipsShown(on, dm, theirs, draft = "", replying = false, editing = false))
        assertFalse(replyChipsShown(on, dm, mine, "", false, false), "after the user's own message")
        assertFalse(replyChipsShown(on, dm, emptyList(), "", false, false), "an empty chat")
        // A call or event after their message does not count as a message.
        assertTrue(replyChipsShown(on, dm, theirs + Item(id = 4, kind = "call"), "", false, false))
    }

    @Test
    fun chipRowHidesWhileComposingOrOff() {
        assertFalse(replyChipsShown(on, dm, theirs, draft = "Sure", replying = false, editing = false), "typing")
        assertFalse(replyChipsShown(on, dm, theirs, "", replying = true, editing = false), "replying to a message")
        assertFalse(replyChipsShown(on, dm, theirs, "", replying = false, editing = true), "editing")
        assertTrue(replyChipsShown(ReplySettings(), dm, theirs, "", false, false), "learned suggestions on by default")
        assertFalse(replyChipsShown(ReplySettings(learned = false), dm, theirs, "", false, false), "learned suggestions off")
        assertFalse(replyChipsShown(on.copy(chats = false), dm, theirs, "", false, false), "Show in chats off")
        assertFalse(replyChipsShown(null, dm, theirs, "", false, false), "settings not read yet")
        assertFalse(replyChipsShown(on, dm.copy(kind = "email_thread", network = "gmail"), theirs, "", false, false), "email")
        assertFalse(replyChipsShown(on, dm.copy(network = "github"), theirs, "", false, false), "GitHub")
    }

    @Test
    fun mergedPersonUsesTheLatestMessageAcrossConversations() {
        val inbound = Item(id = 2, conversationId = 20, summary = "Can you come?")
        val old = Item(id = 1, conversationId = 10, fromMe = true)
        assertEquals(inbound, latestPersonReplyItem(listOf(old, inbound)))
        assertEquals(null, latestPersonReplyItem(listOf(inbound, old.copy(id = 3))))
        assertEquals(null, latestPersonReplyItem(listOf(old, inbound.copy(redacted = true))))
        assertEquals(inbound, latestPersonReplyItem(listOf(old, inbound, Item(id = 3, kind = "call"))))
    }

    /** A merged group: the chips follow the chat the Send dropdown targets, and only its messages. */
    @Test
    fun mergedGroupChipsFollowTheTargetChat() {
        val wa = PersonChannel(id = 10, network = "whatsapp", kind = "dm", title = "Alice")
        val tg = PersonChannel(id = 20, network = "telegram", kind = "dm", title = "Alice")
        // Alice asked on WhatsApp; the user's latest message is on Telegram, after it.
        val timeline = listOf(
            Item(id = 1, conversationId = 10, summary = "Are you free tonight?"),
            Item(id = 2, conversationId = 20, summary = "Sent the file", fromMe = true),
        )
        assertEquals(10L, replyChipsTarget(on, ReplyTarget.Existing(wa), timeline, "", false, false))
        assertEquals(null, replyChipsTarget(on, ReplyTarget.Existing(tg), timeline, "", false, false), "Telegram's last message is the user's")
        // Typing, a reply in progress, or learned suggestions off hide them.
        assertEquals(null, replyChipsTarget(on, ReplyTarget.Existing(wa), timeline, "Sure", false, false))
        assertEquals(null, replyChipsTarget(on, ReplyTarget.Existing(wa), timeline, "", replying = true, editing = false))
        assertEquals(null, replyChipsTarget(ReplySettings(learned = false), ReplyTarget.Existing(wa), timeline, "", false, false))
        // No chips for a target that is not an existing chat, or an email thread.
        assertEquals(null, replyChipsTarget(on, null, timeline, "", false, false))
        val mail = PersonChannel(id = 30, network = "gmail", kind = "email_thread")
        assertEquals(null, replyChipsTarget(on, ReplyTarget.Existing(mail), timeline + Item(id = 3, conversationId = 30, summary = "Hi"), "", false, false))
    }

    @Test
    fun settingsDecodeWithTheDocumentedDefaults() {
        val defaults = MostJson.decodeFromString(ReplySettings.serializer(), "{}")
        assertTrue(defaults.system, "system suggestions on by default")
        assertTrue(defaults.learned, "learned suggestions on by default")
        assertEquals(10, defaults.minConfidence, "the default threshold from the replay")
        assertEquals(listOf(true, true, 20, 60), listOf(defaults.chats, defaults.notifications, defaults.candidates, defaults.halfLifeDays))
        val s = MostJson.decodeFromString(ReplySettings.serializer(),
            """{"system":false,"learned":true,"chats":true,"notifications":false,"candidates":30,"show":2,"half_life_days":90,"min_confidence":25,"built_ts":5}""")
        assertEquals(ReplySettings(false, true, true, false, 30, 90, 25, 5), s)
    }

    private class Recorder : CoreClient {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        override val events: SharedFlow<JsonObject> = MutableSharedFlow()
        override suspend fun call(method: String, params: JsonObject): JsonElement {
            calls += method to params
            return if (method == "replies.set") buildJsonObject { put("learned", true); put("candidates", 10) } else JsonNull
        }
    }

    @Test
    fun settingsChangesSendOnlyWhatChanged() = runTest {
        val core = Recorder()
        val s = Api(core).setReplySettings(learned = true, candidates = 10)
        assertEquals("replies.set", core.calls.single().first)
        assertEquals(buildJsonObject { put("learned", true); put("candidates", 10) }, core.calls.single().second)
        assertTrue(s.learned)
        assertEquals(10, s.candidates)
        Api(core).deleteReply(7)
        assertEquals("replies.delete" to buildJsonObject { put("group_id", 7) }, core.calls.last())
        Api(core).pinReply("Talk soon")
        assertEquals("replies.pin" to buildJsonObject { put("text", "Talk soon") }, core.calls.last())
    }

    @Test
    fun groupDetailsAndStates() {
        val g = ReplyGroup(id = 1, text = "Okay!", lang = "en", uses = 12, score = 4.24, state = "candidate",
            variants = listOf(ReplyVariant("Okay!", 6), ReplyVariant("ok", 4), ReplyVariant("k", 2)))
        assertEquals("12 uses · score 4.2 · English · also: ok, k", replyGroupDetail(g))
        assertEquals("1 use · score 1.0 · any language", replyGroupDetail(ReplyGroup(text = "👍", uses = 1, score = 1.0)))
        assertEquals("Suggested", replyStateLabel("candidate"))
        assertEquals("Faded", replyStateLabel("faded"))
        assertEquals("1 use", replyStateLabel("single"))
        assertEquals("Deleted", replyStateLabel("deleted"))
        assertEquals("Reading your messages… 2000 of 8000", replyProgressLabel(ReplyStatus(running = true, scanned = 2000, total = 8000)))
        assertEquals("Reads your short sent messages of the last 2 years", replyProgressLabel(ReplyStatus()))
    }

    @Test
    fun confidenceSliderAndTrial() {
        // Fewer is strict, More is loose, in steps of 5 %, and the value round-trips.
        assertEquals(80, confidenceAtSlider(0f))
        assertEquals(5, confidenceAtSlider(1f))
        for (v in listOf(5, 25, 40, 60, 80)) assertEquals(v, confidenceAtSlider(confidenceSliderPosition(v)))
        assertTrue(confidenceSliderPosition(40) < confidenceSliderPosition(25), "a lower threshold sits towards More")
        assertEquals("Only when at least 40% sure", thresholdLabel(40))
        assertEquals("Yes · 62%", trialLine(ReplySuggestion("Yes", confidence = 0.62)))
        assertEquals("No · 12% · hidden", trialLine(ReplySuggestion("No", confidence = 0.123, hidden = true)))
        // The core answers hidden candidates only for Try a message; they decode as such.
        val r = MostJson.decodeFromString(ReplySuggestions.serializer(),
            """{"suggestions":[{"text":"Yes","confidence":0.62},{"text":"No","confidence":0.12,"hidden":true}],"lang":"en"}""")
        assertEquals(listOf(false, true), r.suggestions.map { it.hidden })
    }

    @Test
    fun liveExamplesFollowTheSlider() {
        val ex = MostJson.decodeFromString(ReplyExample.serializer(), """{"conversation_id":4,"network":"telegram","title":"Bob",
            "text":"Are you coming?","candidates":[{"text":"Yes","confidence":0.62,"supported":true},
            {"text":"ok","confidence":0.3,"supported":false},{"text":"No","confidence":0.21,"supported":true}]}""")
        fun shown(pct: Int) = exampleChips(ex.candidates, pct).filter { it.second }.map { it.first.text }
        assertEquals(listOf("Yes"), shown(40))
        assertEquals(listOf("Yes", "No"), shown(20), "a lower threshold shows more")
        assertEquals(emptyList(), shown(80))
        // A reply the message does not support never shows, however low the threshold.
        assertFalse("ok" in shown(5))
        // Hidden candidates stay listed, so the page can grey them out with their confidence.
        assertEquals(3, exampleChips(ex.candidates, 80).size)
        // Never more than five chips.
        val many = (1..8).map { ReplySuggestion("r$it", confidence = 0.5, supported = true) }
        assertEquals(MaxReplyChips, exampleChips(many, 10).count { it.second })
    }

    @Test
    fun thresholdIsSentAsSet() = runTest {
        val core = Recorder()
        Api(core).setReplySettings(minConfidence = 25)
        assertEquals("replies.set" to buildJsonObject { put("min_confidence", 25) }, core.calls.last())
    }

    @Test
    fun notificationChoices() {
        val evt = buildJsonObject {
            put("system_replies", true)
            put("replies", buildJsonArray { add(kotlinx.serialization.json.JsonPrimitive("Yes!")); add(kotlinx.serialization.json.JsonPrimitive("No")); add(kotlinx.serialization.json.JsonPrimitive(" ")) })
            put("reply_note", "")
        }
        assertEquals(NotificationReplySpec(listOf("Yes!", "No"), allowGenerated = true, label = "Reply"), notificationReplySpec(evt))
        // System suggestions off, no learned ones: no choices and no generated replies.
        assertEquals(NotificationReplySpec(emptyList(), false, "Reply"),
            notificationReplySpec(buildJsonObject { put("system_replies", false) }))
        // An older core without the fields keeps the system's suggestions on.
        assertTrue(notificationReplySpec(buildJsonObject { }).allowGenerated)
        // Incognito: the label says what replying reveals.
        assertEquals("Reply · marks read on WhatsApp", notificationReplySpec(buildJsonObject { put("reply_note", "marks read on WhatsApp") }).label)
    }
}
