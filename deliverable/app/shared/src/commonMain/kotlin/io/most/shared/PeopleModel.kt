package io.most.shared

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Kotlin mirrors of the core's hub-thread, person and merge types (core/store/threads.go,
// core/people), plus typed wrappers for their API methods.

@Serializable
data class EventPreview(val itemId: Long, val start: Long, val allDay: Boolean = false)

/** One hub row: a person thread, a group thread or a standalone thread (views.md). */
@Serializable
data class Thread(
    val id: String,
    val kind: String = "standalone",
    val personId: Long? = null,
    val groupId: Long = 0,
    val conversationId: Long = 0,
    val conversationKind: String = "",
    val archiveReadOnly: Boolean = false,
    val conversationIds: List<Long> = emptyList(),
    val title: String = "",
    val avatar: String = "",
    val networks: List<String> = emptyList(),
    /** [networks] by latest activity, most recent first, for the avatar's network cluster. */
    val recentNetworks: List<String> = emptyList(),
    /** For a person's row: the other networks they can be reached on in the profile, without a chat yet. */
    val reachableNetworks: List<String> = emptyList(),
    val accountIds: List<String> = emptyList(),
    val lastActivityTs: Long = 0,
    val unreadCount: Int = 0,
    val muted: Boolean = false,
    /** An unread message mentions the user or replies to them, muted or not (views.md "Hub list"). */
    val unreadMention: Boolean = false,
    val preview: String = "",
    val previewFromMe: Boolean = false,
    val previewSender: String = "",
    val previewNetwork: String = "",
    /** Set when the preview item is a call: its direction, state, type and duration (views.md "Hub list"). */
    val previewCall: CallPreview? = null,
    val previewEvent: EventPreview? = null,
    val pinned: Boolean = false,
    val pinPosition: Int = 0,
    val draft: String = "",
    val archived: Boolean = false,
    /** The person is blocked in mux (people.md "Block in mux"). */
    val blocked: Boolean = false,
    val reminder: ReminderInfo? = null,
    /** The thread's pending send-later messages, for the row's clock mark (views.md "Hub list"). */
    val scheduled: Int = 0,
    val labels: List<Long> = emptyList(),
    /** owner/name of the thread's GitHub conversations. */
    val githubRepos: List<String> = emptyList(),
    /** GitHub's reason label for a GitHub row ("Review", "Mention"…), or blank. */
    val githubReason: String = "",
    /** The Discord guilds of the thread's guild channels (chat-networks.md "Discord"). */
    val spaces: List<ThreadSpace> = emptyList(),
    /** A tracking chat's type ("deliveries", "flights", …, "trips"), for the rail's Deliveries and Travel groups. */
    val trackingType: String = "",
    val avatarMembers: List<AvatarMember> = emptyList(),
    val incognitoOptionIds: List<Long> = emptyList(),
    val incognitoConversationIds: List<Long> = emptyList(),
)

/** A call item's direction ("incoming" or "outgoing"), state, type and duration, for a hub row's preview. */
@Serializable
data class CallPreview(val state: String = "", val direction: String = "incoming", val video: Boolean = false, val durationSec: Int = 0)

@Serializable
data class ThreadInfo(val threadId: String, val kind: String = "", val personId: Long? = null, val pinned: Boolean = false)

@Serializable
data class IdentityInfo(
    val id: Long,
    val network: String = "",
    val nativeId: String = "",
    val displayName: String = "",
    val avatar: String = "",
    val phones: List<String> = emptyList(),
    val emails: List<String> = emptyList(),
    val source: String = "",
    /** How each account knows the identity (directory.md "Provenance"). */
    val sources: List<IdentitySource> = emptyList(),
    /** The username the directory learned (a Telegram username), or blank. */
    val username: String = "",
) {
    /** The handle shown under the name: a phone, an email, or the network's own ID. */
    val handle: String get() = phones.firstOrNull() ?: emails.firstOrNull() ?: nativeId
}

