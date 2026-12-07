package io.most.shared

// Redaction for feedback reports (login-and-health.md "Feedback"). Secrets are always masked. Phone
// numbers, email addresses and message text are masked unless the user includes personal data.

internal object FeedbackRedactor {
    const val SECRET = "<redacted>"
    const val EMAIL = "<email>"
    const val PHONE = "<phone>"
    const val TEXT = "<message text>"

    // Field names whose values are secrets, in JSON ("key":"v"), key=value and "key: value" forms.
    private const val SECRET_KEYS =
        "(?:[A-Za-z0-9_-]*(?:passw(?:or)?d|passwd|secret|token|api[_-]?key|apikey|cookie|session[_-]?(?:id|key)?" +
            "|private[_-]?key|credential|signature|pickle|recovery[_-]?code|code[_-]?verifier|otp|pin[_-]?code)" +
            "[A-Za-z0-9_-]*|auth|sid|ssid|csrf|xsrf|jwt|bearer)"

    private val jsonSecret = Regex("(\"$SECRET_KEYS\"\\s*:\\s*)(\"(?:\\\\.|[^\"\\\\])*\"|-?\\d+)", RegexOption.IGNORE_CASE)
    private val headerSecret = Regex(
        "\\b((?:proxy-)?authorization|set-cookie|cookie|x-[a-z0-9-]*(?:token|key|auth)[a-z0-9-]*)(\\s*[:=]\\s*)([^\\r\\n\"]+)",
        RegexOption.IGNORE_CASE,
    )
    private val kvSecret = Regex(
        "(?<![A-Za-z0-9_-])($SECRET_KEYS)(\\s*[=:]\\s*)(\\\\?\"(?:[^\"\\\\]|\\\\[^\"])*\\\\?\"|'[^']*'|[^\\s&,;\"'}<>)\\\\]+)",
        RegexOption.IGNORE_CASE,
    )
    private val bearer = Regex("\\b(Bearer|Basic|Token)\\s+[A-Za-z0-9._~+/=-]{8,}", RegexOption.IGNORE_CASE)
    private val jwt = Regex("\\beyJ[A-Za-z0-9_-]{5,}\\.[A-Za-z0-9_-]{5,}\\.[A-Za-z0-9_-]{5,}")
    private val urlUserInfo = Regex("(://)[^/\\s:@]+:[^/\\s@]+@")
    // Long opaque strings that mix letters and digits, such as API keys or session blobs.
    private val opaque = Regex(
        "(?<![A-Za-z0-9+/_=-])(?!/)(?=[A-Za-z0-9+/_=-]*[0-9])(?=[A-Za-z0-9+/_=-]*[A-Za-z])[A-Za-z0-9+/_=-]{40,}",
    )

    private val email = Regex("[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\\.[A-Za-z0-9-]+)*\\.[A-Za-z]{2,}|[A-Za-z0-9._%+-]+@s\\.whatsapp\\.net")
    private val phoneIntl = Regex("(?<![\\w+])\\+\\d(?:[\\s().-]?\\d){6,14}(?!\\d)")
    private val phoneNanp = Regex("(?<![\\w+])\\(?\\d{3}\\)?[\\s.-]\\d{3}[\\s.-]\\d{4}(?!\\d)")
    // Numbers embedded in network identifiers, such as a WhatsApp or SMS ghost's user ID.
    private val idDigits = Regex("(?<=[_@])\\+?\\d{8,15}(?!\\d)")
    private val telUri = Regex("\\b(tel|sms|smsto):[+\\d][\\d().\\s-]{4,}", RegexOption.IGNORE_CASE)

    // JSON fields that carry message or email text. zerolog's own "message" is the log text, not a body.
    private const val TEXT_KEYS = "(?:body|formatted_body|text|content|caption|snippet|preview|subject|html|plain|draft|quote|reply_text)"
    private val jsonText = Regex("(\"$TEXT_KEYS\"\\s*:\\s*)\"(?:\\\\.|[^\"\\\\])*\"", RegexOption.IGNORE_CASE)

    // JSON fields that name a person or identify an account, chat or contact. Bridge IDs often
    // embed a phone number (a WhatsApp ghost's ID is the number itself).
    private const val NAME_KEYS = "(?:[a-z_]*(?:name|nick|nickname|displayname|username|handle))"
    private const val ID_KEYS = "(?:[a-z_]*_(?:id|ids|mxid|jid|receiver|pointer|key)|jid|mxid|sender|recipient|recipients" +
        "|room|room_id|user|chat|phone|number|address|addresses|to|from|cc|bcc|participant|participants|login|account)"
    private val jsonName = Regex("(\"$NAME_KEYS\"\\s*:\\s*)\"(?:\\\\.|[^\"\\\\])*\"", RegexOption.IGNORE_CASE)
    private val jsonId = Regex("(\"$ID_KEYS\"\\s*:\\s*)(\"(?:\\\\.|[^\"\\\\])*\"|\\d+|\\[[^\\]]*\\])", RegexOption.IGNORE_CASE)
    const val NAME = "<name>"
    const val ID = "<id>"

    /** Masks secrets always, and phone numbers, emails, names, identifiers and message text unless [includePersonal]. */
    fun redact(text: String, includePersonal: Boolean = false): String {
        var s = text
        s = jsonSecret.replace(s) { it.groupValues[1] + "\"" + SECRET + "\"" }
        s = headerSecret.replace(s) { it.groupValues[1] + it.groupValues[2] + SECRET }
        s = bearer.replace(s) { it.groupValues[1] + " " + SECRET }
        s = jwt.replace(s, SECRET)
        s = urlUserInfo.replace(s) { it.groupValues[1] + SECRET + "@" }
        s = kvSecret.replace(s) { it.groupValues[1] + it.groupValues[2] + SECRET }
        s = opaque.replace(s, SECRET)
        if (!includePersonal) {
            s = jsonText.replace(s) { it.groupValues[1] + "\"" + TEXT + "\"" }
            s = jsonName.replace(s) { it.groupValues[1] + "\"" + NAME + "\"" }
            s = jsonId.replace(s) { it.groupValues[1] + "\"" + ID + "\"" }
            s = email.replace(s, EMAIL)
            s = telUri.replace(s) { it.groupValues[1] + ":" + PHONE }
            s = phoneIntl.replace(s, PHONE)
            s = phoneNanp.replace(s, PHONE)
            s = idDigits.replace(s, PHONE)
        }
        return s
    }
}
