package io.most.shared

import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Connect (views.md "Connect"): the QR codes the user shows, built from their accounts or a
// contact's identities, and the parsing of any code the camera reads. Pure Kotlin, unit-tested.

/** One logged-in account's own identifiers (connect.self). */
@Serializable
data class SelfAccount(
    val network: String,
    val accountId: String = "",
    val accountName: String = "",
    val nativeId: String = "",
    val phone: String = "",
    val email: String = "",
    val username: String = "",
    val name: String = "",
    /** The network's own link to the account, such as Signal's username link, or "". */
    val link: String = "",
)

/** What the user's own codes are built from (connect.self). */
@Serializable
data class SelfCodes(
    val name: String = "",
    val personId: Long = 0,
    /** The self person's picture, the chosen photo when there is one. */
    val avatar: String = "",
    val phones: List<String> = emptyList(),
    val emails: List<String> = emptyList(),
    val accounts: List<SelfAccount> = emptyList(),
    val bitchatVerify: String = "",
)

/** What the core read from a scanned Bitchat code. */
@Serializable
data class BitchatScan(val valid: Boolean = false, val fingerprint: String = "", val peerId: String = "", val nickname: String = "")

/** The persons a scanned code matches (connect.match). */
@Serializable
data class ConnectMatch(val persons: List<PersonSummary> = emptyList(), val bitchat: BitchatScan? = null)

suspend fun Api.connectSelf(): SelfCodes = client.request("connect.self")

/** Looks the scanned code up on the device only. */
suspend fun Api.connectMatch(s: Scanned): ConnectMatch = client.request("connect.match", buildJsonObject {
    put("phones", JsonArray(s.phones.map { JsonPrimitive(it) }))
    put("emails", JsonArray(s.emails.map { JsonPrimitive(it) }))
    if (s.network.isNotBlank() && (s.nativeId.isNotBlank() || s.username.isNotBlank())) {
        put("refs", JsonArray(listOf(buildJsonObject {
            put("network", s.network); put("native_id", s.nativeId); put("username", s.username)
        })))
    }
    // Profile links match by their canonical keys (people.md "Connect codes").
    put("urls", JsonArray((s.urls + listOfNotNull(s.link)).distinct().map { JsonPrimitive(it) }))
    if (s.kind == ScanKind.Bitchat) put("bitchat", s.raw)
})

/**
 * Records the identity a scanned code names and returns its person (views.md "Connect", "Open
 * profile"). Call only after the user tapped it: a phone number or username is one lookup.
 */
suspend fun Api.connectOpen(t: MessageTarget): Long {
    val res: Map<String, Long> = client.request("connect.open", buildJsonObject {
        put("network", t.network); put("account_id", t.accountId); put("native_id", t.nativeId); put("identifier", t.identifier)
    })
    return res["person_id"] ?: 0L
}

/** Saves the scanned code as a card on the device, linked to [personId] when not 0. No network call. */
suspend fun Api.connectSave(s: Scanned, personId: Long): Long {
    val res: Map<String, Long> = client.request("connect.save", buildJsonObject {
        put("name", s.name)
        put("phones", JsonArray(s.phones.map { JsonPrimitive(it) }))
        put("emails", JsonArray(s.emails.map { JsonPrimitive(it) }))
        put("urls", JsonArray(s.urls.map { JsonPrimitive(it) }))
        put("network", s.network); put("native_id", s.nativeId); put("username", s.username)
        put("person_id", personId)
    })
    return res["person_id"] ?: 0L
}

/** Starts the 1:1 a scanned code names. Call only after the user tapped "Message on <network>". */
suspend fun Api.connectMessage(t: MessageTarget): Conversation = client.request("connect.message", buildJsonObject {
    put("network", t.network); put("account_id", t.accountId); put("native_id", t.nativeId); put("identifier", t.identifier)
})

/**
 * One code the screen can show: [network] picks the chip glyph, [content] is what the QR encodes.
 * A chip whose code can't be built yet has no [content] and a [note] saying why; its card shows the
 * note instead of a code, with no Share or Copy.
 */
data class QrCode(val key: String, val network: String, val label: String, val handle: String, val content: String, val note: String = "")

private fun digitsOf(s: String) = s.filter { it.isDigit() }

/** "+15145550100" from any written number with a country code, or "" when it has none. */
fun e164(phone: String): String {
    val t = phone.trim().removePrefix("tel:").trim()
    val d = digitsOf(t)
    return when {
        d.length < 7 || d.length > 15 -> ""
        t.startsWith("+") -> "+$d"
        t.startsWith("00") -> "+" + d.removePrefix("00")
        else -> ""
    }
}

fun whatsappLink(phone: String) = "https://wa.me/" + digitsOf(phone)
fun telegramLink(username: String) = "https://t.me/" + username.removePrefix("@")
fun telegramPhoneLink(phone: String) = "https://t.me/+" + digitsOf(phone)
fun signalLink(phone: String) = "https://signal.me/#p/+" + digitsOf(phone)
/**
 * A Messenger chat link (views.md "Connect"). Messenger claims messenger.com/t/ as an app link on
 * iPhone and Android; m.me has no association file on Apple's CDN, so an iPhone opens it in Safari,
 * which offers the App Store. A facebook.com profile link opens the profile, not a chat.
 */
