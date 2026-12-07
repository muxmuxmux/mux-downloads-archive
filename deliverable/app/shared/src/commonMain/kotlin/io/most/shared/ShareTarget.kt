package io.most.shared

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.flow.MutableStateFlow
import kotlin.math.exp
import kotlin.math.ln

// Sharing to mux (views.md "Sharing to mux", apps.md "Sharing to mux"): what another app shared, the
// Direct Share targets published for it, and the one-shot hand-off into a composer. Nothing here sends.

/** Where a share goes without the chooser: an exact chat, or a person on their default route. */
sealed interface ShareDestination {
    /** The thread key the usage counts are kept under. */
    val key: String

    data class Chat(val conversationId: Long, val title: String = "") : ShareDestination {
        override val key get() = "c:$conversationId"
    }

    /** [profileId] is the profile the target was published in; the person view opens in it. */
    data class Person(val personId: Long, val profileId: String? = null) : ShareDestination {
        override val key get() = "p:$personId"
    }
}

/** What another app shared: text (a link is text too) and files copied into the app's cache. */
data class SharedContent(
    val text: String = "",
    val files: List<PickedFile> = emptyList(),
    /** Set when the user picked a Direct Share target. */
    val destination: ShareDestination? = null,
) {
    val isEmpty: Boolean get() = text.isBlank() && files.isEmpty()
}

/** How a share arrived, before its files are copied (the Android side reads the intent into this). */
data class ShareRequest(
    val text: String,
    /** The content URIs to copy, in the order the sending app gave them. */
    val streams: List<String>,
    /** The intent's MIME type, or a guess from its content when it has none. */
    val mimeType: String,
    val destination: ShareDestination?,
) {
    /** What the share holds, for the chooser's summary and the tests. */
    val kind: ShareKind get() = shareKindOf(mimeType, text, streams.size)
}

enum class ShareKind { Text, Link, Image, Video, Audio, File, Mixed }

const val ShareActionSend = "android.intent.action.SEND"
const val ShareActionSendMultiple = "android.intent.action.SEND_MULTIPLE"

/**
 * Reads a share intent's parts: null for an action that isn't a share or a share with nothing in
 * it. [subject] stands in only for missing text, as browsers put the page title there beside the link.
 */
fun shareRequestOf(
    action: String?,
    mimeType: String?,
    text: CharSequence?,
    subject: String?,
    streams: List<String>,
    shortcutId: String?,
): ShareRequest? {
    if (action != ShareActionSend && action != ShareActionSendMultiple) return null
    // A single share carries at most one stream; a multiple share's text is rarely set but kept.
    val uris = (if (action == ShareActionSend) streams.take(1) else streams).filter { it.isNotBlank() }.distinct()
    val body = text?.toString()?.trim().orEmpty().ifBlank { if (uris.isEmpty()) subject?.trim().orEmpty() else "" }
    if (body.isBlank() && uris.isEmpty()) return null
    val mime = mimeType?.lowercase()?.takeIf { it.isNotBlank() } ?: if (uris.isEmpty()) "text/plain" else "*/*"
    return ShareRequest(body, uris, mime, shareDestinationOf(shortcutId))
}

private val LinkOnly = Regex("^(https?://|www\\.)\\S+$", RegexOption.IGNORE_CASE)

internal fun shareKindOf(mimeType: String, text: String, files: Int): ShareKind {
    if (files == 0) return if (LinkOnly.matches(text.trim())) ShareKind.Link else ShareKind.Text
    val top = mimeType.substringBefore('/')
    return when {
        mimeType == "*/*" && files > 1 -> ShareKind.Mixed
        top == "image" -> ShareKind.Image
        top == "video" -> ShareKind.Video
        top == "audio" -> ShareKind.Audio
        else -> ShareKind.File
    }
}

/** The chooser's one-line summary of a share. */
fun shareSummary(content: SharedContent): String {
    val files = content.files
    if (files.isEmpty()) {
        val text = content.text.trim().replace(Regex("\\s+"), " ")
        return if (text.length > 120) text.take(119) + "…" else text
    }
    val kinds = files.map { shareKindOf(it.mime, "", 1) }.toSet()
    val noun = when (kinds.singleOrNull()) {
        ShareKind.Image -> if (files.size == 1) "photo" else "photos"
        ShareKind.Video -> if (files.size == 1) "video" else "videos"
        ShareKind.Audio -> if (files.size == 1) "audio file" else "audio files"
        else -> if (files.size == 1) "file" else "files"
    }
    val names = if (files.size == 1) ": ${files.single().name}" else ""
    val head = "${files.size} $noun$names"
    return if (content.text.isBlank()) head else "$head, with text"
}

// ---- Direct Share targets ----

private const val ShortcutPrefix = "share:"

/** The sharing shortcut's ID: the destination and, for a person, the profile it was published in. */
fun shareShortcutId(destination: ShareDestination): String = when (destination) {
    is ShareDestination.Chat -> "${ShortcutPrefix}c:${destination.conversationId}"
    is ShareDestination.Person -> "${ShortcutPrefix}p:${destination.personId}" +
        (destination.profileId?.let { ":$it" } ?: "")
}

/** The destination of a sharing shortcut ID; null for any other shortcut. */
fun shareDestinationOf(shortcutId: String?): ShareDestination? {
    if (shortcutId == null || !shortcutId.startsWith(ShortcutPrefix)) return null
    val parts = shortcutId.removePrefix(ShortcutPrefix).split(':', limit = 3)
    val id = parts.getOrNull(1)?.toLongOrNull()?.takeIf { it > 0 } ?: return null
    return when (parts[0]) {
        "c" -> ShareDestination.Chat(id)
        "p" -> ShareDestination.Person(id, parts.getOrNull(2)?.takeIf { it.isNotBlank() })
        else -> null
    }
}

