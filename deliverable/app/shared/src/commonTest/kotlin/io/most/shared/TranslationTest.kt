package io.most.shared

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runTest
import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** A translator over a tiny phrasebook; detection goes by a word list. Nothing leaves the test. */
class FakeTranslation : TranslationEngine {
    val installed = mutableSetOf<String>()
    val downloads = mutableListOf<List<String>>()
    val translations = mutableListOf<Triple<String, String, String>>()
    override val available = true
    override val languages = listOf("en", "sk", "cs", "de")
    override suspend fun identify(text: String): String? = when {
        text.contains("Ahoj") -> "sk"
        text.contains("Сайн") -> "mn"
        text.contains("Hello") -> "en"
        else -> null
    }
    override suspend fun installedModels() = installed.toSet()
    override suspend fun download(langs: List<String>) { downloads += langs; installed += langs }
    override suspend fun delete(lang: String) { installed -= lang }
    override suspend fun translate(text: String, from: String, to: String): String {
        translations += Triple(text, from, to)
        return "[$from→$to] $text"
    }
}

@OptIn(ExperimentalCoroutinesApi::class)
class TranslationTest {
    @AfterTest
    fun reset() {
        LanguageTools.translation = NoTranslationEngine
    }

    private fun TestScope.setup(): Triple<FakeCore, ItemTextState, FakeTranslation> {
        val tr = FakeTranslation()
        LanguageTools.translation = tr
        val core = FakeCore()
        return Triple(core, ItemTextState(Api(core), CoroutineScope(StandardTestDispatcher(testScheduler))), tr)
    }

    @Test
    fun aReceivedMessageNeedsModelsThenTranslatesAndToggles() = runTest {
        val (core, st, tr) = setup()
        core.prefs[0] = mutableMapOf(TranslatePrefs.TARGET to "en")
        st.loadGlobal(); advanceUntilIdle()
        val item = textMessage(1, "Ahoj, ako sa máš")

        st.translateItem(item); advanceUntilIdle()
        assertEquals(listOf("sk", "en"), st.needModels[1], "missing models are asked for, never downloaded on their own")
        assertTrue(tr.downloads.isEmpty())

        st.downloadTranslationModels(listOf("sk", "en")) { st.translateItem(item) }
        advanceUntilIdle()
        assertEquals(listOf(listOf("sk", "en")), tr.downloads)
        val saved = core.texts[1L to "translation"]
        assertEquals("[sk→en] Ahoj, ako sa máš", saved?.text)
        assertEquals("sk", saved?.sourceLang)
        assertEquals("en", saved?.lang)
        assertNull(st.needModels[1])

        val shown = st.shownText(item, item.summary)
        assertEquals("[sk→en] Ahoj, ako sa máš", shown.text)
        assertEquals("Translated from Slovak · Show original", shown.note)
        shown.toggle!!()
        assertEquals("Ahoj, ako sa máš", st.shownText(item, item.summary).text)
    }

    @Test
    fun untranslatableMessagesSaySo() = runTest {
        val (core, st, tr) = setup()
        tr.installed += listOf("en", "sk")
        st.loadGlobal(); advanceUntilIdle()
        st.translateItem(textMessage(1, "Сайн байна уу")); advanceUntilIdle()
        assertEquals("Mongolian can't be translated on this device", st.translateErrors[1])
        st.translateItem(textMessage(2, "Hello there")); advanceUntilIdle()
        assertEquals("Already in English", st.translateErrors[2])
        st.translateItem(textMessage(3, "ok")); advanceUntilIdle()
        assertEquals(true, st.undetected[3], "an unrecognized language offers a choice instead of an error")
        assertTrue(tr.translations.isEmpty())
        assertTrue(core.texts.isEmpty())
    }

