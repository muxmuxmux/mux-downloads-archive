package io.most.shared

import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.produceState
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
private data class ProfileAbout(
    val text: String = "",
    @SerialName("remaining_ms") val remainingMs: Long = 0,
)

@Composable
internal fun ProfileAboutLine(api: Api, personId: Long = 0, conversationId: Long = 0, refreshProvider: String? = null,
    centered: Boolean = false,
) {
    val profileId = LocalProfiles.current?.scopeId
    key(api, profileId, personId, conversationId) {
        val about by produceState("") {
            var expiry: Job? = null
            val refreshes = Channel<Unit>(Channel.CONFLATED)
            suspend fun refresh() {
                try {
                    val about = api.client.request<ProfileAbout>("person.profile_about", buildJsonObject {
                        if (personId != 0L) put("person_id", personId)
                        if (conversationId != 0L) put("conversation_id", conversationId)
                        if (profileId != null) put("profile_id", profileId)
                    })
                    expiry?.cancel()
                    value = about.text
                    expiry = if (about.remainingMs > 0) launch {
                        delay(about.remainingMs)
                        value = ""
                        refreshes.trySend(Unit)
                    } else null
                } catch (e: Exception) { e.rethrowCancellation() }
            }
            refreshes.trySend(Unit)
            launch {
                api.client.events.collect {
                    if (it.type() in setOf("profile.about.changed", "profiles.changed")) refreshes.trySend(Unit)
                }
            }
            for (signal in refreshes) refresh()
        }
        if (about.isNotBlank()) Text(about,
            style = if (centered) MaterialTheme.typography.bodyMedium else MaterialTheme.typography.labelSmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = if (centered) 2 else 1,
            textAlign = if (centered) TextAlign.Center else TextAlign.Start, overflow = TextOverflow.Ellipsis)
        if (refreshProvider != null) {
            val scope = rememberCoroutineScope()
            var loading by remember { mutableStateOf(false) }
            var failed by remember { mutableStateOf(false) }
            TextButton(enabled = !loading, onClick = {
                loading = true
                failed = false
                scope.launch {
                    try {
                        api.client.request<ProfileAbout>("person.profile_about.refresh", buildJsonObject {
                            put("conversation_id", conversationId)
                        })
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        failed = true
                    } finally {
                        loading = false
                    }
                }
            }) {
                Text(when {
                    loading -> "Loading $refreshProvider…"
                    failed -> "Retry $refreshProvider"
                    about.isBlank() -> "Load $refreshProvider"
                    else -> "Refresh $refreshProvider"
                })
            }
        }
    }
}
