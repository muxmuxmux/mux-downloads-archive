package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
internal data class SenderAvatar(val identityId: Long, val personId: Long = 0, val avatar: String = "", val name: String = "")

internal fun usesGroupSenderAvatar(item: Item): Boolean =
    !item.fromMe && item.kind == "message" && item.systemLine() == null

internal fun groupSenderIds(items: List<Item>): Set<Long> = items.asSequence()
    .filter { usesGroupSenderAvatar(it) || (!it.fromMe && it.kind == "github") }
    .mapNotNull { it.senderIdentityId?.takeIf { id -> id > 0 } }
    .toSet()

internal fun groupSenderNetwork(item: Item, network: String?): String =
    network?.takeIf { it.isNotBlank() } ?: item.accountId.substringBefore(':')

@Composable
internal fun rememberGroupSenderAvatars(api: Api, items: List<Item>, enabled: Boolean = true): Map<Long, SenderAvatar> {
    val ids = remember(items, enabled) { if (enabled) groupSenderIds(items) else emptySet() }
    var avatars by remember(api) { mutableStateOf(emptyMap<Long, SenderAvatar>()) }
    LaunchedEffect(api, ids) {
        if (ids.isEmpty()) {
            avatars = emptyMap()
            return@LaunchedEffect
        }
        val refresh = Channel<Unit>(Channel.CONFLATED).apply { trySend(Unit) }
        launch {
            api.client.events.collect { event ->
                val changed = event.changedAvatarPeople()
                if (event.isPeopleEvent() || (changed.isNotEmpty() && avatars.values.any { it.personId in changed })) {
                    refresh.trySend(Unit)
                }
            }
        }
        for (ignored in refresh) {
            try {
                avatars = api.client.request<List<SenderAvatar>>("person.sender_avatars", buildJsonObject {
                    put("identity_ids", JsonArray(ids.map { JsonPrimitive(it) }))
                }).associateBy { it.identityId }
            } catch (e: Exception) {
                e.rethrowCancellation()
            }
            delay(150)
        }
    }
    return if (enabled) avatars else emptyMap()
}

@Composable
internal fun SenderAvatarRow(
    api: Api,
    name: String,
    avatar: String,
    startsRun: Boolean = true,
    onOpen: (() -> Unit)? = null,
    content: @Composable () -> Unit,
) {
    val openPerson = if (onOpen != null) {
        Modifier.clickable(onClickLabel = "Open sender profile", onClick = onOpen)
    } else Modifier
    Row(Modifier.fillMaxWidth().padding(top = if (startsRun) 4.dp else 0.dp), verticalAlignment = Alignment.Top) {
        if (startsRun) {
            Box(openPerson) {
                Avatar(name, "", avatar, api, size = 32)
            }
        } else Spacer(Modifier.width(32.dp))
        Spacer(Modifier.width(8.dp))
        Column(Modifier.weight(1f)) {
            if (startsRun) Row(Modifier.fillMaxWidth().padding(start = 8.dp, bottom = 2.dp), verticalAlignment = Alignment.CenterVertically) {
                Text(name, style = MaterialTheme.typography.labelMedium, fontWeight = FontWeight.SemiBold,
                    color = MaterialTheme.colorScheme.primary, maxLines = 1, overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false).then(openPerson))
            }
            content()
        }
    }
}
