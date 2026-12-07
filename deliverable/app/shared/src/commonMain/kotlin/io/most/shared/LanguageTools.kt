package io.most.shared

import kotlin.concurrent.Volatile

// On-device language tools (apps.md "On-device language tools"): the engines run on the device
// and never send message text or audio anywhere. Platform code installs the real engines at start;
// tests and platforms without them use the "unavailable" defaults.

/** A multilingual Whisper model the user can download on a tap, with its pinned size and hash. */
data class SpeechModel(
    val id: String,
    val label: String,
    val sizeBytes: Long,
    val url: String,
    val sha256: String,
    val note: String,
)

object SpeechModels {
    private const val BASE_URL = "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/"

    val Base = SpeechModel(
        "ggml-base-q5_1", "Base", 59_707_625, BASE_URL + "ggml-base-q5_1.bin",
        "422f1ae452ade6f30a004d7e5c6a43195e4433bc370bf23fac9cc591f01a8898",
        "Faster; good for English",
    )
    val Small = SpeechModel(
        "ggml-small-q5_1", "Small", 190_085_487, BASE_URL + "ggml-small-q5_1.bin",
        "ae85e4a935d7a567bd102fe55afc16bb595bdb618e11b2fc7591bc08120411bb",
        "Slower; noticeably better for Slovak and Mongolian",
    )
    val all = listOf(Base, Small)

    fun byId(id: String?): SpeechModel? = all.firstOrNull { it.id == id }
}

/** The languages a transcription can be forced to ("Transcribe again as"); "auto" detects it. */
val transcriptionLanguages = listOf("auto", "en", "sk", "mn")

class Transcript(val lang: String, val text: String)

/** On-device speech-to-text for voice notes. */
interface SpeechEngine {
    val available: Boolean

    /** IDs of the speech models that are downloaded and verified. */
    fun installedModels(): List<String>

    /** Downloads and verifies a model; [onProgress] gets the bytes received so far. */
    suspend fun download(model: SpeechModel, onProgress: (Long) -> Unit)

    fun delete(modelId: String)

    /** Transcribes a stored audio file. [language] is a Whisper code or "auto". */
    suspend fun transcribe(audioPath: String, modelId: String, language: String): Transcript

    /** Signals inference start after acquiring the engine and loading the requested model. */
    suspend fun transcribeSamples(
        samples: FloatArray,
        modelId: String,
        language: String,
        livePreview: Boolean,
        onInferenceStarted: () -> Unit,
    ): Transcript =
        throw UnsupportedOperationException("Live transcription is not available on this device")

    /** Whether [modelId] is loaded in memory, so a pass starts without loading it. */
    fun isLoaded(modelId: String): Boolean = true

    /** Loads [modelId] into memory ahead of the first pass (talk-mode.md "Loading speech"). */
    suspend fun prepare(modelId: String) {}

    /** Frees the loaded model unless [SpeechResidency] keeps it; [critical] memory pressure always frees it. */
    fun trim(critical: Boolean) {}
}

/**
 * Keeps the speech model in memory while Talk mode or the voice panel is open, and for
 * [GRACE_MS] after, so a press never waits for it to load again (talk-mode.md "Loading speech").
 */
object SpeechResidency {
    const val GRACE_MS = 3 * 60_000L
    private var holds = 0
    private var releasedAt = 0L

    fun hold() { holds++ }
    fun release() { holds = (holds - 1).coerceAtLeast(0); if (holds == 0) releasedAt = nowMillis() }

    /** Whether memory pressure short of critical should leave the model loaded. */
    fun keep(now: Long = nowMillis()): Boolean = holds > 0 || now - releasedAt < GRACE_MS

    internal fun reset() { holds = 0; releasedAt = 0 }
}

object NoSpeechEngine : SpeechEngine {
    override val available = false
    override fun installedModels() = emptyList<String>()
    override suspend fun download(model: SpeechModel, onProgress: (Long) -> Unit) = throw UnsupportedOperationException("Transcription is not available on this device")
    override fun delete(modelId: String) {}
    override suspend fun transcribe(audioPath: String, modelId: String, language: String): Transcript =
        throw UnsupportedOperationException("Transcription is not available on this device")
}

/** The approximate size of one ML Kit translation model; ML Kit does not report exact sizes. */
const val TRANSLATION_MODEL_BYTES = 30_000_000L

