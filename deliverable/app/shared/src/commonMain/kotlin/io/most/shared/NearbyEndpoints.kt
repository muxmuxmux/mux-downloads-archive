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
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
data class NearbyEndpoint(
    val network: String,
    val accountId: String,
    val id: String,
    val label: String,
    val conversationId: Long = 0,
) {
    val key: String get() = "nearby:$network:${accountId.length}:$accountId:$id"
}

internal val nearbyEndpointNetworks = setOf("bitchat", "bonjour", "localsend", "kdeconnect")

private val nearbyEndpointEvents = setOf(
    "bitchat.state", "localsend.state", "localsend.devices", "kdeconnect.state", "nearby.visible", "nearby.endpoints_changed", "profiles.changed",
)

internal suspend fun Api.openNearbyEndpoint(profileId: String?, endpoint: NearbyEndpoint): Conversation =
    client.request("nearby.endpoint.open", buildJsonObject {
        put("profile_id", profileId ?: EverythingProfileId)
        put("network", endpoint.network)
        put("account_id", endpoint.accountId)
        put("id", endpoint.id)
    })

@Composable
internal fun rememberNearbyEndpoints(api: Api, profileId: String?, visible: Boolean): List<NearbyEndpoint> {
    var endpoints by remember(api, profileId, visible) { mutableStateOf(emptyList<NearbyEndpoint>()) }
    LaunchedEffect(api, profileId, visible) {
        if (!visible) return@LaunchedEffect
        val refresh = Channel<Unit>(Channel.CONFLATED)
        launch { api.client.events.collect { if (it.type() in nearbyEndpointEvents) refresh.trySend(Unit) } }
        // LocalSend and Bonjour can expire cached discovery without publishing an event.
        // Reading the connector's snapshot never calls the discovery or refresh operation.
        launch {
            while (true) {
                delay(15_000)
                refresh.trySend(Unit)
            }
        }
        refresh.trySend(Unit)
        for (update in refresh) {
            AppForeground.await() // no core reads while the app is in the background; one refresh on return
            endpoints = try {
                api.client.request<List<NearbyEndpoint>>("nearby.endpoints", buildJsonObject {
                    put("profile_id", profileId ?: EverythingProfileId)
                })
            } catch (e: Exception) {
                e.rethrowCancellation()
                emptyList()
            }
        }
    }
    return endpoints
}

internal fun nearbyEndpointTiles(endpoints: List<NearbyEndpoint>, pins: List<Thread>): List<NearbyEndpoint> {
    val pinConversations = pins.flatMap { it.conversationIds + it.conversationId }.toSet()
    return endpoints.filter { it.conversationId == 0L || it.conversationId !in pinConversations }
        .distinctBy { it.key }
}