fun messengerLink(idOrUsername: String) = "https://www.messenger.com/t/$idOrUsername"
/** The form LinkedIn's own QR code holds: the public profile slug, never a member URN. */
fun linkedinLink(slug: String) = "https://www.linkedin.com/in/$slug?fromQR=1"
fun instagramLink(username: String) = "https://www.instagram.com/" + username.removePrefix("@")
fun xLink(username: String) = "https://x.com/" + username.removePrefix("@")
/** X's documented link to an account by its numeric ID. */
fun xIdLink(id: String) = "https://x.com/intent/user?user_id=$id"
fun discordLink(id: String) = "https://discord.com/users/$id"
/** An XMPP address as an RFC 5122 URI, which XMPP apps open as a chat. */
fun xmppLink(jid: String) = "xmpp:" + jid.trim().removePrefix("xmpp:")
/** A Matrix user's matrix.to link, which Matrix clients open as the user (matrix.md "Connect"). */
fun matrixLink(mxid: String) = "https://matrix.to/#/" + mxid.trim()

/** A full Matrix ID ("@alice:example.org") from a Matrix ID or username with or without its "@", or "". */
fun matrixId(v: String): String {
    val t = v.trim().let { if (it.startsWith("@")) it else "@$it" }
    val local = t.drop(1).substringBefore(':')
    val server = t.substringAfter(':', "")
    return if (local.isNotEmpty() && server.isNotEmpty() && ' ' !in t && '/' !in t) t else ""
}

fun redditLink(username: String) = "https://www.reddit.com/user/" + username.removePrefix("u/")
fun githubLink(login: String) = "https://github.com/$login"
fun mailtoLink(email: String) = "mailto:$email"
fun telLink(phone: String) = "tel:" + (e164(phone).ifBlank { phone.trim() })

/** Collects codes in order, one per content. */
private class CodeList {
    val codes = mutableListOf<QrCode>()
    fun add(key: String, network: String, handle: String, content: String) {
        if (content.isBlank() || codes.any { it.content == content }) return
        codes += QrCode(key, network, networkLabelOf(network), handle, content)
    }
    /** A chip without a code, listed so the network is never left out silently. */
    fun addNote(key: String, network: String, note: String) {
        if (codes.any { it.key == key }) return
        codes += QrCode(key, network, networkLabelOf(network), "", "", note)
    }
}

/** What a Google Chat chip says while the connector hasn't learned the account's address. */
const val GoogleChatNoAddress = "Your Google Chat address shows here once Google Chat has connected."

/** A Google Chat code: the bare address (Google Chat has no link to a person), or "". */
fun googleChatCode(email: String): String = email.trim().removePrefix("mailto:").lowercase().takeIf { emailRegex.matches(it) }.orEmpty()

private fun networkLabelOf(network: String) = when (network) {
    "phone" -> "Phone"
    "email" -> "Email"
    "instagram" -> "Instagram"
    "x" -> "X"
    else -> networkLabel(network)
}

/**
 * The code one network's identity gives, from its phone, username, network ID or (Google Chat)
 * email, or null. It is a profile link everywhere but Google Chat, whose code is the bare address.
 */
fun profileLink(network: String, phone: String, username: String, nativeId: String, email: String = ""): String? {
    val user = username.trim().removePrefix("@")
    val ph = e164(phone)
    val id = nativeId.trim()
    return when (network) {
        "whatsapp" -> ph.ifBlank { if (id.isNotEmpty() && id.all { it.isDigit() }) "+$id" else "" }.takeIf { it.isNotBlank() }?.let { whatsappLink(it) }
        "telegram" -> when {
            user.isNotEmpty() -> telegramLink(user)
            ph.isNotEmpty() -> telegramPhoneLink(ph)
            else -> null
        }
        "signal" -> ph.takeIf { it.isNotEmpty() }?.let { signalLink(it) }
        "messenger" -> when {
            // The numeric ID is the canonical thread path; a username is the fallback.
            id.isNotEmpty() && id.all { c -> c.isDigit() } -> messengerLink(id)
            user.isNotEmpty() -> messengerLink(user)
            else -> null
        }
        // Only the public slug makes a working link; a member URN ("ACoA…") or numeric ID does not.
        "linkedin" -> user.takeIf { it.isNotEmpty() && !it.startsWith("ACoA") && !it.startsWith("urn:") }?.let { linkedinLink(it) }
        "instagram", "igexport" -> user.takeIf { it.isNotEmpty() }?.let { instagramLink(it) }
        "x", "twitter" -> when {
            user.isNotEmpty() -> xLink(user)
            id.isNotEmpty() && id.all { it.isDigit() } -> xIdLink(id)
            else -> null
        }
        "discord" -> id.takeIf { it.isNotEmpty() && it.all { c -> c.isDigit() } }?.let { discordLink(it) }
        "reddit" -> user.takeIf { it.isNotEmpty() }?.let { redditLink(it) }
        "github" -> (user.ifBlank { id }).takeIf { it.isNotEmpty() }?.let { githubLink(it) }
        // A bare JID; a group's anonymous occupant ("occ:…") has no address of its own.
        "xmpp" -> (user.ifBlank { id }).takeIf { it.contains('@') && !it.startsWith("occ:") }?.let { xmppLink(it) }
        // The login and ghost IDs are the full Matrix ID; a username may have lost its "@".
        "matrix" -> matrixId(id).ifBlank { matrixId(user) }.takeIf { it.isNotEmpty() }?.let { matrixLink(it) }
        // Google documents no link that opens a chat by email, and a DM link names a space that may
        // not exist yet; the address itself is what the other person types into New chat.
        "googlechat" -> googleChatCode(email).ifBlank { null }
        else -> null // Slack has no profile link outside a workspace; email and phone get their own chips.
    }
}

