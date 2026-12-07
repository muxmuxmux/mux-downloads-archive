package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
data class BlastGroup(
    val id: Long,
    val name: String,
    val members: List<BroadcastPreviewRecipient> = emptyList(),
    val unseen: Int = 0,
    val lastTs: Long = 0,
    val preview: String = "",
    val memberCount: Int = members.size,
    val searchNetworks: List<String> = emptyList(),
    val avatarMembers: List<AvatarMember> = emptyList(),
)

internal fun BlastGroup.hasChangedMemberAvatar(ids: Set<Long>): Boolean =
    avatarMembers.any { it.personId in ids } || members.any { member -> member.personId?.let { it in ids } == true }

@Serializable
data class BlastMember(
    val threadId: String,
    val conversationId: Long? = null,
    val routeId: String? = null,
)

@Serializable
data class BlastPreview(
    val reviewId: String = "",
    val recipients: List<BroadcastPreviewRecipient> = emptyList(),
    val warnings: List<String> = emptyList(),
    val eligible: Int = 0,
    val estimatedSeconds: Int = 0,
    val availableTokens: List<String> = emptyList(),
    val canSend: Boolean = false,
)

@Serializable
data class BlastEntry(
    val kind: String,
    val ts: Long,
    val broadcast: Broadcast? = null,
    val item: Item? = null,
    val conversation: Conversation? = null,
    val quotedBroadcastId: Long? = null,
    val association: String = "",
) {
    val key: String get() = when (kind) {
        "send" -> "send:${broadcast?.id}"
        else -> "item:${item?.id}"
    }
}

/** The small quote context needed to open the original conversation ready for an explicit reply. */
@Serializable
data class BlastReply(
    val itemId: Long,
    val nativeId: String,
    val sender: String,
    val summary: String,
    val emailSubject: String? = null,
)

fun Item.blastReply(): BlastReply = BlastReply(
    id, nativeId, senderName, summary.take(500), if (kind == "email") emailPayload()?.subject.orEmpty() else null,
)

suspend fun Api.blasts(): List<BlastGroup> = client.request("blast.list")

suspend fun Api.blast(id: Long): BlastGroup =
    client.request("blast.get", buildJsonObject { put("id", id) })

suspend fun Api.saveBlast(id: Long?, name: String, members: Collection<BlastMember>, profileId: String? = null): BlastGroup =
    client.request("blast.save", buildJsonObject {
        id?.let { put("id", it) }
        profileId?.let { put("profile_id", it) }
        put("name", name)
        put("members", JsonArray(members.map { member ->
            buildJsonObject {
                put("thread_id", member.threadId)
                member.conversationId?.let { put("conversation_id", it) }
                member.routeId?.let { put("route_id", it) }
            }
        }))
    })

/** With a blank body, checks available fields and routes without creating a sendable review. */
suspend fun Api.previewBlast(id: Long, body: String, channels: Map<String, Long> = emptyMap()): BlastPreview =
    client.request("blast.preview", buildJsonObject {
        put("id", id)
        put("body", body)
        if (channels.isNotEmpty()) put("channels", JsonObject(channels.mapValues { JsonPrimitive(it.value) }))
    })

/** Invoke only from the Send action of the popup showing this exact review. */
suspend fun Api.sendReviewedBlast(id: Long, reviewId: String): Broadcast =
    client.request("blast.send", buildJsonObject { put("id", id); put("review_id", reviewId) })

suspend fun Api.retryBlast(id: Long, broadcastId: Long): Broadcast =
    client.request("blast.retry", buildJsonObject { put("id", id); put("broadcast_id", broadcastId) })

/** Retry the readiness check of a Blast route that needs attention, or cancel just that route. */
internal suspend fun Api.leaveBlastRouteAttention(id: Long, broadcastId: Long, recipientId: Long, recheck: Boolean) {
    client.call(if (recheck) "blast.recheck_route" else "blast.cancel_route", buildJsonObject {
        put("id", id)
        put("broadcast_id", broadcastId)
        put("recipient_id", recipientId)
    })
}

