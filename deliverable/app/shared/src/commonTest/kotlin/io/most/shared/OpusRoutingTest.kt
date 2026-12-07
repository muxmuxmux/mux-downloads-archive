package io.most.shared

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runTest
import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** A stand-in for one engine: it tags what it translates with its name and the pair. */
open class TagEngine(override val name: String, override val languages: List<String>, var on: Boolean = true) : TranslationEngine {
    val installed = mutableSetOf<String>()
    val calls = mutableListOf<String>()
    override val available get() = on
    override suspend fun identify(text: String): String? = if (text.startsWith("Сайн")) "mn" else null
    override suspend fun installedModels() = installed.toSet()
    override suspend fun download(langs: List<String>) { installed += langs }
    override suspend fun delete(lang: String) { installed -= lang }
    override suspend fun translate(text: String, from: String, to: String): String {
        calls += "$from>$to"
        return "$name[$from>$to]($text)"
    }
}

/** OPUS-MT's shape: two directional models, low quality. */
class FakeOpus : TagEngine("opus-mt", listOf("en", "mn")) {
    override fun supports(from: String, to: String) = OpusModels.forPair(from, to) != null
    override suspend fun missingModels(from: String, to: String) = listOfNotNull(OpusModels.forPair(from, to)?.id?.takeIf { it !in installed })
    override fun modelInfo(id: String) = OpusModels.byId(id)!!.info
    override val offeredModels = OpusModels.all.map { it.info }
    override suspend fun translateDetailed(text: String, from: String, to: String) = Translated(translate(text, from, to), name, true)
}

@OptIn(ExperimentalCoroutinesApi::class)
class OpusRoutingTest {
    private val mlkit = TagEngine("mlkit", listOf("en", "sk", "de")).also { it.installed += listOf("en", "sk", "de") }
    private val opus = FakeOpus()
    private val gemini = TagEngine("gemini-nano", listOf("en", "sk", "de", "mn"), on = false)
    private val router = RoutedTranslationEngine(gemini, mlkit, opus)

    @AfterTest
    fun reset() { LanguageTools.translation = NoTranslationEngine }

    @Test
    fun routesGeminiThenMlKitThenOpusWithEnglishPivot() = runTest {
        assertEquals("mlkit", router.engineName("sk", "en"))
        assertEquals("opus-mt", router.engineName("mn", "en"))
        assertEquals("opus-mt", router.engineName("en", "mn"))
        assertEquals("mlkit+opus-mt", router.engineName("sk", "mn"))
        assertEquals("opus-mt+mlkit", router.engineName("mn", "de"))
        assertNull(router.route("sk", "sk"))
        gemini.on = true
        assertEquals("gemini-nano", router.engineName("sk", "mn"), "Gemini Nano goes first when the phone has it")
        gemini.on = false

        opus.installed += OpusModels.EnMn.id
        val r = router.translateDetailed("Ahoj", "sk", "mn")
        assertEquals("opus-mt[en>mn](mlkit[sk>en](Ahoj))", r.text)
        assertEquals("mlkit+opus-mt", r.engine)
        assertTrue(r.lowQuality)
    }

    @Test
    fun missingModelsComeFromEveryHop() = runTest {
        mlkit.installed -= "sk"
        assertEquals(listOf("sk", OpusModels.EnMn.id), router.missingModels("sk", "mn"))
        router.download(listOf("sk", OpusModels.EnMn.id))
        assertTrue("sk" in mlkit.installed && OpusModels.EnMn.id in opus.installed, "each model goes to its own engine")
        assertTrue(router.missingModels("sk", "mn").isEmpty())
        router.delete(OpusModels.EnMn.id)
        assertEquals(listOf(OpusModels.EnMn.id), router.missingModels("en", "mn"))
    }