private fun handleOf(network: String, phone: String, username: String, nativeId: String, fallback: String, email: String = ""): String {
    val user = username.trim().removePrefix("@")
    if (network == "googlechat") googleChatCode(email).takeIf { it.isNotEmpty() }?.let { return it }
    if (network == "matrix") matrixId(nativeId).ifBlank { matrixId(user) }.takeIf { it.isNotEmpty() }?.let { return it }
    return when {
        user.isNotEmpty() && network != "github" && network != "reddit" && network != "xmpp" -> "@$user"
        user.isNotEmpty() -> user
        e164(phone).isNotEmpty() -> e164(phone)
        fallback.isNotBlank() -> fallback
        else -> nativeId
    }
}

/** The user's own codes (views.md "Connect"): one per network, phone and email. */
fun selfQrCodes(s: SelfCodes): List<QrCode> {
    val l = CodeList()
    for (a in s.accounts) {
        // The network's own link first: Signal's username link works without phone-number discovery.
        val link = a.link.takeIf { it.startsWith("https://") } ?: profileLink(a.network, a.phone, a.username, a.nativeId, a.email)
        if (link == null) {
            // Google Chat's code is the account's address, which the connector learns after login.
            if (a.network == "googlechat") l.addNote("${a.network}:${a.accountId}", a.network, GoogleChatNoAddress)
            continue
        }
        l.add("${a.network}:${a.accountId}", a.network, handleOf(a.network, a.phone, a.username, a.nativeId, a.accountName, a.email), link)
    }
    if (s.bitchatVerify.isNotBlank()) l.add("bitchat", "bitchat", "Verify on Bitchat", s.bitchatVerify)
    val phones = (s.phones + s.accounts.map { it.phone }).map { e164(it) }.filter { it.isNotBlank() }.distinct()
    val emails = (s.emails + s.accounts.map { it.email }).map { it.trim().lowercase() }.filter { it.contains('@') }.distinct()
    phones.forEach { l.add("phone:$it", "phone", it, telLink(it)) }
    emails.forEach { l.add("email:$it", "email", it, mailtoLink(it)) }
    return l.codes
}

/** A contact's codes (share mode), built the same way from their identities. */
fun personQrCodes(p: PersonDetail): List<QrCode> {
    val l = CodeList()
    for (ii in p.identities.sortedBy { it.network }) {
        val phone = ii.phones.firstOrNull().orEmpty()
        val email = ii.emails.firstOrNull().orEmpty()
        val link = profileLink(ii.network, phone, ii.username, ii.nativeId, email) ?: continue
        l.add("${ii.network}:${ii.id}", ii.network, handleOf(ii.network, phone, ii.username, ii.nativeId, ii.displayName, email), link)
    }
    val phones = p.identities.flatMap { it.phones }.map { e164(it) }.filter { it.isNotBlank() }.distinct()
    val emails = p.identities.flatMap { it.emails }.map { it.trim().lowercase() }.filter { it.contains('@') }.distinct()
    phones.forEach { l.add("phone:$it", "phone", it, telLink(it)) }
    emails.forEach { l.add("email:$it", "email", it, mailtoLink(it)) }
    return l.codes
}

/**
 * The one line under a code that works only when the other person can do something about it
 * (views.md "Connect"), or null. Profile links carry none. [own] words it for the user's own code.
 */
fun codeCaption(code: QrCode, own: Boolean): String? {
    val c = code.content
    return when {
        c.startsWith("https://t.me/+") -> if (own) "Works if they can find you by phone number" else "Works if they can be found by phone number"
        c.startsWith("https://signal.me/#p/") -> if (own) "Works if your number is findable on Signal" else "Works if their number is findable on Signal"
        code.network == "bitchat" -> "Scan with Bitchat to verify"
        code.network == "googlechat" && c.isNotEmpty() -> if (own) "Start a chat with me in Google Chat" else "Start a chat with them in Google Chat"
        else -> null
    }
}