/** One Direct Share target, with what its icon is drawn from (apps.md "Avatars"). */
data class ShareShortcut(
    val id: String,
    val label: String,
    val destination: ShareDestination,
    val avatar: String,
    val network: String,
    val avatarMembers: List<AvatarMember> = emptyList(),
    val conversationKind: String = "",
    val rank: Int = 0,
)

/** How often the user opened or shared to a thread in mux, kept on the device only. */
data class ShareUsage(val count: Int, val lastTs: Long)

/** At most this many Direct Share targets, fewer when Android allows fewer shortcuts. */
const val MaxShareShortcuts = 8

private const val DayMs = 24 * 3600_000L
private const val UsageWindowMs = 30 * DayMs

/** Where a thread's share goes: a person thread is the person, anything else its exact chat. */
internal fun Thread.shareDestination(profileId: String?): ShareDestination? = when {
    kind == "person" -> personId?.takeIf { it > 0 }?.let { ShareDestination.Person(it, profileId) }
    conversationId != 0L -> ShareDestination.Chat(conversationId, title)
    else -> null
}

/**
 * Whether a hub row may be a Direct Share target (apps.md "Sharing to mux"): not blocked, archived,
 * kept in Incognito or a chat mux cannot send to. Hidden people never reach the hub list.
 */
internal fun Thread.shareable(): Boolean {
    if (blocked || archived) return false
    if (incognitoConversationIds.isNotEmpty() || incognitoOptionIds.isNotEmpty()) return false
    if (isEmailOnly()) return false
    if (kind == "person") return personId != null && networks.any { isPersonComposeNetwork(it) }
    if (conversationKind in setOf("event", "email_thread")) return false
    return conversationId != 0L && networks.any { isPersonComposeNetwork(it) }
}

/**
 * The Direct Share targets for the active profile: recent activity (a three-day half-life) plus how
 * often the user opened or shared to the thread in the last 30 days, best first.
 */
fun rankShareTargets(
    threads: List<Thread>,
    usage: Map<String, ShareUsage>,
    nowMs: Long,
    profileId: String?,
    limit: Int = MaxShareShortcuts,
): List<ShareShortcut> {
    if (limit <= 0) return emptyList()
    val halfLife = 3.0 * DayMs
    fun score(t: Thread, key: String): Double {
        val age = (nowMs - t.lastActivityTs).coerceAtLeast(0).toDouble()
        val recency = if (t.lastActivityTs > 0) exp(-ln(2.0) * age / halfLife) else 0.0
        val used = usage[key]?.takeIf { nowMs - it.lastTs <= UsageWindowMs }
        val frequency = used?.let { ln(1.0 + it.count) } ?: 0.0
        return recency + frequency
    }
    return threads.asSequence()
        .filter { it.shareable() }
        .mapNotNull { t -> t.shareDestination(profileId)?.let { d -> Triple(t, d, score(t, d.key)) } }
        .distinctBy { it.second.key }
        .sortedWith(compareByDescending<Triple<Thread, ShareDestination, Double>> { it.third }
            .thenByDescending { it.first.lastActivityTs }
            .thenBy { it.first.id })
        .take(limit)
        .mapIndexed { i, (t, d, _) ->
            ShareShortcut(shareShortcutId(d), t.title.ifBlank { "Chat" }, d, t.avatar,
                badgeNetworks(t).firstOrNull() ?: t.networks.firstOrNull().orEmpty(), t.avatarMembers, t.conversationKind, i)
        }
        .toList()
}

/** Adds one use of [key] at [nowMs], dropping uses older than the 30-day window. */
fun ShareUsage?.recordedAt(nowMs: Long): ShareUsage =
    if (this == null || nowMs - lastTs > UsageWindowMs) ShareUsage(1, nowMs) else ShareUsage(count + 1, nowMs)

/** The platform side of sharing; Android sets it, the desktop has none. */
object ShareHook {
    /** A share waiting for the chooser or its Direct Share destination. */
    val incoming = MutableStateFlow<SharedContent?>(null)

    /** Replaces the published Direct Share targets. */
    var publish: ((List<ShareShortcut>) -> Unit)? = null

    /** Tells Android a target was used, so it can rank it. */
    var reportUsed: ((ShareDestination) -> Unit)? = null

    /** The on-device usage counts, by thread key. */
    var usage: (() -> Map<String, ShareUsage>)? = null
    var recordUse: ((String) -> Unit)? = null

    /** The user acted on [destination]: counts towards ranking and reports the shortcut as used. */
    fun used(destination: ShareDestination) {
        recordUse?.invoke(destination.key)
        reportUsed?.invoke(destination)
    }
}

/**
 * The files a share hands to the composer of one destination, taken once by the composer that
 * opens for it (ComposerMediaButtons). The text goes in through the core draft instead.
 */
object ShareLaunch {
    private var pending: Pair<String, List<PickedFile>>? = null

    /** Bumped on each share, so an already open composer reloads its draft. */
    var revision by mutableIntStateOf(0)
        private set

    fun offer(destination: ShareDestination, files: List<PickedFile>) {
        pending = if (files.isEmpty()) null else destination.key to files
        revision++
    }

    fun take(key: String?): List<PickedFile> {
        val p = pending ?: return emptyList()
        if (key == null || p.first != key) return emptyList()
        pending = null
        return p.second
    }
}

/** The composer text after adding shared text to an existing draft. */
fun draftWithShared(existing: String, shared: String): String = when {
    shared.isBlank() -> existing
    existing.isBlank() -> shared
    existing.contains(shared) -> existing
    else -> existing.trimEnd() + "\n" + shared
}