/** Whether two display names are the same full name, ignoring case and punctuation (people.md rule 3). */
fun sameFullName(a: String, b: String): Boolean {
    // An apostrophe is part of its word ("Dave's" is one word), as in the core.
    fun words(s: String) = s.lowercase().replace(Regex("['’ʼ`]"), "").split(Regex("[^\\p{L}\\p{N}]+")).filter { w -> w.any { it.isLetter() } }
    val wa = words(a)
    return wa.size >= 2 && wa == words(b)
}

/**
 * Why an identity belongs to its person, in plain language (people.md "Contact profile"), or null
 * for a person with a single identity.
 */
fun linkLabel(all: List<IdentityInfo>, ident: IdentityInfo): String? {
    if (all.size <= 1) return null
    return when (ident.source) {
        "manual" -> "Linked by you"
        "contacts" -> {
            // Linked through a contact card (people.md "Contact profile"): say which key matched.
            val cards = all.filter { it.network.endsWith("contacts") && it.id != ident.id }
            when {
                ident.network.endsWith("contacts") -> "In your contacts"
                ident.phones.any { ph -> cards.any { ph in it.phones } } -> "Same phone number in your contacts"
                ident.emails.any { em -> cards.any { c -> c.emails.any { it.equals(em, ignoreCase = true) } } } -> "Same email in your contacts"
                cards.any { sameFullName(it.displayName, ident.displayName) } -> "Same name in your contacts"
                else -> "Linked by a contact card"
            }
        }
        else -> {
            val others = all.filter { it.id != ident.id }
            when {
                ident.phones.any { ph -> others.any { ph in it.phones } } -> "Linked automatically (same phone number)"
                ident.emails.any { em -> others.any { o -> o.emails.any { it.equals(em, ignoreCase = true) } } } -> "Linked automatically (same email)"
                else -> "Linked automatically"
            }
        }
    }
}

@Serializable
data class PersonSummary(
    val id: Long,
    val displayName: String = "",
    val avatar: String = "",
    val isSelf: Boolean = false,
    val networks: List<String> = emptyList(),
    val identities: List<IdentityInfo> = emptyList(),
    val lastActivityTs: Long = 0,
    val tier: String = "",
)

/** One of a person's 1:1 channels, for the reply picker. */
@Serializable
data class PersonChannel(
    val id: Long,
    val accountId: String = "",
    val network: String = "",
    val kind: String = "",
    val title: String = "",
    val lastActivityTs: Long = 0,
    val unreadCount: Int = 0,
    val lastSentTs: Long = 0,
    /** The conversation's own picture and native ID (a group's photo candidates). */
    val avatar: String = "",
    val nativeId: String = "",
)

@Serializable
data class PersonDetail(
    val id: Long,
    val displayName: String = "",
    val avatar: String = "",
    val isSelf: Boolean = false,
    val networks: List<String> = emptyList(),
    val identities: List<IdentityInfo> = emptyList(),
    val threadId: String = "",
    val pinned: Boolean = false,
    val channels: List<PersonChannel> = emptyList(),
    val replyConversationId: Long = 0,
    val newChats: List<NewChatOption> = emptyList(),
    /** A self person's identities the user marked as their own; the others come from accounts. */
    val selfMarked: List<Long> = emptyList(),
    val defaultChannel: DefaultChannel? = null,
    val defaultRoutes: List<PersonDefaultRoute> = emptyList(),
    val unlinkableIdentityIds: List<Long> = emptyList(),
    /** The chosen photo; null for Automatic (views.md "Choose photo"). */
    val photo: PhotoChoice? = null,
    val nameChoice: NameChoice? = null,
    /** The picture is a BIMI logo from a Verified Mark Certificate (views.md "Contact profile"). */
    val logoVerified: Boolean = false,
)

@Serializable
data class NameChoice(val identityId: Long = 0, val custom: String = "")

/**
 * A chosen photo: an identity's ("network/native") or a group conversation's picture, the user's own
 * blob, or a pinned sender logo or initials ([logo] "bimi", "favicon" or "initials").
 */
@Serializable
data class PhotoChoice(
    val identity: String = "",
    val conversation: String = "",
    val blob: String = "",
    val logo: String = "",
    val members: Boolean = false,
)

/**
 * Sets a person's photo: an identity's picture ([identity] "network/native"), an own image file
 * ([path]), a sender logo or initials ([logo]), or Automatic.
 */