/** The text shared with a code (views.md "Connect"): a short line and the link, tappable without scanning. */
fun shareText(code: QrCode, ownerName: String, own: Boolean): String {
    val who = ownerName.trim()
    return when (code.network) {
        "phone" -> if (own) "My phone number: ${code.handle}" else if (who.isBlank()) "Phone number: ${code.handle}" else "$who's phone number: ${code.handle}"
        "email" -> if (own) "My email: ${code.handle}" else if (who.isBlank()) "Email: ${code.handle}" else "$who's email: ${code.handle}"
        "bitchat" -> if (own) "Verify me on Bitchat: ${code.content}" else "Verify on Bitchat: ${code.content}"
        "googlechat" -> if (own) "Start a chat with me in Google Chat: ${code.content}"
            else if (who.isBlank()) "Google Chat: ${code.content}" else "Start a chat with $who in Google Chat: ${code.content}"
        else -> if (own) "Add me on ${code.label}: ${code.content}"
            else if (who.isBlank()) "${code.label}: ${code.content}" else "$who on ${code.label}: ${code.content}"
    }
}

/** What Copy link copies: the link, or the bare number or address of a phone or email code. */
fun copyValue(code: QrCode): String = when (code.network) {
    "phone", "email" -> code.handle
    else -> code.content
}

/** The Copy button's label for a code. */
fun copyLabel(code: QrCode): String = when (code.network) {
    "phone" -> "Copy number"
    "email", "googlechat" -> "Copy address"
    "bitchat" -> "Copy code"
    else -> "Copy link"
}

/** The Share button's label: "Share" on the user's own code, "Share Nadja's WhatsApp" on a contact's. */
fun shareLabel(code: QrCode, ownerName: String, own: Boolean): String {
    if (own) return "Share"
    val first = ownerName.trim().split(Regex("\\s+")).firstOrNull().orEmpty()
    return if (first.isBlank()) "Share ${code.label}" else "Share $first's ${code.label}"
}

/** What a scanned code is. */
enum class ScanKind { Profile, Contact, Invite, Bitchat, Link, Text }

/**
 * A scanned code, parsed (views.md "Connect"): [network] is a chat network, "phone", "email" or "",
 * with the phones (E.164 when they have a country code), emails, username or network ID it names.
 */
data class Scanned(
    val raw: String,
    val kind: ScanKind,
    val network: String = "",
    val name: String = "",
    val username: String = "",
    val nativeId: String = "",
    val phones: List<String> = emptyList(),
    val emails: List<String> = emptyList(),
    val urls: List<String> = emptyList(),
    /** A link the user can open, or null. */
    val link: String? = null,
) {
    /** The name or handle the card shows. */
    val title: String get() = when {
        name.isNotBlank() -> name
        username.isNotBlank() -> if (network == "github" || network == "reddit" || network == "linkedin" || network == "xmpp") username else "@$username"
        phones.isNotEmpty() -> phones.first()
        emails.isNotEmpty() -> emails.first()
        nativeId.isNotBlank() -> nativeId
        kind == ScanKind.Invite -> "Invite"
        else -> link ?: raw.take(80)
    }

    /** The network or kind the card names. */
    val networkName: String get() = when {
        kind == ScanKind.Contact -> "Contact card"
        kind == ScanKind.Invite -> "${networkLabelOf(network)} invite"
        network.isNotBlank() -> networkLabelOf(network)
        kind == ScanKind.Link -> "Link"
        else -> "Text"
    }

    /** Whether there is anything to save as a contact. */
    val savable: Boolean get() = kind != ScanKind.Invite && kind != ScanKind.Link && kind != ScanKind.Text &&
        (phones.isNotEmpty() || emails.isNotEmpty() || username.isNotBlank() || nativeId.isNotBlank() || urls.isNotEmpty())
}

/** Decodes %xx escapes (and + as a space in queries). */
internal fun urlDecode(s: String, plusIsSpace: Boolean = false): String {
    val bytes = mutableListOf<Byte>()
    var i = 0
    while (i < s.length) {
        val c = s[i]
        if (c == '%' && i + 2 <= s.lastIndex) {
            val h = s.substring(i + 1, i + 3).toIntOrNull(16)
            if (h != null) { bytes += h.toByte(); i += 3; continue }
        }
        if (c == '+' && plusIsSpace) bytes += ' '.code.toByte() else c.toString().encodeToByteArray().forEach { bytes += it }
        i++
    }
    return bytes.toByteArray().decodeToString()
}

private fun queryOf(q: String): Map<String, String> = q.split('&').filter { it.isNotBlank() }.associate {
    val k = it.substringBefore('=')
    urlDecode(k, true) to urlDecode(it.substringAfter('=', ""), true)
}

