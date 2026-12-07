package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.Channel.Factory.CONFLATED
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Profiles (views.md "Profiles"): the model, the API and the active profile the hub is scoped to.

const val GlobalProfileId = "global"
const val EverythingProfileId = "everything"

@Serializable
data class ProfileWindow(val days: List<Int> = emptyList(), val start: String = "09:00", val end: String = "17:00")

@Serializable
data class ProfileMember(
    val key: String = "",
    val mode: String = "",
    val addedTs: Long = 0,
    val threadId: String = "",
    val personId: Long = 0,
    val accountId: String = "",
    /** owner/name (or owner/ *) of a GitHub repository member, whose account is [accountId]. */
    val repo: String = "",
)

@Serializable
data class Profile(
    val id: String,
    val name: String = "",
    val icon: String = "",
    val color: String = "",
    val position: Int = 0,
    val notify: String = "on",
    val mutedUntil: Long = 0,
    val schedule: List<ProfileWindow> = emptyList(),
    val outside: String = "mute",
    val members: List<ProfileMember> = emptyList(),
    val unreadThreads: Int = 0,
) {
    val builtin: Boolean get() = id == GlobalProfileId
    val accountIds: List<String> get() = members.filter { it.mode == "include" && it.accountId.isNotEmpty() && it.repo.isEmpty() }.map { it.accountId }
    /** The repository members (github.md "Repositories"). */
    val repoMembers: List<ProfileMember> get() = members.filter { it.mode == "include" && it.repo.isNotEmpty() }
    val personIds: List<Long> get() = members.filter { it.mode == "include" && it.personId != 0L && it.accountId.isEmpty() }.map { it.personId }.distinct()
}

@Serializable
data class QuietHours(val windows: List<ProfileWindow> = emptyList(), val mode: String = "silent")

@Serializable
data class ProfileList(val profiles: List<Profile> = emptyList(), val everythingUnread: Int = 0, val quiet: QuietHours = QuietHours())

@Serializable
data class OtherClaim(val profileId: String = "", val byAccount: Boolean = false, val byPerson: Boolean = false, val accountIds: List<String> = emptyList(),
    val byRepo: Boolean = false, val repos: List<String> = emptyList(),
    /** The member keys of the claim: "acct:<account>" or "repo:<account>/<owner>/<name or *>". */
    val scopes: List<String> = emptyList())

@Serializable
data class ProfileMatch(
    val threadId: String,
    val kind: String = "",
    val personId: Long? = null,
    val title: String = "",
    val avatar: String = "",
    val reason: String = "",
    val accountIds: List<String> = emptyList(),
    val networks: List<String> = emptyList(),
    val assigned: Boolean = false,
    val excluded: Boolean = false,
    val ambiguous: Boolean = false,
    val others: List<OtherClaim> = emptyList(),
    /** The repositories that bring the thread in ("owner/name"). */
    val repos: List<String> = emptyList(),
    /** The member keys that bring the thread in (see [OtherClaim.scopes]). */
    val scopes: List<String> = emptyList(),
    /** A person member brings the thread in. */
    val byPerson: Boolean = false,
    /** Profiles whose broader account or organization member this profile's more specific one beats. */
    val outranks: List<String> = emptyList(),
)

@Serializable
data class ProfileClaim(val profileId: String = "", val byAccount: Boolean = false, val byPerson: Boolean = false)

@Serializable
data class ThreadProfiles(
    val assigned: String = "",
    val profiles: List<String> = emptyList(),
    val claims: List<ProfileClaim> = emptyList(),
    val excluded: List<String> = emptyList(),
)

private fun windowsJson(ws: List<ProfileWindow>) = JsonArray(ws.map { w ->
    buildJsonObject {
        put("days", JsonArray(w.days.map { JsonPrimitive(it) })); put("start", w.start); put("end", w.end)
    }
})

suspend fun Api.profiles(): ProfileList = client.request("profiles.list")

suspend fun Api.createProfile(name: String, icon: String, color: String): Profile =
    client.request("profiles.create", buildJsonObject { put("name", name); put("icon", icon); put("color", color) })

/** Saves a profile's name, look and notification settings. */
suspend fun Api.updateProfile(p: Profile): Profile =
    client.request("profiles.update", buildJsonObject {
        put("id", p.id); put("name", p.name); put("icon", p.icon); put("color", p.color)
        put("notify", p.notify); put("muted_until", p.mutedUntil); put("outside", p.outside)
        put("schedule", windowsJson(p.schedule))
    })

suspend fun Api.deleteProfile(id: String) {
    client.call("profiles.delete", buildJsonObject { put("id", id) })
}

suspend fun Api.reorderProfiles(ids: List<String>) {
    client.call("profiles.reorder", buildJsonObject { put("ids", JsonArray(ids.map { JsonPrimitive(it) })) })
}

suspend fun Api.setProfileAccount(profileId: String, accountId: String, member: Boolean) {
    client.call("profiles.set_account", buildJsonObject { put("profile_id", profileId); put("account_id", accountId); put("member", member) })
}

suspend fun Api.setProfilePerson(profileId: String, personId: Long, member: Boolean) {
    client.call("profiles.set_person", buildJsonObject { put("profile_id", profileId); put("person_id", personId); put("member", member) })
}

/** Assigns a thread to a profile; an empty profile returns it to automatic. */
suspend fun Api.assignThread(threadId: String, profileId: String) {
    client.call("profiles.assign", buildJsonObject { put("thread_id", threadId); put("profile_id", profileId) })
}