suspend fun Api.setPersonPhoto(personId: Long, identity: String = "", path: String = "", logo: String = "") {
    client.call("person.set_photo", buildJsonObject {
        put("person_id", personId)
        if (identity.isNotBlank()) put("identity", identity)
        if (path.isNotBlank()) put("path", path)
        if (logo.isNotBlank()) put("logo", logo)
    })
}

/** Sets a group's photo: a conversation's picture by native ID, an own image file, or Automatic. */
suspend fun Api.setGroupPhoto(conversationId: Long, conversation: String = "", path: String = "", members: Boolean = false) {
    client.call("group.set_photo", buildJsonObject {
        put("conversation_id", conversationId)
        if (conversation.isNotBlank()) put("conversation", conversation)
        if (path.isNotBlank()) put("path", path)
        if (members) put("members", true)
    })
}

/** A person's default send channel (views.md "Reply channel"): a 1:1, or an email address. */
@Serializable
data class DefaultChannel(val conversationId: Long = 0, val address: String = "", val accountId: String = "", val peer: String = "")

@Serializable
data class PersonDefaultRoute(
    val conversationId: Long = 0,
    val address: String = "",
    val accountId: String = "",
    val network: String = "",
    val recipient: String = "",
    val identityIds: List<Long> = emptyList(),
    val peer: String = "",
) {
    val channel get() = DefaultChannel(conversationId, address, accountId, peer)
}

suspend fun Api.setDefaultChannel(personId: Long, profileId: String, target: DefaultChannel?) {
    client.call("person.set_default_channel", buildJsonObject {
        put("person_id", personId)
        put("profile_id", profileId)
        if (target != null) {
            put("account_id", target.accountId)
            if (target.peer.isNotBlank()) put("peer", target.peer)
            if (target.conversationId != 0L) put("conversation_id", target.conversationId)
            else put("address", target.address)
        }
    })
}

/** A network a 1:1 with a person can be started on (views.md "Reply channel"). */
@Serializable
data class NewChatOption(
    val network: String,
    val displayName: String = "",
    val accountId: String = "",
    val identityId: Long = 0,
    val handle: String = "",
    val address: String = "",
    val openUrl: String = "",
    val profileUrl: String = "",
    val steamStatus: String = "",
    val steamGame: String = "",
    val steamInGame: Boolean = false,
    val steamRichPresence: String = "",
    val steamLastOnline: Long = 0,
    val available: Boolean = false,
    val reason: String = "",
    /** How the identity is known when there is no conversation yet (directory.md). */
    val known: String = "",
    /** What the network takes in a 1:1, offered before the chat exists (chat-networks.md "Sending media"). */
    val media: MediaFeatures? = null,
)

internal fun NewChatOption.steamActivityLabel(): String = buildList {
    add(steamStatus)
    when {
        steamGame.isNotBlank() -> add("Playing $steamGame")
        steamInGame -> add("In game")
    }
    if (steamRichPresence.isNotBlank()) add(steamRichPresence)
    if (steamLastOnline > 0) add("Last online ${friendlyTime(steamLastOnline)}")
}.joinToString(" · ")

/** What a network can do for new conversations (views.md "New conversation"). */
@Serializable
data class NetworkChatCaps(
    val network: String,
    val displayName: String = "",
    val accountId: String = "",
    val startChat: Boolean = false,
    val startReason: String = "",
    val createGroup: Boolean = false,
    val groupReason: String = "",
    val groupMinMembers: Int = 1,
    val groupMaxMembers: Int = 0,
    val groupNameRequired: Boolean = false,
    val groupNameMaxLen: Int = 0,
    /** What each logged-in account can do; the network can when any of them can. */
    val accounts: List<AccountChatCaps> = emptyList(),
)

/** What one logged-in account can do for new conversations. */
@Serializable
data class AccountChatCaps(val accountId: String, val startChat: Boolean = false, val createGroup: Boolean = false)

/** A person-view row: an item of the person thread, or a group the person is in (views.md). */
@Serializable
data class TimelineEntry(
    val type: String,
    val ts: Long = 0,
    val network: String = "",
    val item: Item? = null,
    val group: Conversation? = null,
    val broadcast: Broadcast? = null,
    val multiSend: PersonMultiSend? = null,
    val cursorId: Long = 0,
)