    @Test
    fun theContactLanguagePairAppliesInBothDirectionsWithIndependentSwitches() = runTest {
        val (core, st, _) = setup()
        val settings = ContactTranslationSettings("en", "sk", alwaysIncoming = false, alwaysOutgoing = true)
        val conversations = listOf(7L, 8L)
        for (id in conversations) st.saveConversationPrefs(id, settings.preferences("mn"))
        for (id in conversations) {
            val prefs = core.prefs.getValue(id)
            assertEquals("en", prefs[TranslatePrefs.INCOMING_TO])
            assertEquals("en", prefs[TranslatePrefs.SEND_FROM])
            assertEquals("sk", prefs[TranslatePrefs.INCOMING_FROM])
            assertEquals("sk", prefs[TranslatePrefs.SEND])
            assertNull(prefs[TranslatePrefs.INCOMING])
            assertEquals(settings, ContactTranslationSettings.from(prefs))
        }

        val detected = settings.copy(theirLanguage = null, alwaysIncoming = true, alwaysOutgoing = false)
        st.saveConversationPrefs(7, detected.preferences("mn"))
        val prefs = core.prefs.getValue(7)
        assertNull(prefs[TranslatePrefs.INCOMING_FROM])
        assertNull(prefs[TranslatePrefs.SEND_LAST])
        assertNull(prefs[TranslatePrefs.SEND])
        assertEquals("1", prefs[TranslatePrefs.INCOMING])
        assertEquals(detected, ContactTranslationSettings.from(prefs))
        assertEquals(settings, ContactTranslationSettings.from(core.prefs.getValue(8)))
    }

    @Test
    fun alwaysTranslateIncomingSkipsOwnMessagesAndRunsOnce() = runTest {
        val (core, st, tr) = setup()
        tr.installed += listOf("en", "sk")
        core.prefs[7] = mutableMapOf(TranslatePrefs.INCOMING to "1")
        st.loadGlobal(); st.loadConversation(7)
        val incoming = textMessage(1, "Ahoj")
        val mine = textMessage(2, "Ahoj", fromMe = true)
        st.load(1); st.load(2)
        advanceUntilIdle()
        st.autoTranslate(incoming); st.autoTranslate(mine); advanceUntilIdle()
        assertEquals(1, tr.translations.size)
        st.forget(1, "translation")
        st.autoTranslate(incoming); advanceUntilIdle()
        assertEquals(1, tr.translations.size, "auto-translate tries an item once per run")
    }

    @Test
    fun aVoiceNoteIsTranslatedThroughItsTranscript() = runTest {
        val (_, st, tr) = setup()
        tr.installed += listOf("en", "sk")
        val voice = voiceNote(5)
        assertNull(translatableText(st, voice), "no transcript, nothing to translate")
        st.remember(ItemText(5, "transcript", lang = "sk", text = "Ahoj z hlasovky"))
        st.translateItem(voice); advanceUntilIdle()
        assertEquals(Triple("Ahoj z hlasovky", "sk", "en"), tr.translations.single())
    }

    @Test
    fun alwaysTranslateAndSendInterceptsSendAndOfferStop() = runTest {
        val (core, st, _) = setup()
        val api = Api(core)
        var draft = "Hello"
        val ctl = TranslateSend(st, api, 7, { draft }, { draft = it }, { text -> api.send(7, text) })
        assertEquals(listOf("Translate and send…"), ctl.entries().map { it.label })
        assertTrue(!ctl.interceptSend(), "a plain Send is not intercepted")

        st.setConversation(7, TranslatePrefs.SEND, "sk"); advanceUntilIdle()
        assertEquals(listOf("Translate and send → Slovak…", "Stop translating"), ctl.entries().map { it.label })
        assertTrue(ctl.interceptSend(), "with Always on, Send opens the preview")
        assertTrue(ctl.open)
        assertTrue(core.sent.isEmpty(), "nothing is sent before the preview is confirmed")

        ctl.entries()[1].onClick(); advanceUntilIdle()
        assertNull(core.prefs[7]?.get(TranslatePrefs.SEND))
        draft = ""
        assertTrue(!ctl.interceptSend())
    }

    @Test
    fun confirmingSendsTheTranslationAndKeepsTheOriginal() = runTest {
        val (core, st, _) = setup()
        val api = Api(core)
        val ctl = TranslateSend(st, api, 7, { "Hello" }, {}, { text -> api.send(7, text) })
        ctl.confirm("Ahoj", "Hello ", "en", "sk", always = true)
        advanceUntilIdle()
        assertEquals(listOf(7L to "Ahoj"), core.sent, "the network gets the translation")
        val original = core.texts.values.single { it.kind == "original" }
        assertEquals("Hello", original.text)
        assertEquals("en", original.lang)
        assertEquals("sk", core.prefs[7]?.get(TranslatePrefs.SEND))
        assertEquals("sk", core.prefs[7]?.get(TranslatePrefs.SEND_LAST))
        val sentItem = Item(id = original.itemId, conversationId = 7, fromMe = true, summary = "Ahoj")
        assertEquals("Translated from English · Show original", st.shownText(sentItem, "Ahoj").note)

        ctl.confirm("Ahoj", "Hello", "en", "sk", always = false)
        advanceUntilIdle()
        assertNull(core.prefs[7]?.get(TranslatePrefs.SEND), "Once clears Always")
    }

