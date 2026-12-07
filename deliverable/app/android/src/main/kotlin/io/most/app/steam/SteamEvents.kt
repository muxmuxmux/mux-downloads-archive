package io.most.app.steam

import `in`.dragonbra.javasteam.protobufs.steamclient.SteammessagesClientserverFriends.CMsgClientPlayerNicknameListOrBuilder
import `in`.dragonbra.javasteam.protobufs.steamclient.SteammessagesFriendmessagesSteamclient.CFriendMessages_AckMessage_NotificationOrBuilder
import `in`.dragonbra.javasteam.protobufs.steamclient.SteammessagesFriendmessagesSteamclient.CFriendMessages_IncomingMessage_NotificationOrBuilder
import `in`.dragonbra.javasteam.protobufs.steamclient.SteammessagesFriendmessagesSteamclient.CFriendMessages_MessageReaction_NotificationOrBuilder
import `in`.dragonbra.javasteam.protobufs.steamclient.SteammessagesFriendmessagesSteamclient.EMessageReactionType
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

/** A Friends event Steam pushes on the logged-in session. Mux only receives these. */
internal sealed interface SteamFriendEvent

internal data class SteamFriendMessage(
    val peerId: Long,
    val timestampSeconds: Long,
    val ordinal: Long,
    val text: String,
    val outgoing: Boolean,
    val peerName: String? = null,
    /** "text" or "game_invite". */
    val kind: String = TEXT_KIND,
    val game: String? = null,
) : SteamFriendEvent

internal data class SteamTyping(val peerId: Long) : SteamFriendEvent

internal data class SteamReaction(
    val peerId: Long,
    val timestampSeconds: Long,
    val ordinal: Long,
    val reactor: Long,
    val type: String,
    val key: String,
    val add: Boolean,
) : SteamFriendEvent

/** The user's other Steam client read the conversation through [timestampSeconds]. */
internal data class SteamReadAck(val peerId: Long, val timestampSeconds: Long) : SteamFriendEvent

internal const val TEXT_KIND = "text"
internal const val GAME_INVITE_KIND = "game_invite"
private const val CHAT_MESSAGE_ENTRY = 1
private const val TYPING_ENTRY = 2
private const val INVITE_GAME_ENTRY = 3

private fun Int.unsigned(): Long = toUInt().toLong()

internal fun steamUserId(id: Long): Boolean = id ushr 32 == 0x01100001L && id.toInt() != 0

/**
 * Maps one IncomingMessage notification. Text and game invites become timeline entries, a
 * friend's typing entry becomes a typing notice, and other entry types are ignored.
 */
internal fun steamIncomingEvent(
    message: CFriendMessages_IncomingMessage_NotificationOrBuilder,
    peerName: String?,
    friendGame: () -> String?,
): SteamFriendEvent? {
    val peer = message.steamidFriend
    if (!steamUserId(peer)) return null
    val timestamp = message.rtime32ServerTimestamp.unsigned()
    val ordinal = message.ordinal.unsigned()
    val text = if (message.hasMessageNoBbcode()) message.messageNoBbcode else message.message
    return when (message.chatEntryType) {
        CHAT_MESSAGE_ENTRY -> SteamFriendMessage(peer, timestamp, ordinal, text, message.localEcho, peerName)
        TYPING_ENTRY -> if (message.localEcho) null else SteamTyping(peer)
        INVITE_GAME_ENTRY -> if (timestamp == 0L) null else SteamFriendMessage(
            peer, timestamp, ordinal, "", message.localEcho, peerName, GAME_INVITE_KIND,
            steamInviteGame(text) ?: if (message.localEcho) null else friendGame(),
        )
        else -> null
    }
}

/** The plain invite text when it reads as a game title, never a link, command or markup. */
internal fun steamInviteGame(text: String?): String? {
    val value = text?.trim()?.takeIf { it.isNotEmpty() && it.length <= 120 } ?: return null
    if (value.any { it.isISOControl() || it == '[' || it == ']' } || "://" in value ||
        value.startsWith("+") || value.startsWith("steam:", ignoreCase = true)
    ) return null
    return value
}

internal fun steamReactionEvent(notification: CFriendMessages_MessageReaction_NotificationOrBuilder): SteamReaction? {
    val type = when (notification.reactionType) {
        EMessageReactionType.k_EMessageReactionType_Emoticon -> "emoticon"
        EMessageReactionType.k_EMessageReactionType_Sticker -> "sticker"
        else -> return null
    }
    val key = notification.reaction.trim()
    if (!steamUserId(notification.steamidFriend) || !steamUserId(notification.reactor) ||
        notification.serverTimestamp == 0 || key.isEmpty() || key.length > 128 || key.any(Char::isISOControl)
    ) return null
    return SteamReaction(
        notification.steamidFriend, notification.serverTimestamp.unsigned(), notification.ordinal.unsigned(),
        notification.reactor, type, key, notification.isAdd,
    )
}

internal fun steamReadAck(notification: CFriendMessages_AckMessage_NotificationOrBuilder): SteamReadAck? {
    if (!steamUserId(notification.steamidPartner) || notification.timestamp == 0) return null
    return SteamReadAck(notification.steamidPartner, notification.timestamp.unsigned())
}

/**
 * Applies one PlayerNicknameList message. A full list replaces the known nicknames, an
 * incremental one sets or removes the listed friends. An incremental list before any full list
 * cannot describe the whole set, so it leaves the nicknames unknown.
 */
internal fun applySteamNicknames(current: Map<Long, String>?, list: CMsgClientPlayerNicknameListOrBuilder): Map<Long, String>? {
    val next = if (list.incremental) current?.toMutableMap() ?: return null else mutableMapOf()
    for (entry in list.nicknamesList) {
        if (!steamUserId(entry.steamid)) continue
        val nickname = entry.nickname.trim()
        if (list.removal || nickname.isEmpty() || nickname.length > 120 || nickname.any(Char::isISOControl)) {
            next.remove(entry.steamid)
        } else {
            next[entry.steamid] = nickname
        }
    }
    return next
}

internal fun steamReactionJson(reaction: SteamReaction): JsonObject = buildJsonObject {
    put("peer", reaction.peerId.toString())
    put("timestamp", reaction.timestampSeconds)
    put("ordinal", reaction.ordinal)
    put("reactor", reaction.reactor.toString())
    put("type", reaction.type)
    put("key", reaction.key)
    put("add", reaction.add)
}

internal fun steamNicknamesJson(nicknames: Map<Long, String>): JsonObject = buildJsonObject {
    for ((peer, nickname) in nicknames.toSortedMap()) put(peer.toString(), nickname)
}