@Serializable
data class SuggestionView(val id: String, val reason: String = "", val persons: List<PersonSummary> = emptyList())

/** An account a 1:1 conversation with the identity belongs to. */
@Serializable
data class IdentityAccount(val identityId: Long, val accountId: String = "")

/** A card member's context: its 1:1 message count and the accounts its identities talk through. */
@Serializable
data class MemberDetail(val personId: Long, val messages: Int = 0, val accounts: List<IdentityAccount> = emptyList())

/** A cluster of persons that look like the same person (people.md "Suggestions"), anchor first. */
@Serializable
data class ClusterView(
    val id: String,
    val title: String = "",
    val reasons: List<String> = emptyList(),
    val persons: List<PersonSummary> = emptyList(),
    val details: List<MemberDetail> = emptyList(),
)

@Serializable
data class MergeResult(val personId: Long = 0, /** The ops a card's merge wrote, for Undo. */ val undo: List<String> = emptyList())

/** The hub's filters; empty lists do not filter. */
data class HubFilter(
    val kinds: List<String> = emptyList(),
    val networks: List<String> = emptyList(),
    val unreadOnly: Boolean = false,
    /** Only muted rows (views.md "Hub list", the Muted filter). */
    val mutedOnly: Boolean = false,
    /** Only threads with an unread mention of the user (views.md "Channel rail", Mentions). */
    val mentionsOnly: Boolean = false,
    /** Only threads with a composer draft (views.md "Drafts"). */
    val hasDraft: Boolean = false,
    val accountIds: List<String> = emptyList(),
    val archivedOnly: Boolean = false,
    /** Only threads with a snooze not yet due, archived or not (views.md "Reminders and snooze"). */
    val snoozedOnly: Boolean = false,
    val labelIds: List<Long> = emptyList(),
    /** Only this profile's conversations (views.md "Profiles"); null for no profile scope. */
    val profileId: String? = null,
    /** GitHub repositories, repo:<account>/<owner>/<name> (github.md "Repositories"). */
    val repos: List<String> = emptyList(),
    /** Discord guilds, space:<account>/<guild> (views.md "Channel rail"). */
    val spaces: List<String> = emptyList(),
    /** Only threads whose person has a Graph moment today; applied in the app (graph.md "Moments"). */
    val momentsOnly: Boolean = false,
    /** Only conversations their source archived: Tracking's past trips (tracking.md "Past trips"). */
    val pastOnly: Boolean = false,
    /** Tracking chats of these types, for the rail's Deliveries and Travel groups (views.md "Channel rail"). */
    val trackingTypes: List<String> = emptyList(),
)

internal fun longs(values: List<Long>) = JsonArray(values.map { JsonPrimitive(it) })
internal fun strings(values: List<String>) = JsonArray(values.map { JsonPrimitive(it) })

suspend fun Api.threads(filter: HubFilter = HubFilter(), limit: Int = 400): List<Thread> =
    client.request("hub.threads", buildJsonObject {
        put("limit", limit)
        if (filter.kinds.isNotEmpty()) put("kinds", strings(filter.kinds))
        if (filter.networks.isNotEmpty()) put("networks", strings(filter.networks))
        if (filter.accountIds.isNotEmpty()) put("account_ids", strings(filter.accountIds))
        if (filter.unreadOnly) put("unread_only", true)
        if (filter.mutedOnly) put("muted_only", true)
        if (filter.mentionsOnly) put("mentions_only", true)
        if (filter.hasDraft) put("has_draft", true)
        if (filter.archivedOnly) put("archived_only", true)
        if (filter.snoozedOnly) put("snoozed_only", true)
        if (filter.pastOnly) put("past_only", true)
        if (filter.trackingTypes.isNotEmpty()) put("tracking_types", strings(filter.trackingTypes))
        if (filter.labelIds.isNotEmpty()) put("label_ids", longs(filter.labelIds))
        filter.profileId?.let { put("profile_id", it) }
        if (filter.repos.isNotEmpty()) put("repos", strings(filter.repos))
        if (filter.spaces.isNotEmpty()) put("spaces", strings(filter.spaces))
    })