private val telegramReserved = setOf("joinchat", "addstickers", "addemoji", "share", "proxy", "socks", "c", "s", "iv", "login", "setlanguage", "addtheme", "bg", "invoice", "boost", "contact")
private val instagramReserved = setOf("p", "reel", "reels", "explore", "stories", "tv", "accounts", "direct", "about", "legal", "developer")
private val xReserved = setOf("i", "home", "intent", "share", "search", "hashtag", "explore", "settings", "messages", "notifications", "login", "signup", "tos", "privacy")
private val githubReserved = setOf("orgs", "settings", "notifications", "explore", "topics", "marketplace", "sponsors", "login", "join", "features", "pricing", "about", "search", "new", "issues", "pulls", "codespaces", "apps")
private val facebookReserved = setOf("groups", "events", "pages", "watch", "marketplace", "gaming", "login", "share", "sharer", "dialog", "help", "policies", "photo", "photo.php", "story.php", "permalink.php", "hashtag", "reel", "stories")

private fun profile(raw: String, network: String, username: String = "", nativeId: String = "", phone: String = "", link: String? = null): Scanned {
    val phones = listOfNotNull(e164(phone).ifBlank { null })
    val profileUrl = link?.takeIf { it.startsWith("http") }
    return Scanned(raw, ScanKind.Profile, network, username = username, nativeId = nativeId, phones = phones,
        urls = listOfNotNull(profileUrl), link = link)
}

/** Parses an http(s) URL, or null when it is not one. */
private fun parseWebLink(raw: String): Scanned? {
    val t = raw.trim()
    val withScheme = when {
        t.startsWith("https://", true) || t.startsWith("http://", true) -> t
        Regex("^(www\\.)?(wa\\.me|t\\.me|telegram\\.me|signal\\.me|discord\\.gg|m\\.me|matrix\\.to)/", RegexOption.IGNORE_CASE).containsMatchIn(t) -> "https://$t"
        else -> return null
    }
    val afterScheme = withScheme.substringAfter("://")
    val authority = afterScheme.substringBefore('/').substringBefore('?').substringBefore('#')
    val host = authority.substringAfterLast('@').substringBefore(':').lowercase()
        .removePrefix("www.").removePrefix("mobile.").let { if (it == "m.me") it else it.removePrefix("m.") }
    if (host.isBlank() || host.contains(' ')) return null
    val rest = afterScheme.removePrefix(authority)
    val fragment = rest.substringAfter('#', "")
    val query = queryOf(rest.substringBefore('#').substringAfter('?', ""))
    val segs = rest.substringBefore('#').substringBefore('?').split('/').filter { it.isNotBlank() }.map { urlDecode(it) }
    val first = segs.firstOrNull().orEmpty()
    val link = withScheme
    fun link(kind: ScanKind = ScanKind.Link, network: String = "") = Scanned(raw, kind, network, link = link)
    return when (host) {
        "wa.me" -> if (first.isNotEmpty() && first.all { it.isDigit() }) profile(raw, "whatsapp", phone = "+$first", link = link)
            else link(network = "whatsapp")
        "api.whatsapp.com", "whatsapp.com", "web.whatsapp.com" -> query["phone"]?.let { digitsOf(it) }?.takeIf { it.length >= 7 }
            ?.let { profile(raw, "whatsapp", phone = "+$it", link = link) } ?: link(network = "whatsapp")
        "t.me", "telegram.me", "telegram.dog" -> when {
            first.startsWith("+") && first.drop(1).all { it.isDigit() } && first.length > 7 -> profile(raw, "telegram", phone = first, link = link)
            first.startsWith("+") || first == "joinchat" -> link(ScanKind.Invite, "telegram")
            first.isNotEmpty() && first.lowercase() !in telegramReserved && segs.size == 1 -> profile(raw, "telegram", username = first, link = link)
            else -> link(network = "telegram")
        }
        "signal.me" -> when {
            fragment.startsWith("p/") -> profile(raw, "signal", phone = fragment.removePrefix("p/"), link = link)
            fragment.startsWith("eu/") -> Scanned(raw, ScanKind.Profile, "signal", name = "Signal username", urls = listOf(link), link = link)
            else -> link(network = "signal")
        }
        "linkedin.com" -> if (first == "in" && segs.size >= 2) {
            val slug = segs[1]
            if (slug.startsWith("ACoA")) profile(raw, "linkedin", nativeId = slug, link = link) else profile(raw, "linkedin", username = slug, link = link)
        } else link(network = "linkedin")
        "instagram.com" -> if (segs.size == 1 && first.lowercase() !in instagramReserved) profile(raw, "instagram", username = first, link = link)
            else link(network = "instagram")
        "x.com", "twitter.com" -> when {
            first == "i" && segs.getOrNull(1) == "user" && segs.size >= 3 -> profile(raw, "x", nativeId = segs[2], link = link)
            first == "intent" && segs.getOrNull(1) == "user" && !query["user_id"].isNullOrBlank() -> profile(raw, "x", nativeId = query["user_id"]!!, link = link)
            first == "intent" && segs.getOrNull(1) == "user" && !query["screen_name"].isNullOrBlank() -> profile(raw, "x", username = query["screen_name"]!!, link = link)
            segs.size == 1 && first.lowercase() !in xReserved -> profile(raw, "x", username = first.removePrefix("@"), link = link)
            else -> link(network = "x")
        }
        "discord.com", "discordapp.com" -> when {
            first == "users" && segs.size >= 2 && segs[1].all { it.isDigit() } -> profile(raw, "discord", nativeId = segs[1], link = link)
            first == "invite" && segs.size >= 2 -> link(ScanKind.Invite, "discord")
            else -> link(network = "discord")
        }
        "discord.gg" -> if (first.isNotEmpty()) link(ScanKind.Invite, "discord") else link(network = "discord")
        "facebook.com", "fb.com", "fb.me" -> when {
            first == "profile.php" && !query["id"].isNullOrBlank() -> profile(raw, "messenger", nativeId = query["id"]!!, link = link)
            segs.size == 1 && first.lowercase() !in facebookReserved -> profile(raw, "messenger", username = first, link = link)
            else -> link(network = "messenger")
        }
        "messenger.com" -> if (first == "t" && segs.size >= 2) profileByIdOrName(raw, "messenger", segs[1], link) else link(network = "messenger")
        "m.me" -> if (segs.size == 1) profileByIdOrName(raw, "messenger", first, link) else link(network = "messenger")
        "github.com" -> if (segs.size == 1 && first.lowercase() !in githubReserved) profile(raw, "github", username = first, link = link)
            else link(network = "github")
        "matrix.to" -> matrixTo(raw, urlDecode(fragment.removePrefix("/").substringBefore('?')), link)
        "reddit.com", "old.reddit.com", "new.reddit.com" -> if ((first == "user" || first == "u") && segs.size >= 2) profile(raw, "reddit", username = segs[1], link = link)
            else link(network = "reddit")
        else -> link()
    }
}

