package io.most.shared

import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal enum class NewChatMode(val label: String) {
    Conversation("Conversation"),
    Group("Group"),
    Blast("Blast"),
}

@Serializable
internal data class ChatPick(
    val id: Long,
    val title: String,
    val group: Boolean = false,
    val email: String = "",
    val avatar: String = "",
    val networks: List<String> = emptyList(),
    val mergedGroup: Boolean = false,
    val phone: String = "",
) {
    val literal: Boolean get() = email.isNotBlank() || phone.isNotBlank()
    val threadId: String get() = when {
        email.isNotBlank() -> "email:${email.lowercase()}"
        phone.isNotBlank() -> "phone:$phone"
        group -> "c:$id"
        else -> "p:$id"
    }
}

internal fun PersonSummary.chatPick(): ChatPick =
    ChatPick(id, displayName.ifBlank { "Unknown" }, avatar = avatar, networks = networks)

internal fun selectAddedPhone(picks: List<ChatPick>, raw: ChatPick, person: ChatPick): List<ChatPick> =
    if (picks.any { it.threadId == raw.threadId }) {
        picks.map { if (it.threadId == raw.threadId) person else it }.distinctBy { it.threadId }
    } else {
        (picks + person).distinctBy { it.threadId }
    }

internal fun visibleChatPicks(picks: List<ChatPick>, matches: List<ChatPick>): List<ChatPick> =
    retainedSearchRows(matches, picks.map(ChatPick::threadId), picks, ChatPick::threadId)

internal fun chatPickerQueryKey(query: String): String = query.trim()

internal fun shouldAnchorChatPicker(pendingQuery: String?, settledQuery: String?): Boolean =
    pendingQuery != null && pendingQuery == settledQuery

internal fun automaticChatMode(picks: List<ChatPick>, groupAvailable: Boolean? = null): NewChatMode = when {
    picks.size < 2 -> NewChatMode.Conversation
    groupAvailable == false -> NewChatMode.Blast
    else -> NewChatMode.Group
}

internal fun chatSelectionProblem(mode: NewChatMode, picks: List<ChatPick>): String? {
    if (picks.isEmpty()) return null
    if (picks.any { it.literal }) {
        return if (mode == NewChatMode.Conversation && picks.size == 1) null
        else if (picks.any { it.email.isNotBlank() }) "Open a typed email address on its own."
        else "Add the phone recipient to include it with your other selections."
    }
    return when (mode) {
        NewChatMode.Conversation -> if (picks.size == 1) null else "Select one person or group to open a conversation."
        NewChatMode.Group -> if (picks.size >= 2 || picks.any { it.group }) null else "Select at least two people or an existing group."
        NewChatMode.Blast -> if (picks.size >= 2 || picks.single().group) null else "Select multiple recipients or an existing group."
    }
}

internal fun canPickChatMode(
    mode: NewChatMode, picks: List<ChatPick>, groupAvailable: Boolean?, blastAvailable: Boolean? = null,
): Boolean = picks.isEmpty() || (chatSelectionProblem(mode, picks) == null && when (mode) {
    NewChatMode.Conversation -> true
    NewChatMode.Group -> groupAvailable != false
    NewChatMode.Blast -> blastAvailable != false
})

internal fun selectedChatMode(
    manual: NewChatMode?, picks: List<ChatPick>, groupAvailable: Boolean?, blastAvailable: Boolean? = null,
): NewChatMode = manual?.takeIf { canPickChatMode(it, picks, groupAvailable, blastAvailable) }
    ?: automaticChatMode(picks, groupAvailable)

internal fun typedChatPhone(query: String): String? {
    val value = query.trim()
    if (!value.matches(Regex("\\+?[0-9(][0-9(). -]*"))) return null
    val digits = value.filter { it in '0'..'9' }
    val national = if (value.startsWith("00")) digits.drop(2) else digits
    if (national.length !in 7..15) return null
    return if (value.startsWith('+') || value.startsWith("00")) "+$national" else national
}

