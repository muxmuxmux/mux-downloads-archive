package io.most.shared

import kotlinx.serialization.Serializable
import kotlinx.serialization.Transient
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put

// Message actions of the core API (core-api.md, chat-networks.md "Message features").

/** What a reply quotes: the target's sender and text, or [found] false when it is not on this device. */
@Serializable
data class ReplyPreview(
    val nativeId: String = "",
    val found: Boolean = false,
    val fromMe: Boolean = false,
    val senderName: String = "",
    val summary: String = "",
    val redacted: Boolean = false,
)

/** What the conversation's connector supports; the UI offers only these actions. */
@Serializable
data class ChatFeatures(
    val reply: Boolean = false,
    val react: Boolean = false,
    val maxReactions: Int = 0,
    val allowedReactions: List<String> = emptyList(),
    val edit: Boolean = false,
    val editMaxAgeMs: Long = 0,
    val editMaxCount: Int = 0,
    val delete: Boolean = false,
    val deleteMaxAgeMs: Long = 0,
    val readReceipts: Boolean = false,
    val typing: Boolean = false,
    val incognito: Boolean = false,
    val unavailableReason: String = "",
    /** The network's name, for the reason of an action shown greyed out. */
    val networkName: String = "",
    /** The chat in the network's own app, for cards whose buttons work only there. */
    val openUrl: String = "",
    val networkMute: Boolean = false,
    val networkMarkUnread: Boolean = false,
    val networkDeleteChat: Boolean = false,
    val networkBlock: Boolean = false,
    val networkBlocked: Boolean = false,
    val networkBlockReportSpam: Boolean = false,
    /** The network's remove action ("Remove friend"), when the other person can be removed (people.md "On the network"). */
    val networkRemoveConnection: String = "",
    val chat: Boolean = false,
    /** Whether channel.send delivers typed text here now: the composer's Send and a tapped suggested reply. */
    val send: Boolean = false,
    /** Why [send] is false, in words for the user. */
    val sendReason: String = "",
    val showInIncognito: Boolean = false,
    /** Whether a previously opened incoming message still needs a receipt. */
    val receiptPending: Boolean = false,
    val receiptMode: String = "normal",
    val sendTyping: Boolean = true,
    val receiptBanner: Boolean = true,
    val fetchLinkPreviews: Boolean = false,
    /** The message the chat was marked unread from, while it is unread. */
    val unreadFrom: String = "",
    val media: MediaFeatures? = null,
    /** The chat's theme, quick reaction and nicknames from its network (chat-networks.md "Chat customizations"). */
    val customization: ChatCustomization? = null,
    /** False for a stand-in while the core has not answered (loading, or the request failed). */
    @Transient val known: Boolean = true,
    val maxTextLength: Int = 0,
) {
    /** Whether the composer offers attachments: a chat, or a thread that takes files (LocalSend). */
    val attachable: Boolean get() = chat || media != null

    companion object {
        /** The features of a conversation the core has not answered for yet. */
        val Unknown = ChatFeatures(known = false)
    }
}

/** One kind of file the network takes (chat-networks.md "Sending media"). */
@Serializable
data class MediaKind(
    val mimeTypes: Map<String, Int> = emptyMap(),
    val caption: Boolean = false,
    val maxSize: Long = 0,
    val maxDurationS: Long = 0,
    val maxCaptionLength: Int = 0,
    val rejectedMimeTypes: List<String> = emptyList(),
) {
    /** Whether a file of [mime] is taken: exactly, without parameters, or by its general type ("image/" plus any). */
    fun takes(mime: String): Boolean {
        val plain = mime.substringBefore(';').trim()
        return mime in mimeTypes || plain in mimeTypes || (plain.substringBefore('/') + "/*") in mimeTypes
    }
}

@Serializable
data class MediaFeatures(
    val kinds: Map<String, MediaKind> = emptyMap(),
    val location: Boolean = false,
    /** Share live location is offered (location-sharing.md "Sending"). */
    val liveLocation: Boolean = false,
    /** Until I stop is offered: the network keeps a live location with no end. */
    val liveLocationUntilStopped: Boolean = false,
) {
    /** Whether the list has anything the composer can offer. */
    val offersAny: Boolean get() = kinds.isNotEmpty() || location
}

suspend fun Api.features(conversationId: Long): ChatFeatures =
    client.request("channel.features", buildJsonObject { put("conversation_id", conversationId) })

