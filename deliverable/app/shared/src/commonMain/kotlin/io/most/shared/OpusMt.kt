package io.most.shared

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.int

// OPUS-MT for the languages ML Kit lacks, Mongolian first (apps.md "OPUS-MT").

/** One file of an OPUS-MT model, pinned by size and SHA-256 (deps.lock). */
data class ModelFile(val path: String, val sizeBytes: Long, val sha256: String)

/** One OPUS-MT direction: its files at a pinned Hugging Face revision, and the target token it needs. */
data class OpusModel(
    val id: String,
    val from: String,
    val to: String,
    val repo: String,
    val revision: String,
    val files: List<ModelFile>,
    val targetToken: String? = null,
) {
    val sizeBytes: Long get() = files.sumOf { it.sizeBytes }
    fun url(f: ModelFile) = "https://huggingface.co/$repo/resolve/$revision/${f.path}"
    val info: TranslationModel
        get() = TranslationModel(id, "${languageName(from)} → ${languageName(to)} model (OPUS-MT, low quality)", sizeBytes, lowQuality = true)
}

object OpusModels {
    val MnEn = OpusModel(
        id = "opus-mt-mul-en", from = "mn", to = "en",
        repo = "Xenova/opus-mt-mul-en", revision = "72a05e47cee89c718a9db4dc70d02fef3bc39de8",
        files = listOf(
            ModelFile("onnx/encoder_model_quantized.onnx", 52_475_294, "5ce609a524375dbdd9c66b62b82b41abc667799022667ce424f20c245bd56925"),
            ModelFile("onnx/decoder_model_quantized.onnx", 59_414_338, "8ac053f1ef3db2dd9013fe66bfc9e30c0a762457ec11610f1e6b0a5cab9ac8d7"),
            ModelFile("source.spm", 706_917, "c4a99ea3602b29fbf901ade8b93a45efa3d7c64eab8fc5fa812383efa327a87d"),
            ModelFile("vocab.json", 1_552_293, "b1a8216e6f605e72eff0ebfbfc4956e3a906f965c18943843650595e7639bafb"),
        ),
    )
    val EnMn = OpusModel(
        id = "opus-mt-en-mul", from = "en", to = "mn",
        repo = "Xenova/opus-mt-en-mul", revision = "e57f9759f8e1e9ed97067bfc11e53e1eab63e57e",
        files = listOf(
            ModelFile("onnx/encoder_model_quantized.onnx", 52_443_550, "f10f49c2691043ba7cfd2a85d86f84dddda428d4209cf9b495f6e114b313737a"),
            ModelFile("onnx/decoder_model_quantized.onnx", 59_382_346, "12c04e64038937e2b51483e9b8cb378ee5be5bad0dbf206097ebe01e507ecc34"),
            ModelFile("source.spm", 790_473, "9129bf81ef9d5fcc1797ea3061e789dc5f9e5602786b0490238d207d4219e0f5"),
            ModelFile("vocab.json", 1_548_192, "6ded021d39a6bd63339a045a0868f69d29aa8f3b6e53f43af2037246a5aeaca0"),
        ),
        targetToken = ">>mon<<",
    )
    val all = listOf(MnEn, EnMn)
    fun byId(id: String) = all.firstOrNull { it.id == id }
    fun forPair(from: String, to: String) = all.firstOrNull { it.from == from && it.to == to }
}

/** A Marian encoder-decoder that a runtime (ONNX Runtime on Android) runs. */
interface Seq2SeqRunner {
    /** Runs the encoder over the source token IDs; the result is passed back to [nextLogits]. */
    fun encode(ids: LongArray): Any

    /** The decoder's logits for the token after [prefix], given the encoder output. */
    fun nextLogits(encoded: Any, sourceLength: Int, prefix: LongArray): FloatArray

    fun close()
}

/**
 * Greedy OPUS-MT translation: SentencePiece pieces → vocabulary IDs (with the target token first,
 * if any) → encoder → decoder one token at a time until `</s>`. Text is split into sentences first,
 * because Marian models drop or garble later sentences of a long input.
 */
class MarianTranslator(
    private val runner: Seq2SeqRunner,
    private val tokenizer: SentencePiece,
    private val vocab: Map<String, Int>,
    private val targetToken: String? = null,
) {
    private val inverse = vocab.entries.associate { (k, v) -> v to k }
    private val eos = vocab["</s>"] ?: 0
    private val unk = vocab["<unk>"] ?: 1
    private val pad = vocab["<pad>"] ?: error("vocabulary has no <pad>")

    fun translate(text: String): String = splitSentences(text).joinToString(" ") { translateSentence(it) }.trim()

    private fun translateSentence(sentence: String): String {
        val pieces = tokenizer.encode(sentence)
        if (pieces.isEmpty()) return ""
        val ids = buildList {
            targetToken?.let { add((vocab[it] ?: error("vocabulary has no $it")).toLong()) }
            pieces.forEach { add((vocab[it] ?: unk).toLong()) }
            add(eos.toLong())
        }.toLongArray()
        val encoded = runner.encode(ids)
        val out = ArrayList<Long>()
        out += pad.toLong() // Marian's decoder starts from the pad token
        repeat(ids.size * 2 + 10) {
            val logits = runner.nextLogits(encoded, ids.size, out.toLongArray())
            var best = -1
            var bestScore = Float.NEGATIVE_INFINITY
            for (i in logits.indices) {
                if (i == pad) continue
                if (logits[i] > bestScore) { bestScore = logits[i]; best = i }
            }
            if (best == eos || best < 0) return decode(out.drop(1))
            out += best.toLong()
        }
        return decode(out.drop(1))
    }

    private fun decode(ids: List<Long>): String =
        ids.mapNotNull { inverse[it.toInt()] }.filter { !(it.startsWith("<") && it.endsWith(">")) }
            .joinToString("").replace(SentencePiece.SPACE, ' ').trim()

    companion object {
        /** Reads a Marian vocab.json (piece → ID). */
        fun parseVocab(json: String): Map<String, Int> =
            (Json.parseToJsonElement(json) as JsonObject).mapValues { (it.value as JsonPrimitive).int }

        /** Splits after ., !, ? (and their full-width forms) followed by whitespace, and at line breaks. */
        fun splitSentences(text: String): List<String> =
            text.split('\n').flatMap { line -> line.split(Regex("(?<=[.!?。！？])\\s+")) }.map { it.trim() }.filter { it.isNotEmpty() }
    }
}