internal suspend fun Api.discardBlastFailure(id: Long, broadcastId: Long, recipientId: Long) {
    client.call("blast.discard_failed", buildJsonObject {
        put("id", id)
        put("broadcast_id", broadcastId)
        put("recipient_id", recipientId)
    })
}

suspend fun Api.blastTimeline(id: Long, beforeTs: Long = 0, limit: Int = 50): List<BlastEntry> =
    client.request("blast.timeline", buildJsonObject {
        put("id", id)
        if (beforeTs > 0) put("before_ts", beforeTs)
        put("limit", limit)
    })

suspend fun Api.readBlast(id: Long) {
    client.call("blast.read", buildJsonObject { put("id", id) })
}

@Serializable
internal data class BlastPersonalization(
    val availableTokens: List<String> = emptyList(),
    val example: BlastExample? = null,
)

@Serializable
internal data class BlastExample(val name: String, val text: String)

internal suspend fun Api.blastPersonalization(id: Long, body: String): BlastPersonalization =
    client.request("blast.preview", buildJsonObject {
        put("id", id)
        put("body", body)
        put("example_only", true)
    })

internal val inlineBlastTokens = listOf("greeting_name" to "Greeting", "recipient_name" to "Recipient", "network_name" to "Network")

internal fun blastReviewCanSend(review: BlastPreview): Boolean =
    review.canSend && review.reviewId.isNotBlank() && review.recipients.isNotEmpty() &&
        review.recipients.all { it.eligible && (it.conversationId > 0L || it.routeId.isNotBlank()) && it.text.isNotBlank() }

/** The source profile and network filters still belong to the underlying chats. */
internal fun showBlastsInHub(filter: HubFilter): Boolean =
    (filter.kinds.isEmpty() || "group" in filter.kinds) &&
        filter.networks.isEmpty() && filter.accountIds.isEmpty() && filter.labelIds.isEmpty() &&
        filter.repos.isEmpty() && filter.spaces.isEmpty() && filter.trackingTypes.isEmpty() &&
        !filter.mutedOnly && !filter.hasDraft && !filter.archivedOnly && !filter.snoozedOnly &&
        !filter.momentsOnly && !filter.pastOnly

@Composable
internal fun rememberBlastGroups(api: Api): List<BlastGroup> {
    var groups by remember(api) { mutableStateOf(emptyList<BlastGroup>()) }
    LaunchedEffect(api) {
        val refresh = Channel<Unit>(Channel.CONFLATED)
        launch {
            api.client.events.collect { event ->
                val ids = event.changedAvatarPeople()
                if (event.type() == "blast.changed" || event.type() == "core.ready" ||
                    (ids.isNotEmpty() && groups.any { it.hasChangedMemberAvatar(ids) })) refresh.trySend(Unit)
            }
        }
        refresh.trySend(Unit)
        for (ignored in refresh) {
            try {
                groups = api.blasts()
            } catch (e: Exception) {
                e.rethrowCancellation()
            }
            delay(350)
        }
    }
    return groups
}

/** Inserts local Blast rows by activity while keeping the hub's existing order for real threads. */
internal fun interleaveBlastThreads(threads: List<Thread>, blasts: Collection<BlastGroup>): List<Thread> {
    if (blasts.isEmpty()) return threads
    val pending = blasts.sortedWith(compareByDescending<BlastGroup> { it.lastTs }.thenByDescending { it.id }).map {
        Thread(id = "blast:${it.id}", kind = "blast", lastActivityTs = it.lastTs)
    }.iterator()
    return buildList {
        var next = if (pending.hasNext()) pending.next() else null
        for (thread in threads) {
            while (next != null && next.lastActivityTs > thread.lastActivityTs) {
                add(next)
                next = if (pending.hasNext()) pending.next() else null
            }
            add(thread)
        }
        next?.let { add(it) }
        for (row in pending) add(row)
    }
}

internal suspend fun Api.searchBlast(id: Long, query: TimelineQuery): List<BlastEntry> =
    client.request("blast.search", buildJsonObject { put("id", id); putQuery(query) })