suspend fun Api.threadOfConversation(conversationId: Long): ThreadInfo =
    client.request("thread.get", buildJsonObject { put("conversation_id", conversationId) })

suspend fun Api.threadInfo(threadId: String): ThreadInfo =
    client.request("thread.get", buildJsonObject { put("thread_id", threadId) })

suspend fun Api.pin(threadId: String): ThreadInfo =
    client.request("hub.pin", buildJsonObject { put("thread_id", threadId) })

suspend fun Api.unpin(threadId: String): ThreadInfo =
    client.request("hub.unpin", buildJsonObject { put("thread_id", threadId) })

suspend fun Api.reorderPins(threadIds: List<String>) {
    client.call("hub.reorder_pins", buildJsonObject { put("thread_ids", strings(threadIds)) })
}

suspend fun Api.person(personId: Long, profileId: String = ""): PersonDetail =
    client.request("person.get", buildJsonObject {
        put("person_id", personId)
        if (profileId.isNotBlank()) put("profile_id", profileId)
    })

@Serializable
internal data class LinkedInOpenResult(val state: String, val personId: Long = 0)

internal suspend fun Api.openLinkedInProfile(personId: Long, profileId: String): LinkedInOpenResult =
    client.request("person.linkedin_open", buildJsonObject {
        put("person_id", personId)
        put("profile_id", profileId)
    })

/** person.get's answer for a person that was merged into another one or no longer exists. */
internal const val NoSuchPersonError = "no such person"

/** Whether the core said the person is gone, rather than failing to read them for now. */
internal fun Throwable.isNoSuchPerson(): Boolean = this is CoreError && message == NoSuchPersonError

/**
 * What a timeline page shows (views.md "Search in conversation"): only some networks, only items
 * matching a full-text query, and either the newest items before beforeTs or the oldest from afterTs.
 */
data class TimelineQuery(
    val networks: List<String> = emptyList(),
    val query: String = "",
    val beforeTs: Long = 0,
    val afterTs: Long = 0,
    val limit: Int = 60,
    val types: List<String> = emptyList(),
    val accountIds: List<String> = emptyList(),
    val search: Boolean = false,
    val afterId: Long = 0,
    val beforeId: Long = 0,
    val includeAfterId: Boolean = false,
)

internal fun kotlinx.serialization.json.JsonObjectBuilder.putQuery(q: TimelineQuery) {
    put("limit", q.limit)
    if (q.beforeTs > 0) put("before_ts", q.beforeTs)
    if (q.beforeId != 0L) put("before_id", q.beforeId)
    if (q.afterTs > 0) put("after_ts", q.afterTs)
    if (q.afterId != 0L || q.includeAfterId) put("after_id", q.afterId)
    if (q.search) put("search", true)
    if (q.networks.isNotEmpty()) put("networks", strings(q.networks))
    if (q.query.isNotBlank()) put("query", q.query)
    if (q.types.isNotEmpty()) put("types", strings(q.types))
    if (q.accountIds.isNotEmpty()) put("account_ids", strings(q.accountIds))
}

suspend fun Api.timeline(personId: Long, q: TimelineQuery = TimelineQuery(), profileId: String? = null): List<TimelineEntry> =
    client.request("person.timeline", buildJsonObject {
        put("person_id", personId)
        profileId?.let { put("profile_id", it) }
        putQuery(q)
    })

suspend fun Api.timeline(personId: Long, beforeTs: Long = 0, limit: Int = 50): List<TimelineEntry> =
    timeline(personId, TimelineQuery(beforeTs = beforeTs, limit = limit))

/** All activity (views.md): 1:1 items, the person's own group messages, and group emails and events. */
suspend fun Api.activity(personId: Long, q: TimelineQuery = TimelineQuery(), profileId: String? = null): List<TimelineEntry> =
    client.request("person.activity", buildJsonObject {
        put("person_id", personId)
        profileId?.let { put("profile_id", it) }
        putQuery(q)
    })