/** A matrix.to target: a user ("@alice:example.org") is a profile, a room or alias ("#…", "!…") an invite. */
private fun matrixTo(raw: String, target: String, link: String): Scanned = when {
    target.startsWith("@") && matrixId(target).isNotEmpty() -> profile(raw, "matrix", nativeId = matrixId(target), link = link)
    target.startsWith("#") || target.startsWith("!") -> Scanned(raw, ScanKind.Invite, "matrix", link = link)
    else -> Scanned(raw, ScanKind.Link, "matrix", link = link)
}

private fun profileByIdOrName(raw: String, network: String, v: String, link: String) =
    if (v.all { it.isDigit() }) profile(raw, network, nativeId = v, link = link) else profile(raw, network, username = v, link = link)

/** Unescapes a vCard value. */
private fun vUnescape(s: String) = buildString {
    var i = 0
    while (i < s.length) {
        val c = s[i]
        if (c == '\\' && i + 1 < s.length) {
            val n = s[i + 1]
            append(if (n == 'n' || n == 'N') '\n' else n)
            i += 2
        } else { append(c); i++ }
    }
}

/** Splits on [sep] not preceded by a backslash. */
private fun splitUnescaped(s: String, sep: Char): List<String> {
    val out = mutableListOf<String>()
    val cur = StringBuilder()
    var i = 0
    while (i < s.length) {
        val c = s[i]
        if (c == '\\' && i + 1 < s.length) { cur.append(c).append(s[i + 1]); i += 2; continue }
        if (c == sep) { out += cur.toString(); cur.clear() } else cur.append(c)
        i++
    }
    out += cur.toString()
    return out
}

private fun phoneValue(v: String) = v.trim().removePrefix("tel:").let { e164(it).ifBlank { it.trim() } }

/** Parses a vCard (2.1, 3.0 or 4.0). */
fun parseVCard(raw: String): Scanned {
    // Unfold: a line starting with a space or tab continues the previous one.
    val lines = mutableListOf<String>()
    for (l in raw.replace("\r\n", "\n").replace('\r', '\n').split('\n')) {
        if ((l.startsWith(" ") || l.startsWith("\t")) && lines.isNotEmpty()) lines[lines.lastIndex] = lines.last() + l.substring(1)
        else if (l.isNotBlank()) lines += l
    }
    var fn = ""
    var n = ""
    val phones = mutableListOf<String>()
    val emails = mutableListOf<String>()
    val urls = mutableListOf<String>()
    for (l in lines) {
        val colon = l.indexOf(':')
        if (colon < 0) continue
        val prop = l.substring(0, colon).substringBefore(';').substringAfter('.').uppercase()
        val value = l.substring(colon + 1)
        when (prop) {
            "FN" -> fn = vUnescape(value).trim()
            "N" -> {
                val parts = splitUnescaped(value, ';').map { vUnescape(it).trim() }
                n = listOfNotNull(parts.getOrNull(3), parts.getOrNull(1), parts.getOrNull(2), parts.getOrNull(0), parts.getOrNull(4))
                    .filter { it.isNotBlank() }.joinToString(" ")
            }
            "TEL" -> phoneValue(vUnescape(value)).takeIf { it.isNotBlank() }?.let { if (it !in phones) phones += it }
            "EMAIL" -> vUnescape(value).trim().removePrefix("mailto:").lowercase().takeIf { it.contains('@') }?.let { if (it !in emails) emails += it }
            "URL", "X-SOCIALPROFILE" -> vUnescape(value).trim().takeIf { it.isNotBlank() }?.let { if (it !in urls) urls += it }
        }
    }
    return Scanned(raw, ScanKind.Contact, name = fn.ifBlank { n }, phones = phones, emails = emails, urls = urls)
}

