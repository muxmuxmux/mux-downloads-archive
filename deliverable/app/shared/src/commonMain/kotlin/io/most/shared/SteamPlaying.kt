package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
data class SteamPlayingContact(val personId: Long, val name: String, val avatar: String, val game: String) {
    val key: String get() = "steam-playing:$personId:$game"
    val label: String get() = if (game.isBlank()) "In game" else "Playing $game"
}

@Composable
internal fun rememberSteamPlaying(api: Api, profileId: String?, visible: Boolean): List<SteamPlayingContact> {
    // Until the core answers, the profile's strip snapshot (views.md "Opening the app").
    var contacts by remember(api, profileId, visible) {
        mutableStateOf(if (visible) StripSnapshot.entry(profileId, profilesLoaded = true, now = nowMillis())?.steam.orEmpty() else emptyList())
    }
    LaunchedEffect(api, profileId, visible) {
        if (!visible) return@LaunchedEffect
        val refresh = Channel<Unit>(Channel.CONFLATED)
        launch {
            api.client.events.collect {
                if (it.isPeopleEvent() || it.type() in setOf(
                    "steam.presence.changed", "account.changed", "directory.changed", "profiles.changed",
                )) refresh.trySend(Unit)
            }
        }
        refresh.trySend(Unit)
        var live = false
        for (update in refresh) {
            AppForeground.await() // no core reads while the app is in the background; one refresh on return
            try {
                contacts = api.client.request<List<SteamPlayingContact>>("steam.playing", buildJsonObject {
                    put("profile_id", profileId ?: EverythingProfileId)
                })
                live = true
                StripSnapshot.saveSteam(profileId, contacts, nowMillis())
            } catch (e: Exception) {
                e.rethrowCancellation()
                // A failed first answer keeps the snapshot; a later one clears, as before.
                if (live) contacts = emptyList()
            }
        }
    }
    return contacts
}