suspend fun Api.personGroups(personId: Long, profileId: String? = null): List<Conversation> =
    client.request("person.groups", buildJsonObject {
        put("person_id", personId)
        profileId?.let { put("profile_id", it) }
    })

suspend fun Api.personOfIdentity(identityId: Long): Long =
    client.request<MergeResult>("person.of_identity", buildJsonObject { put("identity_id", identityId) }).personId

/** A group thread: one group, or a merged group with several member conversations (views.md). */
@Serializable
data class GroupDetail(
    val id: Long,
    val threadId: String = "",
    val title: String = "",
    val avatar: String = "",
    val merged: Boolean = false,
    val pinned: Boolean = false,
    val conversations: List<PersonChannel> = emptyList(),
    val replyConversationId: Long = 0,
    val members: List<PersonSummary> = emptyList(),
    val roster: GroupRoster? = null,
    /** The chosen photo; null for Automatic (views.md "Choose photo"). */
    val photo: PhotoChoice? = null,
    val customName: String = "",
)

@Serializable
data class GroupRoster(val members: List<GroupRosterMember> = emptyList(), val incomplete: Boolean = false)

@Serializable
data class GroupRosterMember(
    val id: String,
    val name: String = "",
    val avatar: String = "",
    val personId: Long = 0,
    val isSelf: Boolean = false,
)

@Serializable
data class GroupSuggestionView(
    val id: String,
    val reason: String = "",
    val conversations: List<Conversation> = emptyList(),
    val exactRoster: Boolean = false,
    val memberCount: Int = 0,
)

@Serializable
data class GroupMergeResult(val conversationId: Long = 0)

suspend fun Api.group(
    conversationId: Long, profileId: String? = null, networks: List<String> = emptyList(), accountIds: List<String> = emptyList(),
): GroupDetail = client.request("group.get", buildJsonObject {
    put("conversation_id", conversationId)
    profileId?.let { put("profile_id", it) }
    if (networks.isNotEmpty()) put("networks", strings(networks))
    if (accountIds.isNotEmpty()) put("account_ids", strings(accountIds))
})

suspend fun Api.setGroupName(conversationId: Long, name: String) {
    client.call("group.set_name", buildJsonObject { put("conversation_id", conversationId); put("name", name) })
}

suspend fun Api.groupTimeline(conversationId: Long, q: TimelineQuery = TimelineQuery()): List<TimelineEntry> =
    client.request("group.timeline", buildJsonObject { put("conversation_id", conversationId); putQuery(q) })

suspend fun Api.groupSuggestions(profileId: String): List<GroupSuggestionView> =
    client.request("groups.suggestions", buildJsonObject { put("profile_id", profileId) })

suspend fun Api.mergeGroups(conversationIds: List<Long>): Long =
    client.request<GroupMergeResult>("groups.merge", buildJsonObject { put("conversation_ids", longs(conversationIds)) }).conversationId

internal suspend fun Api.mergeGroupSuggestions(profileId: String, review: GroupMergeReview) {
    client.request<GroupMergeResult>("groups.merge_suggestions", buildJsonObject {
        put("profile_id", profileId)
        put("conversation_ids", longs(review.conversations.map { it.id }))
        put("suggestion_ids", strings(review.suggestionIds))
        put("dismiss_suggestion_ids", strings(review.dismissSuggestionIds))
    })
}

suspend fun Api.dismissGroupSuggestion(id: String, profileId: String) {
    client.call("groups.dismiss", buildJsonObject {
        put("suggestion_id", id)
        put("profile_id", profileId)
    })
}

suspend fun Api.splitGroup(conversationId: Long) {
    client.call("groups.split", buildJsonObject { put("conversation_id", conversationId) })
}

suspend fun Api.chatCapabilities(): List<NetworkChatCaps> = client.request("chat.capabilities")

@Serializable
data class DirectChatTarget(
    val personId: Long? = null,
    val groupId: Long? = null,
    val conversationId: Long? = null,
    val title: String = "",
)

