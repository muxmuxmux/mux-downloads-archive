package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp

// Jumbo emoji (views.md "Jumbo emoji"): a message of only one to six emoji shows them large, with no
// bubble behind them.

/** One emoji of a jumbo message: a Unicode emoji sequence, or a network's custom emoji. */
sealed interface JumboPart {
    data class Unicode(val text: String) : JumboPart
    data class Custom(val emoticon: Emoticon) : JumboPart
}

/** The most emoji a message may hold and still show jumbo. */
const val MaxJumboEmoji = 6

/** The size of a jumbo message's emoji, by how many it holds (Messenger's steps). */
fun jumboEmojiSize(count: Int): TextUnit = when (count) {
    1 -> 56.sp
    2 -> 48.sp
    3 -> 40.sp
    else -> 32.sp
}

private fun codePointAt(s: String, i: Int): Int {
    val c = s[i]
    if (c.isHighSurrogate() && i + 1 < s.length && s[i + 1].isLowSurrogate()) {
        return ((c.code - 0xD800) shl 10) + (s[i + 1].code - 0xDC00) + 0x10000
    }
    return c.code
}

private fun charCount(cp: Int) = if (cp >= 0x10000) 2 else 1

private const val VS16 = 0xFE0F
private const val VS15 = 0xFE0E
private const val ZWJ = 0x200D
private const val KEYCAP = 0x20E3

private fun isRegionalIndicator(cp: Int) = cp in 0x1F1E6..0x1F1FF
private fun isSkinTone(cp: Int) = cp in 0x1F3FB..0x1F3FF
private fun isTag(cp: Int) = cp in 0xE0020..0xE007F

/** Pictographs that are emoji only when followed by VS16 (they default to text). */
private fun needsVs16(cp: Int) = cp == 0x00A9 || cp == 0x00AE || cp == 0x2122 || cp == 0x203C || cp == 0x2049 ||
    cp == 0x2139 || cp == 0x24C2 || cp in 0x2190..0x21FF || cp in 0x25A0..0x25FF || cp == 0x2934 || cp == 0x2935

/** Pictographs shown as emoji. */
private fun isPictograph(cp: Int) = cp in 0x1F000..0x1FAFF || cp in 0x1FC00..0x1FFFD || cp in 0x2600..0x27BF ||
    cp in 0x2300..0x23FF || cp in 0x2B00..0x2BFF || cp == 0x3030 || cp == 0x303D || cp == 0x3297 || cp == 0x3299 || needsVs16(cp)

/**
 * The end of the emoji sequence that starts at [start] (a ZWJ sequence with its skin tones, VS16 and
 * tags, a flag, or a keycap), or -1 when no emoji starts there.
 */
internal fun emojiSequenceEnd(s: String, start: Int): Int {
    var i = start
    val first = codePointAt(s, i)
    if (first in '0'.code..'9'.code || first == '#'.code || first == '*'.code) {
        i++
        if (i < s.length && codePointAt(s, i) == VS16) i++
        return if (i < s.length && codePointAt(s, i) == KEYCAP) i + 1 else -1
    }
    if (isRegionalIndicator(first)) {
        i += charCount(first)
        if (i < s.length && isRegionalIndicator(codePointAt(s, i))) i += charCount(codePointAt(s, i))
        return i
    }
    fun element(): Boolean {
        if (i >= s.length) return false
        val cp = codePointAt(s, i)
        if (!isPictograph(cp)) return false
        i += charCount(cp)
        var vs16 = false
        if (i < s.length && codePointAt(s, i) == VS15) return false
        if (i < s.length && codePointAt(s, i) == VS16) { vs16 = true; i++ }
        if (i < s.length && isSkinTone(codePointAt(s, i))) { vs16 = true; i += 2 }
        if (needsVs16(cp) && !vs16) return false
        while (i < s.length && isTag(codePointAt(s, i))) i += 2
        return true
    }
    if (!element()) return -1
    while (i < s.length && codePointAt(s, i) == ZWJ) {
        i++
        if (!element()) return -1
    }
    return i
}

/**
 * The emoji of a message that is only emoji, one to [max] of them with whitespace ignored, or null.
 * [emoticons] are the message's custom emoji, matched by their alt text.
 */
fun jumboEmoji(text: String, emoticons: List<Emoticon> = emptyList(), max: Int = MaxJumboEmoji): List<JumboPart>? {
    val parts = mutableListOf<JumboPart>()
    var i = 0
    while (i < text.length) {
        if (text[i].isWhitespace()) { i++; continue }
        val custom = emoticons.firstOrNull { it.alt.isNotEmpty() && text.startsWith(it.alt, i) }
        if (custom != null) {
            parts += JumboPart.Custom(custom)
            i += custom.alt.length
        } else {
            val end = emojiSequenceEnd(text, i)
            if (end < 0) return null
            parts += JumboPart.Unicode(text.substring(i, end))
            i = end
        }
        if (parts.size > max) return null
    }
    return parts.takeIf { it.isNotEmpty() }
}

/** The jumbo emoji of a chat message, or null when it shows a normal bubble. */
fun Item.jumboParts(): List<JumboPart>? {
    if (kind != "message" || redacted || reply != null || poll != null || blobRef.isNotBlank()) return null
    if (msgType() !in setOf("", "m.text", "m.emote")) return null
    return jumboEmoji(summary, emoticons())
}

/** A jumbo message's emoji in a row, at [jumboEmojiSize]. */
@Composable
fun JumboEmojiRow(api: Api?, parts: List<JumboPart>, modifier: Modifier = Modifier) {
    val size = jumboEmojiSize(parts.size)
    Row(modifier.padding(horizontal = 2.dp, vertical = 2.dp), horizontalArrangement = Arrangement.spacedBy(2.dp),
        verticalAlignment = Alignment.CenterVertically) {
        for (part in parts) when (part) {
            is JumboPart.Unicode -> Text(part.text, style = TextStyle(fontSize = size, lineHeight = 1.15.em))
            is JumboPart.Custom -> EmojiImage(api, part.emoticon.src, (size.value * 1.2f).dp, part.emoticon.alt) {
                Text(part.emoticon.alt, style = TextStyle(fontSize = size, lineHeight = 1.15.em))
            }
        }
    }
}