suspend fun Api.excludeThread(threadId: String, profileId: String, excluded: Boolean) {
    client.call("profiles.exclude", buildJsonObject { put("thread_id", threadId); put("profile_id", profileId); put("excluded", excluded) })
}

suspend fun Api.profilesOfThread(threadId: String): ThreadProfiles =
    client.request("profiles.of_thread", buildJsonObject { put("thread_id", threadId) })

suspend fun Api.profileMatches(profileId: String): List<ProfileMatch> =
    client.request("profiles.matches", buildJsonObject { put("profile_id", profileId) })

suspend fun Api.setQuietHours(q: QuietHours) {
    client.call("profiles.set_quiet", buildJsonObject { put("mode", q.mode); put("windows", windowsJson(q.windows)) })
}

const val ActiveProfilePref = "profile.active"

/**
 * The profiles and the active one (views.md "Switching profile"). The hub, the rail, search and the
 * Archived filter read [scope]; the switcher and the swipe change [active].
 */
class ProfileState(private val api: Api, private val scope: CoroutineScope) {
    var profiles by mutableStateOf<List<Profile>>(emptyList())
        private set
    var everythingUnread by mutableStateOf(0)
        private set
    var quiet by mutableStateOf(QuietHours())
        private set
    /** "global", a custom profile's ID, or "everything". */
    var active by mutableStateOf(GlobalProfileId)
        private set
    /** Counts the user's profile switches; per-profile lists scroll to the top on each (views.md "Switching profile"). */
    var switches by mutableIntStateOf(0)
        private set
    var loaded by mutableStateOf(false)
        private set
    /** Opens Edit profiles… (null) or one profile's editor; set by the app's navigation. */
    var onEditProfiles: (profileId: String?) -> Unit = {}

    val custom: List<Profile> get() = profiles.filter { !it.builtin }
    val global: Profile get() = profiles.firstOrNull { it.builtin } ?: Profile(GlobalProfileId, "Global", "global")

    /** The profile the hub is scoped to, or null for no scope (All, or no custom profile). */
    val scopeId: String? get() = if (custom.isEmpty() || active == EverythingProfileId) null else active

    fun profile(id: String): Profile? = profiles.firstOrNull { it.id == id }

    val everything: Profile
        get() = Profile(EverythingProfileId, "All", EverythingProfileId, unreadThreads = everythingUnread)

    /** What the compact switcher shows. */
    val activeProfile: Profile
        get() = if (active == EverythingProfileId) everything else profile(active) ?: global

    suspend fun load() {
        val list = api.profiles()
        profiles = list.profiles
        everythingUnread = list.everythingUnread
        quiet = list.quiet
        // The remembered profile is read once; afterwards the switcher owns it.
        val want = if (loaded) active
        else (runCatching { api.prefs()[ActiveProfilePref] }.getOrNull() ?: "").ifBlank { GlobalProfileId }
        // A deleted profile falls back to Global (views.md).
        active = if (want == EverythingProfileId || profiles.any { it.id == want }) want else GlobalProfileId
        loaded = true
    }

    fun select(id: String) {
        if (id == active) return
        active = id
        switches++
        scope.launch {
            try { api.setPref(key = ActiveProfilePref, value = if (id == GlobalProfileId) "" else id) }
            catch (e: Exception) { e.rethrowCancellation() }
        }
    }

    /** The swipe cycle: Global, then the custom profiles in order, wrapping; All goes to Global. */
    fun cycle(direction: Int) {
        val order = listOf(GlobalProfileId) + custom.map { it.id }
        if (order.size < 2) return
        val i = order.indexOf(active)
        val next = if (i < 0) order.first() else order[(i + direction).mod(order.size)]
        select(next)
    }

    /** The profile a swipe in [direction] would switch to. */
    fun peek(direction: Int): Profile {
        val order = listOf(GlobalProfileId) + custom.map { it.id }
        val i = order.indexOf(active)
        val id = if (i < 0) order.first() else order[(i + direction).mod(order.size)]
        return profile(id) ?: global
    }

    fun refresh() {
        scope.launch { try { load() } catch (e: Exception) { e.rethrowCancellation() } }
    }
}

/** The app's profile state, for screens that scope to the active profile. Null in previews and tests. */
val LocalProfiles = staticCompositionLocalOf<ProfileState?> { null }

@Composable
fun rememberProfileState(api: Api): ProfileState {
    val scope = rememberCoroutineScope()
    val state = remember(api) { ProfileState(api, scope) }
    LaunchedEffect(state) {
        val refresh = Channel<Unit>(CONFLATED)
        launch {
            api.client.events.collect { evt ->
                if (evt.type() == "profiles.changed" || evt.type() in HubEvents) refresh.trySend(Unit)
            }
        }
        refresh.trySend(Unit)
        refresh.receiveAsFlow().collect {
            AppForeground.await() // no core reads while the app is in the background; one refresh on return
            try { state.load() } catch (e: Exception) { e.rethrowCancellation() }
            delay(1000) // the badges need not follow every synced message
        }
    }
    return state
}

/** A hub filter scoped to the active profile. */
fun HubFilter.inProfile(profiles: ProfileState?): HubFilter = copy(profileId = profiles?.scopeId)

/**
 * A list position that starts at the top again each time [revision] changes, such as on a profile
 * switch (views.md "Switching profile"). It also holds inside a lazy item that restores saved state.
 */
@Composable
internal fun rememberScopedListState(revision: Int): LazyListState = key(revision) { rememberLazyListState() }