suspend fun Api.openDirectChat(
    profileId: String,
    personId: Long? = null,
    groupId: Long? = null,
    conversationId: Long? = null,
    phone: String? = null,
): DirectChatTarget = client.request("chat.direct_open", buildJsonObject {
    put("profile_id", profileId)
    personId?.let { put("person_id", it) }
    groupId?.let { put("group_id", it) }
    conversationId?.let { put("conversation_id", it) }
    phone?.let { put("phone", it) }
})

suspend fun Api.startPersonChat(personId: Long, profileId: String, option: NewChatOption): Conversation =
    if (option.address.isBlank()) startChat(option.identityId, option.accountId)
    else client.request("chat.start_address", buildJsonObject {
        put("person_id", personId)
        put("profile_id", profileId)
        put("account_id", option.accountId)
        put("network", option.network)
        put("address", option.address)
    })


internal suspend fun Api.sendFirstSteamMessage(personId: Long, profileId: String, option: NewChatOption, text: String): Item =
    client.request("steam.friend_send", buildJsonObject {
        put("person_id", personId)
        put("profile_id", profileId)
        put("identity_id", option.identityId)
        put("id", option.accountId)
        put("text", text)
    })

/** Starts (or finds) the 1:1 with an identity. Call only after the user tapped to do so. */
suspend fun Api.startChat(identityId: Long, accountId: String = ""): Conversation =
    client.request("chat.start", buildJsonObject { put("identity_id", identityId); put("account_id", accountId) })

/** Creates a group on one network. Call only after the user tapped Create group. */
suspend fun Api.createGroup(network: String, identityIds: List<Long>, name: String = "", accountId: String = ""): Conversation =
    client.request("chat.create_group", buildJsonObject {
        put("network", network); put("account_id", accountId); put("name", name); put("identity_ids", longs(identityIds))
    })

suspend fun Api.searchPeople(query: String, limit: Int = 60, contacts: Boolean = false, profileId: String? = null,
    forMerge: Boolean = false, newChat: Boolean = false): List<PersonSummary> =
    client.request("people.search", buildJsonObject {
        put("query", query); put("limit", limit); if (contacts) put("contacts", true)
        profileId?.let { put("profile_id", it) }
        if (forMerge) put("for_merge", true)
        if (newChat) put("new_chat", true)
    })

@Serializable
data class DiscoveryPreference(val hasPhone: Boolean = false, val alwaysShow: Boolean = false)

suspend fun Api.discoveryPreference(personId: Long): DiscoveryPreference =
    client.request("people.discovery", buildJsonObject { put("person_id", personId) })

suspend fun Api.setDiscoveryPreference(personId: Long, alwaysShow: Boolean): DiscoveryPreference =
    client.request("people.discovery_set", buildJsonObject {
        put("person_id", personId)
        put("always_show", alwaysShow)
    })

suspend fun Api.suggestions(): List<SuggestionView> = client.request("people.suggestions")

suspend fun Api.acceptSuggestion(id: String, personIds: List<Long> = emptyList(), identityIds: List<Long> = emptyList()): MergeResult =
    client.request("people.accept", buildJsonObject {
        put("suggestion_id", id); put("person_ids", longs(personIds)); put("identity_ids", longs(identityIds))
    })

suspend fun Api.dismissSuggestion(id: String) {
    client.call("people.dismiss", buildJsonObject { put("suggestion_id", id) })
}

/** The open suggestions as clusters, one suggestion card each (people.md "Suggestions"). */
suspend fun Api.suggestionClusters(profileId: String): List<ClusterView> =
    client.request("people.clusters", buildJsonObject { put("profile_id", profileId) })

@Serializable
private data class RecalculateSuggestionsResult(val ok: Boolean)

internal suspend fun Api.recalculateSuggestions(profileId: String) {
    val result = client.request<RecalculateSuggestionsResult>(
        "people.recalculate_suggestions", buildJsonObject { put("profile_id", profileId) },
    )
    if (!result.ok) throw CoreError("Couldn’t recalculate suggestions.")
}

@Serializable
internal enum class PeopleSuggestionMode(val wireValue: String) {
    @SerialName("standard")
    Standard("standard"),

    @SerialName("strict")
    Strict("strict"),
}

@Serializable
internal data class SuggestionSettings(val peopleMode: PeopleSuggestionMode, val includePossibleGroups: Boolean)

