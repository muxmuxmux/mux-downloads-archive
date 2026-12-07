package io.most.shared

/**
 * Routes each language pair to an on-device engine (apps.md "Translation: three engines, routed per
 * language pair"): Gemini Nano when the phone offers it and it covers the pair, then ML Kit, then
 * OPUS-MT, pivoting through English with ML Kit for pairs like Slovak → Mongolian. Language ID
 * always comes from ML Kit.
 */
class RoutedTranslationEngine(
    private val gemini: TranslationEngine?,
    private val mlkit: TranslationEngine,
    private val opus: TranslationEngine,
) : TranslationEngine {
    /** One hop of a route. */
    data class Step(val engine: TranslationEngine, val from: String, val to: String)

    override val available: Boolean get() = mlkit.available || opus.available || gemini?.available == true

    override val languages: List<String>
        get() = (mlkit.languages + opus.languages).distinct()

    override val name: String get() = "routed"

    override fun supports(from: String, to: String): Boolean = from != to && route(from, to) != null

    /** The engines a translation from [from] into [to] goes through, or null when none can. */
    fun route(from: String, to: String): List<Step>? {
        if (from == to) return null
        gemini?.takeIf { it.available && it.supports(from, to) }?.let { return listOf(Step(it, from, to)) }
        if (mlkit.available && mlkit.supports(from, to)) return listOf(Step(mlkit, from, to))
        if (!opus.available) return null
        if (opus.supports(from, to)) return listOf(Step(opus, from, to))
        // Pivot through English: one side on ML Kit, the other on OPUS-MT.
        if (opus.supports(from, "en") && mlkit.supports("en", to)) return listOf(Step(opus, from, "en"), Step(mlkit, "en", to))
        if (mlkit.supports(from, "en") && opus.supports("en", to)) return listOf(Step(mlkit, from, "en"), Step(opus, "en", to))
        return null
    }

    /** "mlkit", "opus-mt", "gemini-nano", or "mlkit+opus-mt" for a pivot. */
    fun engineName(from: String, to: String): String? = route(from, to)?.joinToString("+") { it.engine.name }

    override suspend fun identify(text: String): String? = mlkit.identify(text)

    override suspend fun installedModels(): Set<String> = mlkit.installedModels() + opus.installedModels()

    private fun owner(id: String): TranslationEngine = if (opus.offeredModels.any { it.id == id }) opus else mlkit

    override suspend fun download(langs: List<String>) {
        langs.groupBy { owner(it) }.forEach { (engine, ids) -> engine.download(ids) }
    }

    override suspend fun delete(lang: String) = owner(lang).delete(lang)

    override fun modelInfo(id: String): TranslationModel = owner(id).modelInfo(id)

    override val offeredModels: List<TranslationModel> get() = opus.offeredModels

    override suspend fun missingModels(from: String, to: String): List<String> {
        val steps = route(from, to) ?: return emptyList()
        return steps.flatMap { it.engine.missingModels(it.from, it.to) }.distinct()
    }

    override suspend fun translate(text: String, from: String, to: String): String = translateDetailed(text, from, to).text

    override suspend fun translateDetailed(text: String, from: String, to: String): Translated {
        val steps = route(from, to) ?: throw IllegalStateException("${languageName(from)} → ${languageName(to)} can't be translated on this device")
        var out = text
        var low = false
        for (s in steps) {
            val r = s.engine.translateDetailed(out, s.from, s.to)
            out = r.text
            low = low || r.lowQuality
        }
        return Translated(out, steps.joinToString("+") { it.engine.name }, low)
    }
}

/** The engine name stored with a translation, as people read it. */
fun engineLabel(engine: String): String = engine.split('+').joinToString(" + ") {
    when (it) {
        "mlkit" -> "ML Kit"
        "opus-mt" -> "OPUS-MT"
        "gemini-nano" -> "Gemini Nano"
        else -> it
    }
}

/** True for translations made at least partly by OPUS-MT. */
fun isLowQualityEngine(engine: String): Boolean = engine.split('+').contains("opus-mt")
