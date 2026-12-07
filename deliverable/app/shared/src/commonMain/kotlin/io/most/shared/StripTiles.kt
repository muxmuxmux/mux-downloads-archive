package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.launch
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// The pin strip's tiers (views.md "Pinning"): pins, stories, statuses, online people, nearby.

/** A person a connected account currently reports as online (chat-networks.md "Contact presence"). */
@Serializable
data class OnlineContact(
    @SerialName("person_id") val personId: Long,
    val name: String = "",
    val avatar: String = "",
    val networks: List<String> = emptyList(),
) {
    val key: String get() = "online:$personId"
}

/** One tile of the pin strip after the pins, in strip order. */
internal sealed interface StripTile {
    val key: String

    data class Story(val entry: GraphStoryPerson) : StripTile {
        override val key: String get() = "story:${entry.stripId}"
    }

    data class Status(val entry: GraphStoryPerson) : StripTile {
        override val key: String get() = "status:${entry.stripId}"
    }

    data class Playing(val friend: SteamPlayingContact) : StripTile {
        override val key: String get() = friend.key
    }

    data class Online(val contact: OnlineContact) : StripTile {
        override val key: String get() = contact.key
    }

    data class Nearby(val endpoint: NearbyEndpoint) : StripTile {
        override val key: String get() = endpoint.key
    }
}

private val GraphStoryPerson.isStatus: Boolean get() = preview.status || preview.isFriendStatus

private val GraphStoryPerson.storyNetwork: String
    get() = preview.network.ifBlank { networks.firstOrNull().orEmpty() }

/**
 * Stories interleaved across networks, one tile per network in turn (views.md "Pinning"). Each
 * network's stories go newest first, and networks take turns in the order of their newest story.
 */
internal fun interleaveStories(stories: List<GraphStoryPerson>): List<GraphStoryPerson> {
    val newestFirst = compareByDescending<GraphStoryPerson> { it.preview.ts }.thenBy { it.groupId }.thenBy { it.person.id }
    val buckets = stories.groupBy { it.storyNetwork }.values
        .map { it.sortedWith(newestFirst) }
        .sortedWith(compareByDescending<List<GraphStoryPerson>> { it.first().preview.ts }.thenBy { it.first().storyNetwork })
    val out = ArrayList<GraphStoryPerson>(stories.size)
    var round = 0
    while (out.size < stories.size) {
        for (bucket in buckets) bucket.getOrNull(round)?.let(out::add)
        round++
    }
    return out
}

/**
 * The strip's tiles after the pins (views.md "Pinning"): new stories, statuses, online people,
 * nearby endpoints, then viewed stories last. A person appears once, in the first tier that has
 * them, and a pinned person has no extra tile, viewed or not.
 */
internal fun stripTiles(
    pins: List<Thread>,
    stories: List<GraphStoryPerson>,
    steamPlaying: List<SteamPlayingContact>,
    online: List<OnlineContact>,
    endpoints: List<NearbyEndpoint>,
): List<StripTile> {
    val pinnedScopes = pins.mapNotNull { it.personId ?: (-it.conversationId).takeIf { id -> id < 0 } }.toSet()
    val seen = pinnedScopes.toMutableSet()
    val unpinned = unpinnedStoryPeople(stories, pinnedScopes)
    val out = ArrayList<StripTile>()
    val (newStories, viewedStories) = unpinned.filter { !it.isStatus }.partition { it.unseenTs > 0 }
    interleaveStories(newStories).forEach { if (seen.add(it.stripId)) out += StripTile.Story(it) }
    unpinned.filter { it.isStatus }.sortedByDescending { it.preview.ts }
        .forEach { if (seen.add(it.stripId)) out += StripTile.Status(it) }
    // Viewed stories go last; hold their people so a later tier does not take them.
    val viewed = interleaveStories(viewedStories).filter { seen.add(it.stripId) }
    steamPlaying.forEach { if (seen.add(it.personId)) out += StripTile.Playing(it) }
    online.forEach { if (seen.add(it.personId)) out += StripTile.Online(it) }
    nearbyEndpointTiles(endpoints, pins).forEach { out += StripTile.Nearby(it) }
    viewed.forEach { out += StripTile.Story(it) }
    return out
}

@Composable
internal fun rememberOnlinePeople(api: Api, profileId: String?, visible: Boolean): List<OnlineContact> {
    var contacts by remember(api, profileId, visible) { mutableStateOf(emptyList<OnlineContact>()) }
    LaunchedEffect(api, profileId, visible) {
        if (!visible) return@LaunchedEffect
        val refresh = Channel<Unit>(Channel.CONFLATED)
        launch {
            api.client.events.collect {
                if (it.isPeopleEvent() || it.type() in setOf(
                    "presence.changed", "profile.about.changed", "steam.presence.changed",
                    "account.changed", "profiles.changed",
                )) refresh.trySend(Unit)
            }
        }
        refresh.trySend(Unit)
        for (update in refresh) {
            AppForeground.await() // no core reads while the app is in the background; one refresh on return
            contacts = try {
                api.client.request<List<OnlineContact>>("presence.online", buildJsonObject {
                    put("profile_id", profileId ?: EverythingProfileId)
                })
            } catch (e: Exception) {
                e.rethrowCancellation()
                emptyList()
            }
        }
    }
    return contacts
}