/** Parses a MECARD ("MECARD:N:Bell,Nadja;TEL:+1…;EMAIL:…;;"). */
fun parseMeCard(raw: String): Scanned {
    val body = raw.trim().substringAfter(':')
    var name = ""
    var nick = ""
    val phones = mutableListOf<String>()
    val emails = mutableListOf<String>()
    val urls = mutableListOf<String>()
    for (f in splitUnescaped(body, ';')) {
        val key = f.substringBefore(':').uppercase()
        val value = vUnescape(f.substringAfter(':', "")).trim()
        if (value.isBlank()) continue
        when (key) {
            "N" -> name = value.split(',').map { it.trim() }.let { p -> if (p.size >= 2) "${p[1]} ${p[0]}" else p[0] }.trim()
            "NICKNAME" -> nick = value
            "TEL", "TEL-AV" -> phoneValue(value).let { if (it.isNotBlank() && it !in phones) phones += it }
            "EMAIL" -> value.lowercase().takeIf { it.contains('@') }?.let { if (it !in emails) emails += it }
            "URL" -> if (value !in urls) urls += value
        }
    }
    return Scanned(raw, ScanKind.Contact, name = name.ifBlank { nick }, phones = phones, emails = emails, urls = urls)
}

private val emailRegex = Regex("^[^@\\s:/]+@[^@\\s/]+\\.[^@\\s/]+$")

/** Parses any scanned code (views.md "Connect"). */
fun parseScan(raw: String): Scanned {
    val t = raw.trim()
    val lower = t.lowercase()
    return when {
        lower.startsWith("begin:vcard") -> parseVCard(t)
        lower.startsWith("mecard:") -> parseMeCard(t)
        lower.startsWith("bitchat://verify") -> {
            val nick = queryOf(t.substringAfter('?', "")).get("nick").orEmpty()
            Scanned(t, ScanKind.Bitchat, "bitchat", name = nick)
        }
        lower.startsWith("tg://") -> {
            val q = queryOf(t.substringAfter('?', ""))
            when {
                !q["domain"].isNullOrBlank() -> profile(t, "telegram", username = q["domain"]!!, link = t)
                !q["phone"].isNullOrBlank() -> profile(t, "telegram", phone = "+" + digitsOf(q["phone"]!!), link = t)
                else -> Scanned(t, ScanKind.Link, "telegram", link = t)
            }
        }
        // The Matrix URI scheme (Matrix spec "Matrix URI scheme"): matrix:u/<user>, matrix:r/<alias>, matrix:roomid/<id>.
        lower.startsWith("matrix:") -> {
            val path = urlDecode(t.substring(7).substringBefore('?').substringBefore('#'))
            val user = if (path.startsWith("u/")) matrixId(path.removePrefix("u/")) else ""
            when {
                user.isNotEmpty() -> profile(t, "matrix", nativeId = user, link = t)
                path.startsWith("r/") || path.startsWith("roomid/") -> Scanned(t, ScanKind.Invite, "matrix", link = t)
                else -> Scanned(t, ScanKind.Text)
            }
        }
        // An XMPP address (RFC 5122), the code most shows for XMPP: xmpp:<bare JID>[?query].
        lower.startsWith("xmpp:") -> {
            val jid = urlDecode(t.substring(5).removePrefix("//").substringBefore('?').substringBefore('#').substringBefore('/'))
            if (jid.contains('@') && ' ' !in jid) profile(t, "xmpp", username = jid.lowercase(), nativeId = jid.lowercase(), link = t) else Scanned(t, ScanKind.Text)
        }
        lower.startsWith("mailto:") -> {
            val addrs = urlDecode(t.substring(7).substringBefore('?')).split(',').map { it.trim().lowercase() }.filter { emailRegex.matches(it) }
            Scanned(t, ScanKind.Profile, "email", emails = addrs, link = t)
        }
        lower.startsWith("matmsg:to:") -> {
            val addr = t.substring(10).substringBefore(';').trim().lowercase()
            Scanned(t, ScanKind.Profile, "email", emails = listOf(addr).filter { emailRegex.matches(it) })
        }
        lower.startsWith("tel:") -> phoneScan(t, urlDecode(t.substring(4)))
        lower.startsWith("smsto:") -> phoneScan(t, t.substring(6).substringBefore(':'))
        lower.startsWith("sms:") -> phoneScan(t, urlDecode(t.substring(4).substringBefore('?').substringBefore(':')))
        else -> parseWebLink(t) ?: when {
            e164(t).isNotEmpty() && t.all { it.isDigit() || it in "+ -()." } -> phoneScan(t, t)
            emailRegex.matches(t) -> Scanned(t, ScanKind.Profile, "email", emails = listOf(t.lowercase()))
            Regex("^[a-z][a-z0-9+.-]*://", RegexOption.IGNORE_CASE).containsMatchIn(t) -> Scanned(t, ScanKind.Link, link = t)
            else -> Scanned(t, ScanKind.Text)
        }
    }
}