internal suspend fun Api.openPickedChat(pick: ChatPick, profileId: String): DirectChatTarget =
    openDirectChat(
        profileId,
        personId = pick.id.takeUnless { pick.group || pick.literal },
        groupId = pick.id.takeIf { pick.mergedGroup },
        conversationId = pick.id.takeIf { pick.group && !pick.mergedGroup },
        phone = pick.phone.ifBlank { null },
    )

internal suspend fun Api.addPhoneRecipient(phone: String, profileId: String): PersonSummary =
    client.request("chat.add_phone_recipient", buildJsonObject {
        put("phone", phone)
        put("profile_id", profileId)
    })

internal fun suggestedChatName(picks: List<ChatPick>, mode: NewChatMode, maxLength: Int = 0): String {
    val fallback = if (mode == NewChatMode.Blast) "New Blast" else "New group"
    val limit = if (maxLength > 0) minOf(maxLength, 36) else 36
    val names = picks.mapNotNull { pick ->
        val title = pick.title.trim()
        if (title.isBlank() || '@' in title || !title.any { it.isLetter() } ||
            title.equals("Unknown", ignoreCase = true) || title.equals("Unnamed group", ignoreCase = true)
        ) null
        else if (pick.group) title else title.split(Regex("\\s+"), 2).first()
    }
    val brief = when {
        names.size != picks.size || names.isEmpty() -> ""
        picks.size == 1 && picks.single().group && mode == NewChatMode.Group -> "Copy of ${names.single()}"
        names.size <= 3 -> names.joinToString(" · ")
        else -> ""
    }
    return brief.takeIf { it.isNotBlank() && it.encodeToByteArray().size <= limit } ?: fallback.take(limit)
}

@Serializable
internal data class NewGroupOptions(
    val members: List<PersonSummary> = emptyList(),
    val unresolvedMembers: Int = 0,
    val reason: String = "",
    val candidates: List<NewGroupCandidate> = emptyList(),
    val existingGroups: List<NewGroupMatch> = emptyList(),
    val suggestedGroupName: String = "",
)

@Serializable
internal data class NewGroupMatch(
    val conversationId: Long,
    val network: String,
    val accountId: String,
    val title: String = "",
    val avatar: String = "",
    val displayName: String = "",
    val accountLabel: String = "",
    val matchKey: String,
    val recipients: List<NewGroupMatchRecipient> = emptyList(),
)

@Serializable
internal data class NewGroupMatchRecipient(val personId: Long, val name: String = "", val address: String = "", val label: String = "")

@Serializable
internal data class NewGroupRecipientOptions(val personId: Long, val name: String = "", val options: List<NewGroupRecipientIdentity> = emptyList())

@Serializable
internal data class NewGroupRecipientIdentity(val identityId: Long, val recipientKey: String, val address: String = "", val label: String = "")

@Serializable
internal data class NewGroupCandidate(
    val network: String,
    val displayName: String = "",
    val accountId: String = "",
    val identityIds: List<Long> = emptyList(),
    val available: Boolean = false,
    val reason: String = "",
    val groupNameRequired: Boolean = false,
    val groupNameMaxLen: Int = 0,
    val groupNameAllowed: Boolean = true,
    val groupType: String = "group",
    val participants: List<String> = emptyList(),
    val suggestedGroupName: String = "",
    val recipientOptions: List<NewGroupRecipientOptions> = emptyList(),
    val requiresRecipientChoice: Boolean = false,
)

internal fun NewGroupOptions.availableGroupRoutes(): List<NewGroupCandidate> =
    if (unresolvedMembers > 0) emptyList() else candidates.filter { it.available }

internal fun NewGroupOptions.availableGroupMatches(): List<NewGroupMatch> =
    existingGroups.filter { it.conversationId > 0 && it.network.isNotBlank() && it.matchKey.isNotBlank() }

internal fun NewGroupOptions.quickGroupRoute(): NewGroupCandidate? =
    availableGroupRoutes().singleOrNull()?.takeIf { !it.requiresRecipientChoice && availableGroupMatches().isEmpty() }

