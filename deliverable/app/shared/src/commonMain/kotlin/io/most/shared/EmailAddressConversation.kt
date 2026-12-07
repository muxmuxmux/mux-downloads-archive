package io.most.shared

import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal fun ChatPick.typedEmailConversation(mode: NewChatMode): Screen.Person? =
    email.takeIf { it.isNotBlank() && mode == NewChatMode.Conversation }
        ?.let { Screen.Person(personId = 0, typedEmail = it) }

@Serializable
internal data class EmailAddressDetails(
    val compose: EmailAddressOption,
    val contact: EmailAddressContact? = null,
    val mailAccountIds: List<String> = emptyList(),
) {
    val replyOptions: List<EmailAddressOption> get() = listOf(compose).filter { it.canCompose }

    fun person() = PersonDetail(
        id = contact?.personId ?: 0,
        displayName = contact?.name?.ifBlank { null } ?: compose.address,
        avatar = contact?.avatar.orEmpty(),
    )
}

@Serializable
internal data class EmailAddressContact(val personId: Long, val name: String = "", val avatar: String = "")

internal suspend fun Api.emailAddressDetails(address: String, profileId: String): EmailAddressDetails? =
    client.request("email.address_details", buildJsonObject {
        put("address", address)
        put("profile_id", profileId)
    })

internal suspend fun Api.emailAddressTimeline(address: String, profileId: String, q: TimelineQuery): List<TimelineEntry> =
    client.request("email.address_timeline", buildJsonObject {
        put("address", address)
        put("profile_id", profileId)
        putQuery(q)
    })

internal fun typedEmailDraft(drafts: List<EmailDraft>, option: EmailAddressOption): EmailDraft? =
    drafts.asSequence().filter { it.to.size == 1 && it.to[0].equals(option.address, ignoreCase = true) &&
        it.cc.isEmpty() && option.accounts.any { a -> a.id == it.accountId } && (it.subject.isNotBlank() || it.body.isNotBlank())
    }.maxByOrNull { it.updatedTs }