internal suspend fun Api.suggestionSettings(): SuggestionSettings = client.request("people.suggestion_settings")

internal suspend fun Api.setSuggestionSettings(settings: SuggestionSettings): SuggestionSettings =
    client.request("people.set_suggestion_settings", buildJsonObject {
        put("people_mode", settings.peopleMode.wireValue)
        put("include_possible_groups", settings.includePossibleGroups)
    })

/** Merges the ticked members of a card and dismisses each of them against the unticked [rest]. */
suspend fun Api.mergeCluster(chosen: List<Long>, rest: List<Long>, profileId: String): MergeResult =
    client.request("people.cluster_merge", buildJsonObject {
        put("person_ids", longs(chosen)); put("rest_ids", longs(rest)); put("profile_id", profileId)
    })

/** Dismisses every given person against every other (a card's Dismiss). */
suspend fun Api.dismissCluster(personIds: List<Long>): List<String> {
    val result = client.call("people.cluster_dismiss", buildJsonObject { put("person_ids", longs(personIds)) })
    val undo = ((result as? kotlinx.serialization.json.JsonObject)?.get("undo") as? kotlinx.serialization.json.JsonArray)
    return undo.orEmpty().mapNotNull { (it as? kotlinx.serialization.json.JsonPrimitive)?.content }
}

/** Undoes a card's merge or dismiss by removing exactly the ops it wrote (people.md "Suggestions"). */
suspend fun Api.undoPeopleOps(undo: List<String>) {
    client.call("people.undo_ops", buildJsonObject { put("undo", kotlinx.serialization.json.JsonArray(undo.map(::JsonPrimitive))) })
}

suspend fun Api.merge(personIds: List<Long>, identityIds: List<Long> = emptyList()): MergeResult =
    client.request("people.merge", buildJsonObject { put("person_ids", longs(personIds)); put("identity_ids", longs(identityIds)) })

suspend fun Api.unlinkProfileIdentities(personId: Long, profileId: String, identityIds: List<Long>) {
    client.call("person.unlink_identities", buildJsonObject {
        put("person_id", personId)
        put("profile_id", profileId)
        put("identity_ids", longs(identityIds))
    })
}

suspend fun Api.split(personId: Long, identityIds: List<Long>): MergeResult =
    client.request("people.split", buildJsonObject { put("person_id", personId); put("identity_ids", longs(identityIds)) })

internal suspend fun Api.setPersonName(personId: Long, choice: NameChoice?) {
    client.call("person.set_name", buildJsonObject {
        put("person_id", personId)
        put("identity_id", choice?.identityId ?: 0)
        put("name", choice?.custom.orEmpty())
    })
}

/**
 * Lets coroutine cancellation through a `catch (e: Exception)`. When a LaunchedEffect restarts (the
 * search query changed) or a screen leaves the composition, its pending core call ends with a
 * CancellationException; catching it as an error showed "The coroutine scope left the composition".
 */
fun Exception.rethrowCancellation() {
    if (this is kotlin.coroutines.cancellation.CancellationException) throw this
}

/** The event types after which hub rows, persons or suggestions may have changed. */
val HubEvents = setOf("item.added", "item.changed", "conversation.changed", "core.ready", "account.changed", "hub.changed", "people.changed", "archive.current.changed")

internal fun JsonObject.changedAvatarPeople(): Set<Long> {
    if (type() != "person.avatars_changed") return emptySet()
    return (this["person_ids"] as? JsonArray).orEmpty().mapNotNull { (it as? JsonPrimitive)?.content?.toLongOrNull() }.toSet()
}

fun JsonObject.isPeopleEvent(): Boolean = type() in setOf("hub.changed", "people.changed", "archive.current.changed")

internal suspend fun Api.channelTimeline(conversationId: Long, q: TimelineQuery): List<Item> =
    client.request("channel.timeline", buildJsonObject { put("conversation_id", conversationId); putQuery(q) })

internal suspend fun Api.activityNetworks(personId: Long, profileId: String? = null): List<String> =
    client.request("person.activity_networks", buildJsonObject {
        put("person_id", personId)
        profileId?.let { put("profile_id", it) }
    })