    @Test
    fun opusTranslationsAreLabelledLowQuality() = runTest {
        LanguageTools.translation = router
        val core = FakeCore()
        val st = ItemTextState(Api(core), CoroutineScope(StandardTestDispatcher(testScheduler)))
        core.prefs[0] = mutableMapOf(TranslatePrefs.TARGET to "en")
        st.loadGlobal(); advanceUntilIdle()

        val need = st.translatePreview("hi", "mn", source = "en")
        assertEquals(TranslatePreview.NeedsModels(listOf(OpusModels.EnMn.id), "en", "mn"), need)
        assertEquals("English → Mongolian model (OPUS-MT, low quality), 114 MB", modelsPhrase(listOf(OpusModels.EnMn.id)))
        opus.installed += OpusModels.EnMn.id
        val ready = st.translatePreview("hi", "mn", source = "en")
        assertEquals(TranslatePreview.Ready("opus-mt[en>mn](hi)", "en", "mn", "opus-mt", lowQuality = true), ready)

        opus.installed += OpusModels.MnEn.id
        val item = textMessage(1, "Сайн байна уу?")
        st.translateItem(item); advanceUntilIdle()
        assertEquals("opus-mt", core.texts[1L to "translation"]?.engine)
        assertEquals("$LOW_QUALITY_LABEL from Mongolian · Show original", st.shownText(item, item.summary).note)
    }

    @Test
    fun marianGreedyDecodingWithAFakeModel() {
        // Vocabulary: </s>=0, <unk>=1, >>mon<<=2, pieces..., <pad>=9.
        val vocab = mapOf("</s>" to 0, "<unk>" to 1, ">>mon<<" to 2, "▁hi" to 3, "▁Сайн" to 4, "▁уу" to 5, "?" to 6, "▁ok" to 7, "<pad>" to 9)
        val spm = SentencePiece.load(spmModel(listOf("▁hi" to -1f, "▁ok" to -1f, "?" to -2f, "▁" to -5f)))
        assertEquals(listOf("▁hi", "?"), spm.encode("hi?"))
        // The fake decoder answers "▁Сайн ▁уу ?" then </s>, whatever the input, and checks what it was given.
        val answer = listOf(4, 5, 6, 0)
        var seenSource: LongArray? = null
        val runner = object : Seq2SeqRunner {
            override fun encode(ids: LongArray): Any { seenSource = ids; return ids.size }
            override fun nextLogits(encoded: Any, sourceLength: Int, prefix: LongArray): FloatArray {
                assertEquals(9L, prefix.first(), "decoding starts from <pad>")
                return FloatArray(10).also { it[answer[prefix.size - 1]] = 5f; it[9] = 99f } // <pad> is never chosen
            }
            override fun close() {}
        }
        val out = MarianTranslator(runner, spm, vocab, ">>mon<<").translate("hi?")
        assertEquals("Сайн уу?", out)
        assertEquals(listOf(2L, 3L, 6L, 0L), seenSource!!.toList(), "target token, pieces, </s>")
        assertEquals(listOf("A b.", "C?", "D"), MarianTranslator.splitSentences("A b. C?\nD"))
    }

    /** A minimal SentencePiece ModelProto with these pieces (type NORMAL) and <unk>. */
    private fun spmModel(pieces: List<Pair<String, Float>>): ByteArray {
        val out = ArrayList<Byte>()
        fun varint(v: Int) { var x = v; while (x >= 0x80) { out += ((x and 0x7F) or 0x80).toByte(); x = x ushr 7 }; out += x.toByte() }
        fun piece(text: String, score: Float, type: Int) {
            val t = text.encodeToByteArray()
            val body = ArrayList<Byte>()
            body += 0x0A; var len = t.size; while (len >= 0x80) { body += ((len and 0x7F) or 0x80).toByte(); len = len ushr 7 }; body += len.toByte(); body.addAll(t.toList())
            body += 0x15; val bits = score.toRawBits(); for (i in 0 until 4) body += ((bits ushr (8 * i)) and 0xFF).toByte()
            body += 0x18; body += type.toByte()
            out += 0x0A; varint(body.size); out.addAll(body)
        }
        piece("<unk>", 0f, 2)
        for ((p, s) in pieces) piece(p, s, 1)
        return out.toByteArray()
    }
}
