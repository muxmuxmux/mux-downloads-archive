package io.most.shared

import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

internal const val CONTACT_AUTO_TARGET = "translate.contact_auto_target"

private const val RECENT_LANGUAGE_WINDOW_MS = 90L * 24 * 60 * 60 * 1000
private const val LANGUAGE_SAMPLE_LIMIT = 12

internal data class ContactLanguage(val code: String, val agreeing: Int, val sampled: Int) {
    val confidence: String get() =
        if (agreeing >= 4 && agreeing * 5 >= sampled * 4) "High confidence" else "Likely"
}

private val quoteOrBoilerplate = Regex(
    """^\s*(?:[>“"↷]|(?:[-–—]+\s*)?(?:forwarded|original message|begin forwarded message|sent from my)\b)""",
    setOf(RegexOption.IGNORE_CASE, RegexOption.MULTILINE),
)
private val richQuote = Regex(
    """data-mx-forwarded-notice|<\s*(?:mx-reply|blockquote|q)\b""",
    RegexOption.IGNORE_CASE,
)
private val linkText = Regex("""https?://|www\.""", RegexOption.IGNORE_CASE)

/** Only original text with an identified author from one of the person's direct chats. */
internal fun contactLanguageSample(entry: TimelineEntry, channels: Set<Long>, identities: Set<Long>): String? {
    val item = entry.item ?: return null
    if (entry.type != "item" || entry.group != null || item.conversationId !in channels ||
        item.senderIdentityId !in identities || item.fromMe || item.redacted || item.kind != "message" ||
        item.reply != null || item.via != null
    ) return null
    val payload = item.payload as? JsonObject ?: return null
    fun value(key: String) = (payload[key] as? JsonPrimitive)?.contentOrNull
    if (value("msgtype") != "m.text" || payload.keys.any {
            it.contains("forward", ignoreCase = true) || it.contains("undecryptable", ignoreCase = true) || it.contains("translation", ignoreCase = true) ||
                it == "com.beeper.action_message" || it == "m.relates_to"
        }
    ) return null
    if (value("formatted_body")?.let(richQuote::containsMatchIn) == true) return null
    val body = value("body")?.trim()?.takeIf { it.length <= 2_000 } ?: return null
    if (quoteOrBoilerplate.containsMatchIn(body) || richQuote.containsMatchIn(body) ||
        linkText.containsMatchIn(body) || body.count(Char::isLetter) < 24) return null
    return body
}

internal suspend fun inferContactLanguage(
    entries: List<TimelineEntry>,
    channels: Set<Long>,
    identities: Set<Long>,
    now: Long,
    identify: suspend (String) -> String?,
): ContactLanguage? {
    val samples = entries.asSequence()
        .filter { it.ts in (now - RECENT_LANGUAGE_WINDOW_MS)..now }
        .sortedByDescending { it.ts }
        .mapNotNull { contactLanguageSample(it, channels, identities) }
        .distinctBy { it.lowercase().filter(Char::isLetterOrDigit) }
        .take(LANGUAGE_SAMPLE_LIMIT)
        .toList()
    if (samples.size < 2) return null
    val votes = mutableMapOf<String, Int>()
    for (sample in samples) {
        val code = identify(sample)?.lowercase()?.takeUnless { it == "und" || it.isBlank() } ?: continue
        votes[code] = votes.getOrElse(code) { 0 } + 1
    }
    val winner = votes.maxByOrNull { it.value } ?: return null
    if (winner.value < 2 || winner.value * 3 < samples.size * 2) return null
    return ContactLanguage(winner.key, winner.value, samples.size)
}

/** The profile's two-language view of the incoming and outgoing conversation preferences. */
internal data class ContactTranslationSettings(
    val myLanguage: String?,
    val theirLanguage: String?,
    val alwaysIncoming: Boolean,
    val alwaysOutgoing: Boolean,
    val automaticTarget: String? = null,
) {
    fun effectiveLanguage(inferred: String?): String? = theirLanguage ?: automaticTarget ?: inferred

    fun preferences(defaultLanguage: String, inferred: String? = null): Map<String, String> {
        val mine = myLanguage ?: defaultLanguage
        val theirs = theirLanguage.orEmpty()
        val outgoing = effectiveLanguage(inferred)?.takeIf { alwaysOutgoing && it != mine }.orEmpty()
        return mapOf(
            TranslatePrefs.INCOMING_TO to mine,
            TranslatePrefs.SEND_FROM to mine,
            TranslatePrefs.INCOMING_FROM to theirs,
            TranslatePrefs.SEND_LAST to theirs,
            TranslatePrefs.INCOMING to if (alwaysIncoming) "1" else "",
            CONTACT_AUTO_TARGET to if (theirLanguage == null) outgoing else "",
            TranslatePrefs.SEND to outgoing,
        )
    }

    companion object {
        fun from(prefs: Map<String, String>): ContactTranslationSettings {
            val alwaysTarget = prefs[TranslatePrefs.SEND]
            val automaticTarget = alwaysTarget?.takeIf { it == prefs[CONTACT_AUTO_TARGET] }
            return ContactTranslationSettings(
                myLanguage = prefs[TranslatePrefs.INCOMING_TO] ?: prefs[TranslatePrefs.SEND_FROM],
                theirLanguage = alwaysTarget?.takeUnless { it == automaticTarget }
                    ?: prefs[TranslatePrefs.INCOMING_FROM]
                    ?: prefs[TranslatePrefs.SEND_LAST]?.takeUnless { it == prefs[CONTACT_AUTO_TARGET] },
                alwaysIncoming = prefs[TranslatePrefs.INCOMING] == "1",
                alwaysOutgoing = alwaysTarget != null,
                automaticTarget = automaticTarget,
            )
        }
    }
}
