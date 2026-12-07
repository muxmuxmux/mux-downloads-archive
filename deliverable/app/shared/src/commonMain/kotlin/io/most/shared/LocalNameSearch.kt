package io.most.shared

private const val Accented = "áàâäãåāăąçćčďđéèêëēěęíìîïīľĺłñńňóòôöõøōőŕřśšşťúùûüūůűýÿžźż"
private const val Plain = "aaaaaaaaacccddeeeeeeeiiiiilllnnnoooooooorrssstuuuuuuuyyzzz"

private val nameCharacters = Regex("[\\p{L} '’ʼ-]+")
private val nameWords = Regex("[\\p{L}\\p{N}]+")
private val titleLetters = Regex("\\p{L}+")
private val identifierPunctuation = setOf('@', ':', '/', '\\', '+', '#')
private const val MaximumTypoWord = 64

/** A name or query, lowercased with Latin accents removed. */
fun foldName(value: String): String = buildString(value.length) {
    for (char in value.lowercase()) {
        if (char.category == CharCategory.NON_SPACING_MARK) continue
        val index = Accented.indexOf(char)
        append(if (index >= 0) Plain[index] else char)
    }
}

internal enum class LocalNameMatch { None, Substring, Typo, WordPrefix, Prefix, Exact }

/** Match display labels in a local result set. The caller supplies only eligible people. */
internal class LocalNameQuery(query: String) {
    private val original = query.trim()
    private val text = foldedNameText(original)
    private val terms = nameWords.findAll(text).map { it.value }.toList()
    private val allowsTypos = nameShape(text) && terms.any { it.length >= 4 }
    val empty get() = text.isEmpty()

    fun name(label: String): LocalNameMatch {
        val folded = foldedNameText(label)
        val literal = literalMatch(folded, text)
        if (literal >= LocalNameMatch.Prefix || terms.isEmpty()) return literal

        val words = nameWords.findAll(folded).map { it.value }.toList()
        val tolerateTypos = allowsTypos && nameShape(folded)
        var usedTypo = false
        for (term in terms) {
            if (words.any { it.startsWith(term) }) continue
            if (!tolerateTypos || words.none { typoPrefix(term, it) }) return literal
            usedTypo = true
        }
        return if (usedTypo) LocalNameMatch.Typo else LocalNameMatch.WordPrefix
    }

    /** Handles are compared as typed, with the existing case-insensitive literal lookup. */
    fun identifier(value: String): LocalNameMatch = literalMatch(value, original)
}

/** Rank only the group rows already offered by the picker's scoped thread list. */
internal fun matchingGroupTitles(groups: List<Thread>, query: String): List<Thread> {
    if (query.isBlank()) return groups
    val matcher = LocalGroupTitleQuery(query)
    return groups.mapNotNull { group ->
        val rank = matcher.title(group.title)
        if (rank == LocalNameMatch.None) null else group to rank
    }.sortedByDescending { it.second }.map { it.first }
}

internal class LocalGroupTitleQuery(query: String) {
    private val text = foldedNameText(query)
    private val nameQuery = LocalNameQuery(query)
    private val compact = nameWords.findAll(text).joinToString("") { it.value }
        .takeIf { it.scalars().size >= 4 && titleLetters.containsMatchIn(it) && text.none { ch -> ch in identifierPunctuation } }
    private val allowTypo = compact != null && titleLetters.matches(compact)

    fun title(title: String): LocalNameMatch {
        val folded = foldedNameText(title)
        val literal = literalMatch(folded, text)
        if (literal >= LocalNameMatch.Prefix || text.any { it in identifierPunctuation } || !titleLetters.containsMatchIn(text)) return literal
        var best = nameQuery.name(title)
        val needle = compact ?: return best
        if (best >= LocalNameMatch.WordPrefix) return best

        val words = nameWords.findAll(folded).map { it.value }.toList()
        for (start in words.indices) {
            val joined = StringBuilder()
            for (end in start until words.size) {
                joined.append(words[end])
                val candidate = joined.toString()
                if (candidate.startsWith(needle)) return LocalNameMatch.WordPrefix
                if (allowTypo && best < LocalNameMatch.Typo) {
                    val letters = titleLetters.find(candidate)?.takeIf { it.range.first == 0 }?.value.orEmpty()
                    if (typoPrefix(needle, letters)) best = LocalNameMatch.Typo
                }
                // With two edits, at most four additional UTF-16 units can belong to the match.
                if (joined.length >= needle.length + 4) break
            }
        }
        return best
    }
}

private fun foldedNameText(value: String): String = buildString(value.length) {
    var gap = false
    for (char in foldName(value)) {
        if (char.isWhitespace()) {
            gap = isNotEmpty()
        } else {
            if (gap) append(' ')
            append(char)
            gap = false
        }
    }
}

private fun nameShape(text: String): Boolean =
    text.isNotEmpty() && text.length <= 512 && (text.length <= 128 || text.encodeToByteArray().size <= 512) &&
        nameCharacters.matches(text)

private fun literalMatch(value: String, query: String): LocalNameMatch = when {
    value.isEmpty() || query.isEmpty() -> LocalNameMatch.None
    value.equals(query, ignoreCase = true) -> LocalNameMatch.Exact
    value.startsWith(query, ignoreCase = true) -> LocalNameMatch.Prefix
    value.contains(query, ignoreCase = true) -> LocalNameMatch.Substring
    else -> LocalNameMatch.None
}

private fun typoPrefix(term: String, word: String): Boolean {
    val needle = term.scalars()
    if (needle.size !in 4..MaximumTypoWord) return false
    val allowed = if (needle.size >= 8) 2 else 1
    val candidate = word.scalars()
    return (candidate.size <= MaximumTypoWord && withinNameEdits(needle, candidate, allowed)) ||
        (candidate.size > needle.size && withinNameEdits(needle, candidate.copyOf(needle.size), allowed))
}

private fun String.scalars(): IntArray {
    val result = IntArray(length)
    var index = 0
    var count = 0
    while (index < length) {
        val first = this[index++]
        val second = getOrNull(index)
        result[count++] = if (first.isHighSurrogate() && second?.isLowSurrogate() == true) {
            index++
            (first.code - 0xD800) * 0x400 + (second.code - 0xDC00) + 0x10000
        } else first.code
    }
    return if (count == length) result else result.copyOf(count)
}

/** Bounded optimal string alignment, including one edit for adjacent transposed characters. */
private fun withinNameEdits(a: IntArray, b: IntArray, allowed: Int): Boolean {
    if (kotlin.math.abs(a.size - b.size) > allowed) return false
    var previousTwo = IntArray(b.size + 1)
    var previous = IntArray(b.size + 1) { it }
    var current = IntArray(b.size + 1)
    for (i in 1..a.size) {
        current[0] = i
        var minimum = i
        for (j in 1..b.size) {
            val cost = if (a[i - 1] == b[j - 1]) 0 else 1
            var edits = minOf(previous[j] + 1, current[j - 1] + 1, previous[j - 1] + cost)
            if (i > 1 && j > 1 && a[i - 1] == b[j - 2] && a[i - 2] == b[j - 1]) {
                edits = minOf(edits, previousTwo[j - 2] + 1)
            }
            current[j] = edits
            minimum = minOf(minimum, edits)
        }
        if (minimum > allowed) return false
        val reuse = previousTwo
        previousTwo = previous
        previous = current
        current = reuse
    }
    return previous[b.size] <= allowed
}