internal fun NewGroupCandidate.recipientsToReview(chosen: Map<Long, String>): List<NewGroupRecipientOptions> =
    recipientOptions.filter { it.options.size > 1 || it.personId in chosen }

internal fun NewGroupCandidate.reviewedRecipientChoices(chosen: Map<Long, String>): Map<Long, String>? {
    if (!requiresRecipientChoice && chosen.isEmpty()) return emptyMap()
    val reviewedPeople = recipientsToReview(chosen)
    if (reviewedPeople.isEmpty() || chosen.keys.any { person -> reviewedPeople.none { it.personId == person } }) return null
    return buildMap {
        for (member in reviewedPeople) {
            val key = chosen[member.personId]?.takeIf(String::isNotBlank) ?: return null
            if (member.options.none { it.recipientKey == key }) return null
            put(member.personId, key)
        }
    }
}

internal fun suggestedGroupName(picks: List<ChatPick>, options: NewGroupOptions?, route: NewGroupCandidate?): String {
    val limit = route?.groupNameMaxLen?.takeIf { it > 0 }?.coerceAtMost(36) ?: 36
    val suggested = route?.suggestedGroupName.orEmpty().ifBlank { options?.suggestedGroupName.orEmpty() }.trim()
    val parts = suggested.split(" · ")
    for (count in parts.size downTo 1) {
        val name = parts.take(count).joinToString(" · ").trimEnd()
        if (name.isNotBlank() && name.encodeToByteArray().size <= limit) return name
    }
    var first = parts.first().take(limit)
    while (first.encodeToByteArray().size > limit || first.lastOrNull()?.isHighSurrogate() == true) first = first.dropLast(1)
    return first.trimEnd().ifBlank { suggestedChatName(picks, NewChatMode.Group, limit) }
}

internal suspend fun Api.newGroupOptions(picks: List<ChatPick>, profileId: String = EverythingProfileId): NewGroupOptions =
    client.request("chat.group_options", buildJsonObject {
        put("person_ids", longs(picks.filterNot { it.group }.map { it.id }))
        put("group_ids", longs(picks.filter { it.group }.map { it.id }))
        put("profile_id", profileId)
    })

internal suspend fun Api.openSelectedGroupMatch(match: NewGroupMatch, picks: List<ChatPick>, profileId: String): DirectChatTarget =
    client.request("chat.open_group_match", buildJsonObject {
        put("profile_id", profileId)
        put("person_ids", longs(picks.filterNot { it.group }.map { it.id }))
        put("group_ids", longs(picks.filter { it.group }.map { it.id }))
        put("conversation_id", match.conversationId)
        put("match_key", match.matchKey)
    })

internal suspend fun Api.createSelectedGroup(
    choice: NewGroupCandidate,
    name: String,
    picks: List<ChatPick>,
    profileId: String = EverythingProfileId,
    recipientChoices: Map<Long, String> = emptyMap(),
): Conversation {
    val reviewed = checkNotNull(choice.reviewedRecipientChoices(recipientChoices)) { "Choose each recipient identity before creating the group." }
    return client.request("chat.create_group", buildJsonObject {
        put("network", choice.network)
        if (reviewed.isEmpty()) put("identity_ids", longs(choice.identityIds))
        else put("recipient_choices", buildJsonObject { reviewed.forEach { (person, key) -> put(person.toString(), key) } })
        if (choice.participants.isNotEmpty()) put("participants", JsonArray(choice.participants.map { JsonPrimitive(it) }))
        put("account_id", choice.accountId)
        put("name", name)
        put("person_ids", longs(picks.filterNot { it.group }.map { it.id }))
        put("group_ids", longs(picks.filter { it.group }.map { it.id }))
        put("profile_id", profileId)
    })
}

@Serializable
internal data class BlastCandidates(val recipients: List<BroadcastPreviewRecipient> = emptyList())