/** Sends a text message, as a reply to [replyTo] (an item's native ID) when it is set. */
internal suspend fun Api.sendMessage(conversationId: Long, text: String, replyTo: String? = null,
    mentions: ChatMentionContext? = null, profileId: String? = null): Item =
    client.request("channel.send", buildJsonObject {
        put("conversation_id", conversationId); put("text", text)
        if (!replyTo.isNullOrBlank()) put("reply_to", replyTo)
        (mentions?.profileId ?: profileId)?.let { put("profile_id", it) }
        if (mentions != null) {
            check(mentions.conversationId == conversationId)
            put("mentions", Json.encodeToJsonElement(mentions.mentions))
        }
    })

internal suspend fun Api.retryChatSend(item: Item, profileId: String?): Item =
    client.request("channel.retry_send", buildJsonObject {
        put("conversation_id", item.conversationId)
        put("item_id", item.id)
        if (item.nativeSendAttempt > 0) put("native_send_attempt", item.nativeSendAttempt)
        profileId?.let { put("profile_id", it) }
    })

suspend fun Api.react(conversationId: Long, nativeId: String, key: String) {
    client.call("channel.react", buildJsonObject { put("conversation_id", conversationId); put("native_id", nativeId); put("key", key) })
}

suspend fun Api.unreact(conversationId: Long, reactionId: String) {
    client.call("channel.unreact", buildJsonObject { put("conversation_id", conversationId); put("reaction_id", reactionId) })
}

suspend fun Api.editMessage(conversationId: Long, nativeId: String, text: String) {
    client.call("channel.edit", buildJsonObject { put("conversation_id", conversationId); put("native_id", nativeId); put("text", text) })
}

suspend fun Api.deleteForEveryone(conversationId: Long, nativeId: String) {
    client.call("channel.delete", buildJsonObject { put("conversation_id", conversationId); put("native_id", nativeId) })
}

/** Marks the conversation unread from a message; returns the new unread count. */
suspend fun Api.markUnreadFrom(conversationId: Long, nativeId: String): Int =
    ((client.call("channel.mark_unread_from", buildJsonObject { put("conversation_id", conversationId); put("native_id", nativeId) })
        as? JsonObject)?.get("unread_count") as? JsonPrimitive)?.content?.toIntOrNull() ?: 1

suspend fun Api.typing(conversationId: Long, typing: Boolean) {
    client.call("channel.typing", buildJsonObject { put("conversation_id", conversationId); put("typing", typing) })
}

suspend fun Api.incognito(): Boolean =
    ((client.call("settings.get") as? JsonObject)?.get("incognito") as? JsonPrimitive)?.content == "true"

suspend fun Api.setIncognito(on: Boolean): Boolean =
    ((client.call("settings.set_incognito", buildJsonObject { put("on", on) }) as? JsonObject)?.get("incognito") as? JsonPrimitive)?.content == "true"

/** The Matrix msgtype of a message item ("m.text", "m.image", …), or "" for other items. */
fun Item.msgType(): String = (payload as? JsonObject)?.get("msgtype")?.let { (it as? JsonPrimitive)?.content } ?: ""

/**
 * The text of a network system line shown without a bubble (views.md): a WhatsApp message still
 * waiting to be decrypted, or a view-once message (chat-networks.md "WhatsApp messages waiting for
 * decryption"). Null for every other item.
 */
fun Item.systemLine(): String? {
    if (redacted) return null
    if (kind == "pending") return summary
    val marker = (payload as? JsonObject)?.get("fi.mau.whatsapp.undecryptable") as? JsonPrimitive
    return if (kind == "message" && marker?.content == "true") summary else null
}

/** Whether the item is media that renders as a picture (images and stickers). */
fun Item.isPicture(): Boolean = eventType == "m.sticker" || msgType() == "m.image"

/** Whether the item is a video (a GIF arrives as a looping video on most networks). */
fun Item.isVideo(): Boolean = msgType() == "m.video"

/** The caption of a media message: its body when the body is not just the file name. */
fun Item.caption(): String {
    val p = payload as? JsonObject ?: return ""
    // A Meta card's text is its title and caption; its body is a file name or a link.
    if (isCard()) return summary
    val body = (p["body"] as? JsonPrimitive)?.content.orEmpty()
    val name = (p["filename"] as? JsonPrimitive)?.content.orEmpty()
    return if (name.isNotEmpty() && body != name) body.trim() else ""
}

private fun Item.payloadObj(key: String): JsonObject? = (payload as? JsonObject)?.get(key) as? JsonObject

