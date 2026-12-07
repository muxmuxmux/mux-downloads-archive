package io.most.shared

import androidx.compose.ui.graphics.toArgb
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

// What Android's message notifications show, kept here so it is tested with the shared code: the
// network badge's look (apps.md "Android notifications", Avatars) and the email layout's text
// (email.md "Notifications").

/**
 * The look of a notification avatar's network badge: "mono" for the one-colour icons, "colour" or
 * "colour-dark" (near-black brands lifted, as on a dark theme) for the colour ones. It is part of
 * the badged avatar's cache key, so switching the setting draws new badges.
 */
fun notificationBadgeMode(colourIcons: Boolean, darkTheme: Boolean): String = when {
    !colourIcons -> "mono"
    darkTheme -> "colour-dark"
    else -> "colour"
}

/** The cache key of a badged avatar; a letter avatar ([letterName] non-empty) is keyed by its name. */
fun notificationBadgeKey(network: String, uri: String, letterName: String, mode: String): String =
    "badge|$mode|$network|$uri|$letterName"

/**
 * The colours a notification badge is drawn in: the network's colour icon ([networkColours]) when
 * [mode] is a colour one, null for the one-colour look and for the generic glyph, which keep the
 * neutral chip.
 */
fun notificationBadgeColours(network: String, mode: String): NetworkColours? =
    if (mode == "mono") null else networkColours(network)

/**
 * Where a notification's sender picture comes from (apps.md "Android notifications", Avatars): the
 * sender's picture as the app shows it ([uri]: the person's chosen, contact or network photo, else
 * their sender logo, which the core resolves in that order), and the name whose first letter the
 * letter avatar shows when there is none ([letterName]).
 */
data class NotificationAvatar(val uri: String, val letterName: String) {
    /** The letter the app's [Avatar] draws for [letterName]. */
    val letter: String get() = avatarLetter(letterName)
}

/**
 * A new message's sender picture: the core's sender picture, else, in a one-to-one chat, the chat's
 * picture (which is the other person's); an email thread's picture is never its sender's.
 */
fun notificationAvatar(senderAvatar: String, senderName: String, convKind: String, convAvatar: String, convTitle: String): NotificationAvatar =
    NotificationAvatar(senderAvatar.ifBlank { if (convKind == "dm") convAvatar else "" }, senderName.ifBlank { convTitle })

/**
 * A new request's notification (requests.md "Notifications"): the requester and network as its
 * title, the request's first message or context as its text, and the requester's picture, which the
 * core resolves as for a message's sender, badged with [badgeNetwork]. A missing picture, or one
 * that is not in local storage, leaves [avatar]'s letter avatar.
 */
data class RequestNotificationSpec(
    val requestId: String,
    val title: String,
    val text: String,
    val avatar: NotificationAvatar,
    val badgeNetwork: String,
) {
    /** The cache key of the badged picture, as the message notifications key theirs. */
    fun badgeKey(mode: String, dark: Boolean): String =
        notificationBadgeKey(badgeNetwork, avatar.uri, if (avatar.uri.isBlank()) "${avatar.letterName}|${if (dark) "dark" else "light"}" else "", mode)
}

/** The notification of a request.new event's [request]. */
fun requestNotificationSpec(request: JsonObject): RequestNotificationSpec {
    fun str(key: String) = (request[key] as? JsonPrimitive)?.content.orEmpty().trim()
    val network = str("network")
    val who = str("name").ifBlank { str("handle") }.ifBlank { "Someone" }
    val picture = str("avatar").takeIf { it.startsWith("mxc://") }.orEmpty()
    return RequestNotificationSpec(
        requestId = str("id"),
        title = if (network.isBlank()) who else "$who · ${networkLabel(network)}",
        text = str("preview").ifBlank { str("context") }.ifBlank { "New request" },
        avatar = NotificationAvatar(picture, who),
        badgeNetwork = network,
    )
}

/** The letter avatar's fill and letter colours, as [Avatar] draws it in the app's light or [dark] theme (ARGB). */
fun letterAvatarColours(dark: Boolean): Pair<Int, Int> = mostColorScheme(dark).let { s ->
    s.secondaryContainer.toArgb() to s.onBackground.toArgb()
}

/** One new email as its notification shows it (email.md "Notifications"). */
data class EmailNotificationLine(val sender: String, val subject: String, val body: String) {
    fun messageText(showBody: Boolean): String =
        if (showBody && body.isNotBlank()) "$subject\n$body" else subject
}

/** The longest body an email notification shows. */
const val EmailNotificationBodyMax = 600

/** An email item's notification line, or null when [item] is not an email. */
fun emailNotificationLine(item: Item, fallbackSender: String = ""): EmailNotificationLine? {
    if (item.kind != "email") return null
    val email = item.emailPayload()
    val sender = email?.from?.label?.trim().orEmpty().ifBlank { item.senderName.trim() }.ifBlank { fallbackSender.trim() }
    val subject = email?.subject?.trim().orEmpty().ifBlank { "(no subject)" }
    val text = email?.text.orEmpty().ifBlank { item.summary }
    return EmailNotificationLine(sender, subject, emailNotificationBody(text))
}

/**
 * An email's body for its notification: whitespace runs within a line collapsed, blank-line runs
 * kept to one, and cut at a word boundary to [max] characters with an ellipsis.
 */
fun emailNotificationBody(text: String, max: Int = EmailNotificationBodyMax): String {
    val lines = text.replace("\r\n", "\n").replace('\r', '\n').split('\n')
        .map { it.replace(Regex("[ \\t\\u00A0]+"), " ").trim() }
    val out = StringBuilder()
    var blank = false
    for (l in lines) {
        if (l.isEmpty()) { blank = out.isNotEmpty(); continue }
        if (out.isNotEmpty()) out.append(if (blank) "\n\n" else "\n")
        out.append(l)
        blank = false
    }
    val s = out.toString()
    if (s.length <= max) return s
    val cut = s.substring(0, max)
    val space = cut.indexOfLast { it == ' ' || it == '\n' }
    return (if (space > max / 2) cut.substring(0, space) else cut).trimEnd() + "…"
}

/**
 * The text of an email thread's notification: [title] and [text] collapsed; expanded, one email
 * shows [subject] and then [body], several show [lines]. [status] is the user's reply sent
 * from the notification, or why it failed.
 */
data class EmailNotificationText(
    val title: String,
    val text: String,
    val subject: String? = null,
    val body: String? = null,
    val lines: List<String> = emptyList(),
)

/** The notification text for a thread's new [emails], oldest first, and an optional reply [status]. */
fun emailNotificationText(emails: List<EmailNotificationLine>, status: String? = null): EmailNotificationText? {
    val latest = emails.lastOrNull() ?: return null
    if (emails.size == 1) {
        return EmailNotificationText(latest.sender, status ?: latest.subject, subject = latest.subject,
            body = listOfNotNull(latest.body.ifBlank { null }, status).joinToString("\n\n"))
    }
    val senders = emails.asReversed().map { it.sender }.filter { it.isNotBlank() }.distinct().joinToString(", ")
    val lines = emails.map { if (it.sender.isBlank()) it.subject else "${it.sender} — ${it.subject}" } + listOfNotNull(status)
    return EmailNotificationText(senders.ifBlank { latest.subject }, status ?: latest.subject, lines = lines)
}
