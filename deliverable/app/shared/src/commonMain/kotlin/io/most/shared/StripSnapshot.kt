package io.most.shared

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.Channel.Factory.CONFLATED
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlin.concurrent.Volatile

/**
 * The last pin strip shown, per mux profile, so that opening the app draws the stories and statuses
 * at once while the core answers (views.md "Opening the app"). It keeps what the strip shows (the
 * person's name and avatar reference, network badges, ring state, preview or status text) and no
 * story media. Online presence is never kept: the online tier is live only.
 */
object StripSnapshot {
    /** One profile's strip. [storiesAt] and [steamAt] are when each part last came from the core. */
    @Serializable
    data class Entry(
        val stories: List<GraphStoryPerson> = emptyList(),
        val storiesAt: Long = 0,
        val steam: List<SteamPlayingContact> = emptyList(),
        val steamAt: Long = 0,
    )

    /** Every profile's strip, and [last], the profile whose strip was shown last. */
    @Serializable
    data class Saved(val profiles: Map<String, Entry> = emptyMap(), val last: String = "")

    /** Reads and writes the snapshot file; set by the platform. Null keeps it in memory only. */
    @Volatile
    var storage: HubSnapshot.Storage? = null

    /** Every profile's snapshot, once loaded; observable from composition. */
    var saved by mutableStateOf<Saved?>(null)
        private set

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    private val pending = Channel<Saved>(CONFLATED)
    @Volatile
    private var started = false

    /** Loads the file in the background at process start, so it is ready before the first frame. */
    fun preload() {
        if (started) return
        started = true
        scope.launch {
            val text = runCatching { storage?.read() }.getOrNull()
            val loaded = text?.let { runCatching { MostJson.decodeFromString(Saved.serializer(), it) }.getOrNull() }
            if (saved == null && loaded != null) saved = loaded
            for (s in pending) {
                runCatching { storage?.write(MostJson.encodeToString(Saved.serializer(), s)) }
                delay(WRITE_INTERVAL_MS)
            }
        }
    }

    /**
     * The profile's snapshot, pruned for [now]; null when there is none. Before the profiles load,
     * [profilesLoaded] false, the active profile is unknown, so it is the profile shown last.
     */
    fun entry(profileId: String?, profilesLoaded: Boolean, now: Long): Entry? =
        saved?.let { snapshotFor(it, if (profilesLoaded) stripProfileKey(profileId) else it.last, now) }

    /** Records the stories and statuses the core just answered for the profile. */
    fun saveStories(profileId: String?, stories: List<GraphStoryPerson>, now: Long) =
        update(profileId) { it.copy(stories = stories.map(::stripOnly), storiesAt = now) }

    /** Records the Steam game activity the core just answered for the profile. */
    fun saveSteam(profileId: String?, steam: List<SteamPlayingContact>, now: Long) =
        update(profileId) { it.copy(steam = steam, steamAt = now) }

    /** Removes a person hidden from Graph from every profile's snapshot (views.md "Opening the app"). */
    fun forgetPerson(personId: Long) {
        val current = saved ?: return
        commit(withoutPerson(current, personId))
    }

    private fun update(profileId: String?, change: (Entry) -> Entry) {
        val current = saved ?: Saved()
        val key = stripProfileKey(profileId)
        commit(current.copy(profiles = current.profiles + (key to change(current.profiles[key] ?: Entry())), last = key))
    }

    private fun commit(s: Saved) {
        saved = s
        pending.trySend(s)
    }

    private const val WRITE_INTERVAL_MS = 5_000L
}

/** How old a snapshot's Steam game activity may be and still show. */
internal const val StripSteamMaxAgeMs = 15 * 60 * 1000L

internal fun stripProfileKey(profileId: String?): String = profileId ?: EverythingProfileId

/** Only what the strip draws: no viewed-elsewhere data beyond the ring and preview. */
private fun stripOnly(p: GraphStoryPerson): GraphStoryPerson =
    p.copy(person = GraphPerson(p.person.id, p.person.name, p.person.avatar))

/**
 * The snapshot of the profile keyed [profileKey] at [now]: only that profile's entry, with expired stories dropped (the
 * same rule as the live strip, [storyStripPeople]) and Steam activity older than
 * [StripSteamMaxAgeMs] dropped.
 */
internal fun snapshotFor(saved: StripSnapshot.Saved, profileKey: String, now: Long): StripSnapshot.Entry? {
    val e = saved.profiles[profileKey] ?: return null
    return e.copy(
        stories = storyStripPeople(e.stories, now, unfiltered = true, searching = false, selecting = false),
        steam = if (now - e.steamAt in 0..StripSteamMaxAgeMs) e.steam else emptyList(),
    )
}

internal fun withoutPerson(saved: StripSnapshot.Saved, personId: Long): StripSnapshot.Saved =
    saved.copy(profiles = saved.profiles.mapValues { (_, e) ->
        e.copy(stories = e.stories.filterNot { it.groupId == 0L && it.person.id == personId },
            steam = e.steam.filterNot { it.personId == personId })
    })
