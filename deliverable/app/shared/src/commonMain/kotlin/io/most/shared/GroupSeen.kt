package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
internal data class GroupReadPosition(
    val conversationId: Long,
    val itemId: Long,
    val identityId: Long,
    val network: String = "",
    val name: String = "",
    val avatar: String = "",
    val fallbackAvatar: String = "",
) {
    val label: String get() = name.ifBlank { "Reader" }
}

private suspend fun Api.groupReadPositions(
    conversationId: Long,
    exact: Boolean,
    profileId: String?,
    networks: List<String>,
    accountIds: List<String>,
): List<GroupReadPosition> = client.request("group.seen", buildJsonObject {
    put("conversation_id", conversationId)
    put("exact", exact)
    profileId?.let { put("profile_id", it) }
    putQuery(TimelineQuery(networks = networks, accountIds = accountIds))
})

/** Refresh read positions independently from the pages retained during scrollback. */
@Composable
internal fun rememberChatReadPositions(
    api: Api,
    groupId: Long? = null,
    groupSources: Set<Long> = emptySet(),
    exactGroup: Boolean = true,
    directSources: Set<Long> = emptySet(),
    networks: List<String> = emptyList(),
    accountIds: List<String> = emptyList(),
): List<GroupReadPosition> {
    val profiles = LocalProfiles.current
    val profileId = profiles?.scopeId
    val ready = profiles?.loaded != false
    val active = LocalScreenActive.current
    var positions by remember(api, groupId, groupSources, exactGroup, directSources, profileId, networks, accountIds, ready) {
        mutableStateOf<List<GroupReadPosition>>(emptyList())
    }
    LaunchedEffect(api, groupId, groupSources, exactGroup, directSources, profileId, networks, accountIds, ready, active) {
        if (!ready || !active || groupId == null && directSources.isEmpty()) return@LaunchedEffect
        val refresh = Channel<Unit>(Channel.CONFLATED)
        launch {
            api.client.events.collect { event ->
                when (event.type()) {
                    "group.seen_changed", "conversation.changed", "item.changed" -> {
                        val id = event.long("conversation_id") ?: (event["conversation"] as? JsonObject)?.long("id")
                        if (id != null && (id == groupId || id in groupSources || id in directSources)) refresh.trySend(Unit)
                    }
                    "person.avatars_changed", "account.removed", "profiles.changed", "core.ready" -> refresh.trySend(Unit)
                }
            }
        }
        refresh.trySend(Unit)
        for (ignored in refresh) {
            positions = try {
                when {
                    groupId != null -> api.groupReadPositions(groupId, exactGroup, profileId, networks, accountIds)
                    else -> api.client.request("chat.direct_seen", buildJsonObject {
                        put("conversation_ids", JsonArray(directSources.sorted().map(::JsonPrimitive)))
                        profileId?.let { put("profile_id", it) }
                    })
                }
            } catch (error: Exception) {
                error.rethrowCancellation()
                emptyList()
            }
            delay(250)
        }
    }
    return positions
}

/** Attach a photo receipt to the displayed album while retaining the native receipt's source. */
internal fun visibleChatReadPositions(
    positions: List<GroupReadPosition>, items: List<Item>, albums: AlbumIndex,
): Map<Long, List<GroupReadPosition>> {
    if (positions.isEmpty()) return emptyMap()
    val byId = items.associateBy { it.id }
    return positions.mapNotNull { pos ->
        val item = byId[pos.itemId] ?: return@mapNotNull null
        if (item.conversationId != pos.conversationId || item.kind != "message" || item.redacted || item.systemLine() != null) {
            return@mapNotNull null
        }
        albums.visibleRowId(item) to pos
    }.groupBy({ it.first }, { it.second }).mapValues { (_, readers) -> readers.distinctBy { it.conversationId to it.identityId } }
}

internal fun multiSendReadPositions(dispatch: PersonMultiSend, positions: List<GroupReadPosition>): List<GroupReadPosition> =
    positions.filter { pos ->
        dispatch.routes.any { route -> route.conversationId == pos.conversationId && pos.itemId in route.sourceItemIds }
    }.distinctBy { it.conversationId to it.identityId }

@Composable
internal fun SeenAvatarRow(api: Api, readers: List<GroupReadPosition>) {
    if (readers.isEmpty()) return
    var showReaders by remember { mutableStateOf(false) }
    val preview = readers.take(5)
    val overflow = readers.size - preview.size
    val description = if (overflow == 0) "Read by " + preview.joinToString { it.label } else "Read by ${readers.size} people"
    Row(
        Modifier.clickable(role = Role.Button, onClick = { showReaders = true })
            .semantics { contentDescription = description }
            .padding(end = 4.dp, top = 2.dp, bottom = 2.dp),
        horizontalArrangement = Arrangement.spacedBy(3.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        for (reader in preview) ReaderAvatar(api, reader, size = 20)
        if (overflow > 0) Text("+$overflow", style = MaterialTheme.typography.labelSmall, modifier = Modifier.padding(horizontal = 2.dp))
    }
    if (showReaders) AlertDialog(
        onDismissRequest = { showReaders = false },
        title = { Text("Read by") },
        text = {
            LazyColumn(Modifier.heightIn(max = 320.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                items(readers, key = { "${it.conversationId}:${it.identityId}" }) { reader ->
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                        ReaderAvatar(api, reader, size = 28)
                        Text(reader.label)
                    }
                }
            }
        },
        confirmButton = { TextButton(onClick = { showReaders = false }) { Text("Done") } },
    )
}


@Composable
private fun ReaderAvatar(api: Api, reader: GroupReadPosition, size: Int) {
    val image by key(api, reader.avatar, reader.fallbackAvatar, size) {
        produceState<ImageBitmap?>(null) { value = receiptAvatarBitmap(api, reader, size * 3) }
    }
    Avatar(reader.label, "", size = size, preview = image)
}

internal suspend fun receiptAvatarBitmap(api: Api, reader: GroupReadPosition, px: Int): ImageBitmap? {
    for (uri in listOf(reader.avatar, reader.fallbackAvatar).filter { it.isNotBlank() }.distinct()) {
        val image = try {
            avatarBitmap(api, uri, px)
        } catch (error: Exception) {
            error.rethrowCancellation()
            null
        }
        if (image != null && hasVisibleAvatarCrop(image)) return image
    }
    return null
}

/** Avatar renders a circular clip around a centered square crop. Preserve dark opaque pictures. */
internal fun hasVisibleAvatarCrop(image: ImageBitmap): Boolean = runCatching {
    val side = minOf(image.width, image.height)
    if (side <= 0) return@runCatching false
    val pixels = IntArray(side * side)
    image.readPixels(pixels, startX = (image.width - side) / 2, startY = (image.height - side) / 2,
        width = side, height = side)
    val doubledRadiusSquared = side.toLong() * side
    pixels.indices.any { index ->
        if (pixels[index] ushr 24 == 0) false
        else {
            val dx = 2L * (index % side) - side + 1
            val dy = 2L * (index / side) - side + 1
            dx * dx + dy * dy <= doubledRadiusSquared
        }
    }
}.getOrDefault(false)
