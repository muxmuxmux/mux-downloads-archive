package io.most.shared

internal data class EmojiChoice(
    val value: String,
    val glyph: String,
    val name: String,
    val keywords: String = "",
) {
    val nameWords by lazy { emojiWords(name) }
    val searchWords by lazy { (nameWords + emojiWords(keywords) + emojiWords(value)).distinct() }
}

internal data class EmojiCategory(val label: String, val icon: String, val choices: List<EmojiChoice>)

private val categoryIcons = mapOf(
    "Smileys & Emotion" to "😀", "People & Body" to "👍", "Animals & Nature" to "🐻",
    "Food & Drink" to "🍕", "Travel & Places" to "✈️", "Activities" to "⚽",
    "Objects" to "💡", "Symbols" to "✅", "Flags" to "🏳️",
)

internal class EmojiCatalog(val categories: List<EmojiCategory>) {
    val choices = categories.flatMap { it.choices }
    private val byGlyph = choices.associateBy { it.glyph.emojiPresentationKey() }

    fun permitted(allowed: List<String>): List<EmojiChoice> {
        if (allowed.isEmpty()) return choices
        val providerGlyphs = GitHubReactions.toMap()
        return allowed.filterNot { it.isBlank() }.distinct().map { key ->
            val glyph = providerGlyphs[key] ?: key
            byGlyph[glyph.emojiPresentationKey()]?.copy(value = key) ?: EmojiChoice(key, glyph, key)
        }
    }
}

internal expect fun emojiCatalogText(): String?

internal val bundledEmojiCatalog by lazy {
    val groups = linkedMapOf<String, MutableList<EmojiChoice>>()
    var category = ""
    emojiCatalogText()?.lineSequence()?.forEach { line ->
        if (line.startsWith("# category: ")) {
            category = line.removePrefix("# category: ")
        } else if (line.isNotBlank() && !line.startsWith("# ")) {
            val parts = line.split('\t', limit = 3)
            if (parts.size >= 2 && category in categoryIcons) {
                val (emoji, name) = parts
                groups.getOrPut(category) { mutableListOf() }
                    .add(EmojiChoice(emoji, emoji, name, parts.getOrElse(2) { "" }))
            }
        }
    }
    EmojiCatalog(groups.map { (label, choices) -> EmojiCategory(label, categoryIcons.getValue(label), choices) })
}

private val wordPattern = Regex("[\\p{L}\\p{N}]+")
private fun emojiWords(value: String) = wordPattern.findAll(foldName(value)).map { it.value }.toList()
private fun String.emojiPresentationKey() = replace("\ufe0f", "").replace("\ufe0e", "")

internal fun searchEmoji(choices: List<EmojiChoice>, query: String): List<EmojiChoice> {
    val text = query.trim()
    if (text.isEmpty()) return choices
    val glyph = text.emojiPresentationKey()
    val terms = emojiWords(text)
    return choices.mapNotNull { choice ->
        val rank = when {
            choice.value.equals(text, ignoreCase = true) || choice.glyph.emojiPresentationKey() == glyph -> 0
            terms.isEmpty() -> return@mapNotNull null
            terms == choice.nameWords -> 1
            terms.all { term -> choice.nameWords.any { it.startsWith(term) } } -> 2
            terms.all { term -> choice.searchWords.any { it.startsWith(term) } } -> 3
            else -> return@mapNotNull null
        }
        choice to rank
    }.sortedBy { it.second }.map { it.first }
}

internal fun recentEmojiChoices(glyphs: List<String>, choices: List<EmojiChoice>): List<EmojiChoice> {
    val byGlyph = choices.asReversed().associateBy { it.glyph.emojiPresentationKey() }
    return glyphs.mapNotNull { byGlyph[it.emojiPresentationKey()] }.distinctBy { it.value }
}
