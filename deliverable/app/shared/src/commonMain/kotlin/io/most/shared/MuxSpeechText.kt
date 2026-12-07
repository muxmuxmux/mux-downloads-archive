package io.most.shared

// Text for the mux voices (talk-mode.md "mux voices", apps.md "Text to speech: sherpa-onnx"). Their
// pronunciation comes only from an English lexicon, which has no digits, so numbers and times are
// spelled out first; a sentence that still has a word outside the lexicon goes to the system voice.

private val ones = listOf("zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten",
    "eleven", "twelve", "thirteen", "fourteen", "fifteen", "sixteen", "seventeen", "eighteen", "nineteen")
private val tens = listOf("", "", "twenty", "thirty", "forty", "fifty", "sixty", "seventy", "eighty", "ninety")

/** A whole number in English words ("4,215" is "four thousand two hundred fifteen"). */
fun numberWords(n: Long): String {
    if (n < 0) return "minus " + numberWords(-n)
    if (n < 20) return ones[n.toInt()]
    if (n < 100) return tens[(n / 10).toInt()] + if (n % 10 != 0L) " " + ones[(n % 10).toInt()] else ""
    if (n < 1000) return ones[(n / 100).toInt()] + " hundred" + if (n % 100 != 0L) " " + numberWords(n % 100) else ""
    for ((size, name) in listOf(1_000_000_000_000L to "trillion", 1_000_000_000L to "billion", 1_000_000L to "million", 1_000L to "thousand")) {
        if (n >= size) return numberWords(n / size) + " $name" + if (n % size != 0L) " " + numberWords(n % size) else ""
    }
    return n.toString()
}

private val time = Regex("""\b(\d{1,2}):(\d{2})\b""")
private val decimal = Regex("""\b(\d+)\.(\d+)\b""")
private val grouped = Regex("""\b\d{1,3}(?:,\d{3})+\b""")
private val integer = Regex("""\d+""")

/** Spells out times, decimals, numbers and a few symbols, so the lexicon can read them. */
fun spellForLexicon(text: String): String {
    var s = time.replace(text) { m ->
        val h = m.groupValues[1].toLong()
        val min = m.groupValues[2].toLong()
        numberWords(h) + when {
            min == 0L -> " o'clock"
            min < 10 -> " oh " + numberWords(min)
            else -> " " + numberWords(min)
        }
    }
    s = decimal.replace(s) { m -> numberWords(m.groupValues[1].toLong()) + " point " + m.groupValues[2].map { ones[it - '0'] }.joinToString(" ") }
    s = grouped.replace(s) { m -> m.value.replace(",", "") }
    s = integer.replace(s) { m ->
        // Too long for words (a phone number, a code): read digit by digit.
        if (m.value.length > 12) m.value.map { ones[it - '0'] }.joinToString(" ") else numberWords(m.value.toLong())
    }
    return s.replace("%", " percent").replace("&", " and ").replace("+", " plus ")
}

/** Sentences of [text], each with its closing punctuation; never empty pieces. */
fun speechSentences(text: String): List<String> {
    val out = ArrayList<String>()
    val sb = StringBuilder()
    var i = 0
    while (i < text.length) {
        val c = text[i]
        sb.append(c)
        val end = c == '\n' || ((c == '.' || c == '!' || c == '?' || c == '…') && (i + 1 == text.length || text[i + 1].isWhitespace()))
        if (end) {
            sb.toString().trim().takeIf { it.isNotEmpty() }?.let(out::add)
            sb.clear()
        }
        i++
    }
    sb.toString().trim().takeIf { it.isNotEmpty() }?.let(out::add)
    return out
}

private val word = Regex("""[A-Za-z][A-Za-z']*""")

/** The words of [sentence] the lexicon doesn't have ([known] gets them lower-cased). */
fun unknownWords(sentence: String, known: (String) -> Boolean): List<String> =
    word.findAll(sentence).map { it.value.lowercase().trim('\'') }.filter { w ->
        w.isNotEmpty() && !known(w) && !(w.endsWith("'s") && known(w.removeSuffix("'s"))) && !(w.endsWith("s'") && known(w.removeSuffix("'")))
    }.toList()

/** One piece of an utterance and who reads it. */
data class MuxSpeechPart(val text: String, val mux: Boolean)

/**
 * An utterance split for the mux voices: each sentence spelled for the lexicon and read by them,
 * unless it has a word outside the lexicon; then the original sentence goes to the system voice.
 * Neighbouring sentences with the same reader are joined, so voices switch as rarely as possible.
 */
fun planMuxSpeech(text: String, known: (String) -> Boolean): List<MuxSpeechPart> {
    val parts = ArrayList<MuxSpeechPart>()
    for (sentence in speechSentences(text)) {
        val spelled = spellForLexicon(sentence)
        val part = if (unknownWords(spelled, known).isEmpty()) MuxSpeechPart(spelled, true) else MuxSpeechPart(sentence, false)
        val last = parts.lastOrNull()
        if (last != null && last.mux == part.mux) parts[parts.size - 1] = last.copy(text = last.text + " " + part.text)
        else parts += part
    }
    return parts
}
