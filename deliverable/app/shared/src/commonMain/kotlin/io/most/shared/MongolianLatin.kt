package io.most.shared

/**
 * Informal Mongolian romanisation → Cyrillic (views.md "Mongolian in Latin letters"), so OPUS-MT,
 * which expects Cyrillic, can translate chat text such as "oor gazar ymar unetei bga bol".
 * Rule-based and on the device: a slang dictionary first, then digraphs, vowel pairs and vowel
 * harmony for o/ө and u/ү.
 */
object MongolianLatin {
    /** An older separate choice for Mongolian in Latin letters; read as plain Mongolian ("mn"). */
    const val LEGACY_CODE = "mn-Latn"

    /** A language code as stored, with the old Latin-Mongolian code folded into Mongolian. */
    fun normalize(code: String?): String? = if (code == LEGACY_CODE) "mn" else code

    /** True when [text] has a word written in Latin letters. */
    fun hasLatin(text: String): Boolean = text.any { it in 'a'..'z' || it in 'A'..'Z' }

    /** Common chat abbreviations, slang and words the rules get wrong. */
    private val words = mapOf(
        "bga" to "байгаа", "bgaa" to "байгаа", "baigaa" to "байгаа",
        "bn" to "байна", "bna" to "байна", "baina" to "байна", "bnu" to "байна уу", "bnuu" to "байна уу",
        "bh" to "байх", "baih" to "байх", "bhgu" to "байхгүй", "bhgui" to "байхгүй", "baihgui" to "байхгүй",
        "ym" to "юм", "yum" to "юм", "ymu" to "юмуу", "yu" to "юу", "yuu" to "юу",
        "bol" to "бол", "uu" to "уу", "yy" to "үү", "vv" to "үү",
        "sn" to "сайн", "sain" to "сайн", "snu" to "сайн уу", "sainuu" to "сайн уу",
        "ugu" to "үгүй", "ugui" to "үгүй", "ygui" to "үгүй",
        "zaa" to "за", "za" to "за", "zgr" to "зүгээр", "zugeer" to "зүгээр", "zuger" to "зүгээр",
        "tgd" to "тэгээд", "tegeed" to "тэгээд", "tgvel" to "тэгвэл", "tegvel" to "тэгвэл", "tgj" to "тэгж",
        "mdku" to "мэдэхгүй", "mdq" to "мэдэхгүй", "medku" to "мэдэхгүй", "medehgui" to "мэдэхгүй",
        "bayarlalaa" to "баярлалаа", "bayrlalaa" to "баярлалаа", "bayrllaa" to "баярлалаа", "bla" to "баярлалаа",
        "uuchlaarai" to "уучлаарай", "uuchlarai" to "уучлаарай",
        "ymar" to "ямар", "yamar" to "ямар", "yaj" to "яаж", "yaaj" to "яаж", "yagaad" to "яагаад", "ygd" to "яагаад",
        "oor" to "өөр", "ooroo" to "өөрөө", "unuudur" to "өнөөдөр", "unuudr" to "өнөөдөр", "onoodor" to "өнөөдөр",
        "margaash" to "маргааш", "mrgsh" to "маргааш", "uchigdur" to "өчигдөр", "uchigdr" to "өчигдөр",
        "hairtai" to "хайртай", "hairtaishuu" to "хайртай шүү", "shu" to "шүү", "shuu" to "шүү",
        "bi" to "би", "chi" to "чи", "ci" to "чи", "ta" to "та", "bid" to "бид", "ter" to "тэр", "ene" to "энэ",
        "hen" to "хэн", "haana" to "хаана", "hana" to "хаана", "hezee" to "хэзээ", "heden" to "хэдэн", "hed" to "хэд",
        "ochij" to "очиж", "irne" to "ирнэ", "irj" to "ирж", "ok" to "ок",
    )

    /** Transliterates every Latin word of [text]; everything else is kept. */
    fun toCyrillic(text: String): String =
        Regex("[A-Za-zÖÜöü]+").replace(text) { m -> word(m.value) }

    private fun word(w: String): String {
        val lower = w.lowercase()
        val out = words[lower] ?: rules(lower)
        // Keep a leading capital ("Sn" → "Сайн").
        return if (w[0].isUpperCase() && out.isNotEmpty()) out[0].uppercaseChar() + out.substring(1) else out
    }

    private val single = mapOf(
        'a' to "а", 'b' to "б", 'v' to "в", 'w' to "в", 'g' to "г", 'd' to "д", 'e' to "э", 'j' to "ж",
        'z' to "з", 'i' to "и", 'k' to "к", 'q' to "к", 'l' to "л", 'm' to "м", 'n' to "н", 'p' to "п",
        'r' to "р", 's' to "с", 't' to "т", 'f' to "ф", 'h' to "х", 'x' to "х", 'c' to "ц",
        'ö' to "ө", 'ü' to "ү",
    )

    private fun isVowel(c: Char) = c in "aeiouyöü"

    private fun rules(w: String): String {
        // Vowel harmony: a word with a front vowel (e, ö, ü) takes ө and ү for o and u.
        val front = w.any { it == 'e' || it == 'ö' || it == 'ü' }
        val o = if (front) "ө" else "о"
        val u = if (front) "ү" else "у"
        val sb = StringBuilder()
        var i = 0
        fun at(k: Int) = w.getOrNull(k)
        while (i < w.length) {
            val c = w[i]
            val n = at(i + 1)
            val pair = if (n != null) "$c$n" else ""
            when {
                // Negation suffix: "-gui" is "-гүй" whatever the vowels before it.
                i == w.length - 3 && w.endsWith("gui") && i > 0 -> { sb.append("гүй"); i += 3 }
                pair == "kh" -> { sb.append("х"); i += 2 }
                pair == "ch" -> { sb.append("ч"); i += 2 }
                pair == "sh" -> { sb.append("ш"); i += 2 }
                pair == "ts" -> { sb.append("ц"); i += 2 }
                pair == "zh" -> { sb.append("ж"); i += 2 }
                pair == "ya" -> { sb.append("я"); i += 2 }
                pair == "yo" -> { sb.append("ё"); i += 2 }
                pair == "yu" -> { sb.append("ю"); i += 2 }
                pair == "ye" -> { sb.append("е"); i += 2 }
                pair == "ii" -> { sb.append("ий"); i += 2 }
                pair == "ee" -> { sb.append("ээ"); i += 2 }
                pair == "aa" -> { sb.append("аа"); i += 2 }
                pair == "oo" -> { sb.append(o).append(o); i += 2 }
                pair == "uu" -> { sb.append(u).append(u); i += 2 }
                c == 'o' -> { sb.append(o); i++ }
                c == 'u' -> { sb.append(u); i++ }
                // "i" after a vowel closes a diphthong: ai → ай, ei → эй, oi → ой, ui → уй/үй.
                c == 'i' && i > 0 && isVowel(w[i - 1]) -> { sb.append("й"); i++ }
                // "y" stands for ү at the start of a word and after a consonant, for й after a vowel.
                c == 'y' -> { sb.append(if (i > 0 && isVowel(w[i - 1])) "й" else if (i == 0) "ү" else "ы"); i++ }
                else -> { sb.append(single[c] ?: c.toString()); i++ }
            }
        }
        return sb.toString()
    }
}