/** A downloadable translation model: an ML Kit language, or one OPUS-MT direction. */
data class TranslationModel(val id: String, val label: String, val sizeBytes: Long, val lowQuality: Boolean = false)

/** A translation with the engine that made it ("mlkit", "opus-mt", "gemini-nano", "mlkit+opus-mt"). */
data class Translated(val text: String, val engine: String, val lowQuality: Boolean = false)

/** On-device translation and language identification. */
interface TranslationEngine {
    val available: Boolean

    /** The languages it can translate between, as BCP-47 codes ("en", "sk"). */
    val languages: List<String>

    /** The language of a text, or null when it can't be told. */
    suspend fun identify(text: String): String?

    /** The IDs of the downloaded models (for ML Kit, language codes). */
    suspend fun installedModels(): Set<String>

    /** Downloads these models. Only called after the user's tap. */
    suspend fun download(langs: List<String>)

    suspend fun delete(lang: String)

    suspend fun translate(text: String, from: String, to: String): String

    /** The engine's name, stored with what it translates. */
    val name: String get() = "mlkit"

    /** True when this engine can translate [from] into [to]. */
    fun supports(from: String, to: String): Boolean = from in languages && to in languages

    /** The models a translation from [from] into [to] still needs. ML Kit goes through English. */
    suspend fun missingModels(from: String, to: String): List<String> {
        val installed = installedModels()
        return listOf(from, to, "en").distinct().filter { it !in installed }
    }

    /** What a model is, for asking before its download. */
    fun modelInfo(id: String): TranslationModel = TranslationModel(id, "${languageName(id)} translation model", TRANSLATION_MODEL_BYTES)

    /** The models this engine can download, for the settings screen; empty when they are per language. */
    val offeredModels: List<TranslationModel> get() = emptyList()

    /** Translates and says which engine did it. */
    suspend fun translateDetailed(text: String, from: String, to: String): Translated = Translated(translate(text, from, to), name)
}

object NoTranslationEngine : TranslationEngine {
    override val available = false
    override val languages = emptyList<String>()
    override suspend fun identify(text: String): String? = null
    override suspend fun installedModels() = emptySet<String>()
    override suspend fun download(langs: List<String>) = throw UnsupportedOperationException("Translation is not available on this device")
    override suspend fun delete(lang: String) {}
    override suspend fun translate(text: String, from: String, to: String): String =
        throw UnsupportedOperationException("Translation is not available on this device")
}

/** The engines in use. Platform code sets them once at start. */
object LanguageTools {
    @Volatile
    var speech: SpeechEngine = NoSpeechEngine

    @Volatile
    var translation: TranslationEngine = NoTranslationEngine

    /** Whether Gemini Nano is ready on this phone, for the settings screen. */
    @Volatile
    var geminiStatus: suspend () -> String = { "Not available on this device" }
}

/** The device's language code ("en", "sk"). */
expect fun deviceLanguage(): String

/** "60 MB", "190 MB". */
fun formatSize(bytes: Long): String = when {
    bytes >= 1_000_000 -> "${(bytes + 500_000) / 1_000_000} MB"
    bytes >= 1_000 -> "${(bytes + 500) / 1_000} kB"
    else -> "$bytes B"
}

private val languageNames = mapOf(
    "en" to "English", "sk" to "Slovak", "mn" to "Mongolian", "cs" to "Czech", "de" to "German",
    "fr" to "French", "es" to "Spanish", "it" to "Italian", "pl" to "Polish", "hu" to "Hungarian",
    "ru" to "Russian", "uk" to "Ukrainian", "zh" to "Chinese", "ja" to "Japanese", "ko" to "Korean",
)

/** The English name of a language code, "Auto" for "auto". */
fun languageName(code: String): String = when (code) {
    "auto" -> "Auto"
    MongolianLatin.LEGACY_CODE -> "Mongolian"
    "" -> "an unknown language"
    else -> languageNames[code.substringBefore('-').lowercase()] ?: platformLanguageName(code)
}

/** The platform's English name for a language code, or the code itself. */
expect fun platformLanguageName(code: String): String

/** True for a voice note: an audio message the network marks as a voice message (views.md). */
fun isVoiceNote(item: Item): Boolean {
    val p = item.payload as? kotlinx.serialization.json.JsonObject ?: return false
    val msgtype = (p["msgtype"] as? kotlinx.serialization.json.JsonPrimitive)?.content
    return item.kind == "message" && msgtype == "m.audio" && p.containsKey("org.matrix.msc3245.voice")
}