    @Test
    fun previewNeverReturnsTheDraftAsATranslation() = runTest {
        val (_, st, tr) = setup()
        st.loadGlobal(); advanceUntilIdle()
        // The reported bug: "hi" to Nadja. Detection fails on "hi", the user's language (English) is
        // assumed, and a target of English must fail rather than send "hi" as it is.
        val same = st.translatePreview("hi", "en")
        assertTrue(same is TranslatePreview.Failed, "same language must not pass the draft through: $same")
        assertEquals("en", same.from)
        val mongolian = st.translatePreview("hi", "mn")
        assertEquals(TranslatePreview.Failed("Mongolian can't be translated on this device"), mongolian)
        assertEquals(TranslatePreview.NeedsModels(listOf("en", "sk"), "en", "sk"), st.translatePreview("hi", "sk"))
        tr.installed += listOf("en", "sk")
        assertEquals(TranslatePreview.Ready("[en→sk] hi", "en", "sk", "mlkit"), st.translatePreview(" hi ", "sk"))
        assertEquals(TranslatePreview.Ready("[sk→en] Ahoj", "sk", "en", "mlkit"), st.translatePreview("Ahoj", "en"))
        assertEquals(TranslatePreview.Ready("[sk→en] hi", "sk", "en", "mlkit"), st.translatePreview("hi", "en", source = "sk"), "an explicit source wins")
        assertTrue(st.translatePreview("  ", "sk") is TranslatePreview.Failed)
        assertTrue(tr.translations.none { it.second == it.third })
    }

    @Test
    fun anExplicitPairIsUsedExactly() = runTest {
        val (core, st, tr) = setup()
        tr.installed += listOf("en", "sk")
        // Matus's phone: his own language is Slovak, and "hi" can't be detected.
        core.prefs[0] = mutableMapOf(TranslatePrefs.TARGET to "sk")
        st.loadGlobal(); advanceUntilIdle()
        val r = st.translatePreview("hi", "sk", source = "en")
        assertEquals(TranslatePreview.Ready("[en→sk] hi", "en", "sk", "mlkit"), r, "explicit English → Slovak translates, never copies")
        assertTrue(r !is TranslatePreview.Ready || r.text != "hi")
        assertEquals(Triple("hi", "en", "sk"), tr.translations.single())
    }

    @Test
    fun theLastPickedPairIsRememberedPerConversation() = runTest {
        val (core, st, _) = setup()
        val api = Api(core)
        val ctl = TranslateSend(st, api, 7, { "hi" }, {}, { text -> api.send(7, text) })
        assertEquals(null to null, ctl.startPair())
        ctl.picked("en", null); ctl.picked(null, "sk"); advanceUntilIdle()
        assertEquals("en" to "sk", ctl.startPair(), "the explicit pair is the next default, even before a send")
        assertEquals("sk", core.prefs[7]?.get(TranslatePrefs.SEND_LAST))
        assertEquals("en", core.prefs[7]?.get(TranslatePrefs.SEND_FROM))
        assertEquals("Translate and send (English → Slovak)…", ctl.entries().single().label)
        val other = TranslateSend(st, api, 8, { "hi" }, {}, { null })
        assertEquals(null to null, other.startPair(), "pairs are per conversation")
    }

    @Test
    fun aFailingEngineIsAnErrorNotTheOriginal() = runTest {
        val base = FakeTranslation()
        base.installed += listOf("en", "sk")
        val broken = object : TranslationEngine by base {
            override suspend fun translate(text: String, from: String, to: String): String = throw IllegalStateException("model corrupt")
            override suspend fun translateDetailed(text: String, from: String, to: String): Translated = throw IllegalStateException("model corrupt")
        }
        LanguageTools.translation = broken
        val st = ItemTextState(Api(FakeCore()), CoroutineScope(StandardTestDispatcher(testScheduler)))
        assertEquals(TranslatePreview.Failed("model corrupt"), st.translatePreview("Hello", "sk"))
    }

    @Test
    fun modelPhrases() {
        assertEquals("Slovak translation model, about 30 MB", modelsPhrase(listOf("sk")))
        assertEquals("Slovak and English translation models, about 30 MB each", modelsPhrase(listOf("sk", "en")))
    }
}