private fun phoneScan(raw: String, number: String): Scanned {
    val p = phoneValue(number)
    return Scanned(raw, ScanKind.Profile, "phone", phones = listOfNotNull(p.ifBlank { null }),
        link = raw.takeIf { raw.lowercase().startsWith("tel:") })
}

/** One "Message on <network>" choice for a scanned code. */
data class MessageTarget(val network: String, val accountId: String, val nativeId: String = "", val identifier: String = "")

/** Networks that start chats with a phone number. */
private val phoneNetworks = listOf("whatsapp", "signal", "telegram", "gmessages")

/**
 * Networks whose connector starts a 1:1 from an email address: the core's start_by_email
 * capability (networks/capabilities.go), which TestAppEmailNetworksFollowTheCore checks this against.
 */
internal val emailChatNetworks = listOf("googlechat")

/**
 * The "Message on <network>" choices for a scan (views.md "Connect"): its own network when that can
 * start chats from what the code carries, for a phone number each logged-in network that starts
 * chats by phone, and for an email address each that starts chats by email.
 */
/**
 * What **Open profile** looks up for a profile code that matched no one (views.md "Connect"): its
 * network ID, recorded with no request, or a phone number or username the network's identifier
 * lookup resolves, on a logged-in account. Null when the network can't identify it, so the card
 * offers no Open profile.
 */
fun openProfileTarget(s: Scanned, caps: List<NetworkChatCaps>): MessageTarget? {
    if (s.kind != ScanKind.Profile) return null
    val c = caps.firstOrNull { it.startChat && it.network == s.network } ?: return null
    val phone = s.phones.firstOrNull { it.startsWith("+") }
    return when (s.network) {
        "discord", "messenger", "x" ->
            s.nativeId.takeIf { it.isNotBlank() && it.all { ch -> ch.isDigit() } }?.let { MessageTarget(s.network, c.accountId, nativeId = it) }
                ?: s.username.takeIf { s.network == "x" && it.isNotBlank() }?.let { MessageTarget("x", c.accountId, identifier = "@$it") }
        "linkedin" -> s.nativeId.takeIf { it.startsWith("ACoA") }?.let { MessageTarget("linkedin", c.accountId, nativeId = it) }
        "telegram" -> when {
            s.username.isNotBlank() -> MessageTarget("telegram", c.accountId, identifier = "@" + s.username)
            phone != null -> MessageTarget("telegram", c.accountId, identifier = phone)
            else -> null
        }
        "whatsapp", "signal" -> phone?.let { MessageTarget(s.network, c.accountId, identifier = it) }
        else -> null
    }
}

/**
 * Whether a scan's match opens the person's profile right away (views.md "Connect", "Opening the
 * person"): exactly one person, not a Bitchat code (whose card says whether it verifies), and not
 * the code that was opened last, which shows its card instead.
 */
fun opensProfileDirectly(s: Scanned, match: ConnectMatch, lastOpened: String?): Boolean =
    match.persons.size == 1 && s.kind != ScanKind.Bitchat && match.bitchat == null && s.raw != lastOpened

fun messageTargets(s: Scanned, caps: List<NetworkChatCaps>): List<MessageTarget> {
    val can = caps.filter { it.startChat }.associateBy { it.network }
    val out = mutableListOf<MessageTarget>()
    fun add(t: MessageTarget) { if (out.none { it.network == t.network }) out += t }
    if (s.kind == ScanKind.Profile) {
        val c = can[s.network]
        val phone = s.phones.firstOrNull { it.startsWith("+") }
        if (c != null) when (s.network) {
            "telegram" -> when {
                s.username.isNotBlank() -> add(MessageTarget("telegram", c.accountId, identifier = "@" + s.username))
                phone != null -> add(MessageTarget("telegram", c.accountId, identifier = phone))
            }
            "whatsapp", "signal" -> if (phone != null) add(MessageTarget(s.network, c.accountId, identifier = phone))
            "discord", "messenger", "linkedin", "x", "instagram" ->
                if (s.nativeId.isNotBlank()) add(MessageTarget(s.network, c.accountId, nativeId = s.nativeId))
        }
    }
    if (s.kind == ScanKind.Contact || s.network == "phone") {
        val phone = s.phones.firstOrNull { it.startsWith("+") }
        if (phone != null) for (n in phoneNetworks) can[n]?.let { add(MessageTarget(n, it.accountId, identifier = phone)) }
    }
    if (s.kind == ScanKind.Contact || s.network == "email") {
        val email = s.emails.firstOrNull { emailRegex.matches(it) }
        if (email != null) for (n in emailChatNetworks) can[n]?.let { add(MessageTarget(n, it.accountId, identifier = email)) }
    }
    return out
}