/** The file type the message declares, or "". */
fun Item.mime(): String = (payloadObj("info")?.get("mimetype") as? JsonPrimitive)?.content.orEmpty()

/** The file name of a file message (its body when there is no separate name). */
fun Item.fileName(): String {
    val p = payload as? JsonObject ?: return ""
    return ((p["filename"] ?: p["body"]) as? JsonPrimitive)?.content.orEmpty()
}

/** Whether the message is a GIF (sent as a looping video). */
fun Item.isGif(): Boolean = (payloadObj("info")?.get("fi.mau.gif") as? JsonPrimitive)?.content == "true"

/** A voice note's length in milliseconds and its waveform (0–1024), from MSC1767. */
fun Item.voiceInfo(): Pair<Int, List<Int>> {
    val audio = payloadObj("org.matrix.msc1767.audio")
    val duration = (audio?.get("duration") as? JsonPrimitive)?.content?.toIntOrNull()
        ?: (payloadObj("info")?.get("duration") as? JsonPrimitive)?.content?.toIntOrNull() ?: 0
    val wave = (audio?.get("waveform") as? kotlinx.serialization.json.JsonArray)?.mapNotNull { (it as? JsonPrimitive)?.content?.toIntOrNull() }.orEmpty()
    return duration to wave
}

/** The text an edit starts from: the message's current text. */
fun Item.editableText(): String? = if (msgType() == "m.text" || msgType() == "m.notice") summary else null

/** The reactions offered in the long-press menu (views.md "Message actions"). */
val QuickReactions = listOf("👍", "❤️", "😂", "😮", "😢", "🙏")

/** Whether [ts] is still within a network's time limit ([maxAgeMs] 0 = no limit). */
fun withinAge(ts: Long, maxAgeMs: Long, now: Long): Boolean = maxAgeMs <= 0 || now - ts <= maxAgeMs

/** A network's time limit in words: "15 minutes", "24 hours", "2 days". */
fun humanAge(ms: Long): String {
    val minutes = ms / 60_000
    fun plural(n: Long, unit: String) = if (n == 1L) "1 $unit" else "$n ${unit}s"
    return when {
        minutes >= 48 * 60 -> plural(minutes / (24 * 60), "day")
        minutes >= 2 * 60 -> plural(minutes / 60, "hour")
        else -> plural(minutes, "minute")
    }
}

/** Edit in the long-press menu: offered, or shown greyed out with [reason] (views.md "Message actions"). */
data class EditOption(val enabled: Boolean, val reason: String = "")

/**
 * Whether the long-press menu shows Edit for [item] in a chat with features [f] at [now]. Null hides
 * it: not the user's sent text message, or not a chat (or its features are still loading).
 */
fun editOption(item: Item, f: ChatFeatures, now: Long): EditOption? {
    val sent = item.kind == "message" && item.sendStatus != "pending" && item.sendStatus != "failed"
    if (!item.fromMe || !sent || item.redacted || item.editableText() == null || !f.chat) return null
    val network = f.networkName.ifBlank { "This network" }
    return when {
        !f.edit -> EditOption(false, f.unavailableReason.ifBlank { "$network does not support editing" })
        !withinAge(item.ts, f.editMaxAgeMs, now) -> EditOption(false, "$network allows edits for ${humanAge(f.editMaxAgeMs)}")
        f.editMaxCount > 0 && item.editCount >= f.editMaxCount -> EditOption(false, "$network allows ${f.editMaxCount} edits")
        else -> EditOption(true)
    }
}

/** Whether the message is a Meta card (Marketplace offer, shipping update; chat-networks.md). */
fun Item.isCard(): Boolean {
    val p = payload as? JsonObject ?: return false
    return listOf("com.beeper.meta.full_post_title", "com.beeper.meta.caption_body_text")
        .any { (p[it] as? JsonPrimitive)?.content?.isNotBlank() == true }
}

/** Whether the card is a Marketplace offer, which is accepted or declined in Messenger. */
fun Item.isOffer(): Boolean = isCard() && Regex("\\boffer(ed|s)?\\b", RegexOption.IGNORE_CASE).containsMatchIn(summary)

/** The picture's width over height from the event's info, or null when it does not say. */
fun Item.aspectRatio(): Float? {
    val info = payloadObj("info") ?: return null
    val w = (info["w"] as? JsonPrimitive)?.content?.toFloatOrNull() ?: return null
    val h = (info["h"] as? JsonPrimitive)?.content?.toFloatOrNull() ?: return null
    return if (w > 0f && h > 0f) w / h else null
}