internal suspend fun Api.blastCandidates(picks: List<ChatPick>, profileId: String = EverythingProfileId): BlastCandidates =
    client.request("blast.candidates", buildJsonObject {
        put("thread_ids", JsonArray(picks.map { JsonPrimitive(it.threadId) }))
        put("profile_id", profileId)
    })

internal val BroadcastChannel.pickerKey: String get() = routeId.ifBlank { "c:$conversationId" }

private val BroadcastChannel.exact: Boolean get() = network.isNotBlank() && (routeId.isNotBlank() || conversationId > 0)

internal fun BroadcastChannel.blastMember(threadId: String): BlastMember =
    if (routeId.isNotBlank()) BlastMember(threadId, routeId = routeId)
    else BlastMember(threadId, conversationId)

internal fun BlastCandidates.hasExactAudience(picks: List<ChatPick>): Boolean =
    picks.isNotEmpty() && recipients.size == picks.size && recipients.map { it.threadId }.toSet() == picks.map { it.threadId }.toSet()

internal fun BlastCandidates.canRouteAudience(picks: List<ChatPick>): Boolean =
    hasExactAudience(picks) && recipients.all { recipient -> recipient.channels.any { it.exact } }

internal fun BlastCandidates.directBlastMembers(picks: List<ChatPick>): List<BlastMember>? {
    if (!hasExactAudience(picks)) return null
    val routes = recipients.map { recipient -> recipient.channels.filter { it.exact }.distinctBy { it.pickerKey }.singleOrNull() ?: return null }
    if (routes.map { it.network }.distinct().size != 1) return null
    return recipients.zip(routes) { recipient, route -> route.blastMember(recipient.threadId) }
}

internal fun preferredBlastNetworks(recipients: List<BroadcastPreviewRecipient>): List<String> =
    recipients.asSequence().filter { it.kind == "person" }.flatMap { it.channels.asSequence() }
        .filter { it.exact }.map { it.network }.distinct().sortedBy { networkLabel(it).lowercase() }.toList()

internal fun preferredBlastRoutes(
    recipients: List<BroadcastPreviewRecipient>,
    previous: Map<String, String>,
    network: String?,
): Map<String, String> = buildMap {
    if (network == null) return@buildMap
    for (recipient in recipients.filter { it.kind == "person" }) {
        val channels = recipient.channels.filter { it.network == network && it.exact }
        val fallback = channels.maxWithOrNull(compareBy<BroadcastChannel> { it.lastSentTs }.thenBy { it.lastActivityTs })
        if (fallback != null) {
            val previousOnNetwork = channels.find { it.pickerKey == previous[recipient.threadId] }
            val defaultOnNetwork = recipient.selectedBlastRoute()?.takeIf { it.network == network }
            put(recipient.threadId, (previousOnNetwork ?: defaultOnNetwork ?: fallback).pickerKey)
        } else {
            recipient.channels.find { it.pickerKey == previous[recipient.threadId] }?.let {
                put(recipient.threadId, it.pickerKey)
            }
        }
    }
}

/** A group with several source chats needs an explicit route choice; person defaults still work. */
internal fun blastPickerRoute(
    recipient: BroadcastPreviewRecipient,
    overrides: Map<String, String>,
    preferred: Map<String, String> = emptyMap(),
): BroadcastChannel? {
    val selected = overrides[recipient.threadId]
    val channels = recipient.channels.filter { it.exact }
    if (selected != null) return channels.find { it.pickerKey == selected }
    return if (recipient.kind == "person") {
        channels.find { it.pickerKey == preferred[recipient.threadId] }
            ?: recipient.selectedBlastRoute()?.takeIf { it.exact }
            ?: channels.singleOrNull()
    }
    else channels.singleOrNull()
}

internal fun BroadcastPreviewRecipient.selectedBlastRoute(): BroadcastChannel? =
    if (routeId.isNotBlank()) channels.find { it.routeId == routeId }
    else channels.find { conversationId > 0 && it.conversationId == conversationId }
