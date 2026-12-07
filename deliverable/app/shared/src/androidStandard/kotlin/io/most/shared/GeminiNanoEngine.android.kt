package io.most.shared

import com.google.mlkit.genai.common.FeatureStatus
import com.google.mlkit.genai.prompt.GenerativeModel
import com.google.mlkit.genai.prompt.Generation

/**
 * Gemini Nano through ML Kit GenAI's Prompt API (apps.md "Translation: three engines"). It runs in
 * Android's AICore on the device; nothing goes to a cloud model. It is used only while [refresh]
 * reports the on-device model as available; on phones without it (the Galaxy S23) it is skipped.
 */
class GeminiNanoEngine(private val alsoCovers: () -> List<String>) : TranslationEngine {
    private val model: GenerativeModel? by lazy { try { Generation.getClient() } catch (e: Throwable) { null } }

    @Volatile
    private var status = FeatureStatus.UNAVAILABLE

    /** Asks AICore whether the on-device model is ready; call at start and from settings. */
    suspend fun refresh(): Int {
        status = try { model?.checkStatus() ?: FeatureStatus.UNAVAILABLE } catch (e: Exception) { e.rethrowCancellation(); FeatureStatus.UNAVAILABLE }
        return status
    }

    /** "Available", "Can be downloaded by Android", "Downloading" or "Not available on this phone". */
    val statusText: String
        get() = when (status) {
            FeatureStatus.AVAILABLE -> "Available"
            FeatureStatus.DOWNLOADABLE -> "Not downloaded yet (Android manages it)"
            FeatureStatus.DOWNLOADING -> "Android is downloading it"
            else -> "Not available on this phone"
        }

    override val available: Boolean get() = status == FeatureStatus.AVAILABLE
    override val languages: List<String> get() = (alsoCovers() + "mn").distinct()
    override val name = "gemini-nano"
    override fun supports(from: String, to: String) = available && from != to && from in languages && to in languages
    override suspend fun identify(text: String): String? = null
    override suspend fun installedModels(): Set<String> = emptySet()
    override suspend fun missingModels(from: String, to: String): List<String> = emptyList()
    override suspend fun download(langs: List<String>) {}
    override suspend fun delete(lang: String) {}

    override suspend fun translate(text: String, from: String, to: String): String {
        val m = model ?: throw IllegalStateException("Gemini Nano is not available on this phone")
        val prompt = "Translate the following message from ${languageName(from)} to ${languageName(to)}. " +
            "Reply with the translation only, without quotes or comments.\n\n$text"
        val out = m.generateContent(prompt).candidates.firstOrNull()?.text?.trim()
        if (out.isNullOrEmpty()) throw IllegalStateException("Gemini Nano returned no translation")
        return out
    }
}

/** The app's Gemini Nano engine, for the settings screen's status line. */
object GeminiNano {
    @Volatile
    var engine: GeminiNanoEngine? = null
}
