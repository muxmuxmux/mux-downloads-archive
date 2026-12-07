package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch

// Remote images in emails (email.md, Rendering): one prompt for a whole thread or person view.

/** Exact emails the user loaded once in each view, until the app restarts. */
object RemoteImagesSession {
    val loadedOnce = mutableStateMapOf<String, Set<Long>>()
}

/**
 * The remote-image state of one thread or person view: whether the user loaded them once here, an
 * approval counter that makes bubbles fetch again after "Always for this contact", and which emails
 * still have blocked images.
 */
class RemoteImagesScope(val viewKey: String) {
    var version by mutableIntStateOf(0)
        private set
    private val blocked = mutableStateMapOf<Long, Long?>()

    val blockedItems: Set<Long> get() = blocked.keys - RemoteImagesSession.loadedOnce[viewKey].orEmpty()

    val permanentSenderId: Long? get() = blockedItems.map { blocked[it] }.toSet().singleOrNull()

    fun setBlocked(itemId: Long, isBlocked: Boolean, senderId: Long? = null) {
        if (isBlocked) blocked[itemId] = senderId else blocked.remove(itemId)
    }

    fun loadsOnce(itemId: Long): Boolean = itemId in RemoteImagesSession.loadedOnce[viewKey].orEmpty()

    fun loadOnceHere(itemIds: Collection<Long>) {
        RemoteImagesSession.loadedOnce[viewKey] = RemoteImagesSession.loadedOnce[viewKey].orEmpty() + itemIds
    }

    fun approved() {
        EmailRenderCache.clearPrepared()
        blocked.clear()
        version++
    }
}

@Composable
fun rememberRemoteImages(viewKey: String): RemoteImagesScope = remember(viewKey) { RemoteImagesScope(viewKey) }

/**
 * The banner at the top of a timeline when any email in it has blocked remote images. "Load once"
 * covers the exact blocked emails on screen. Permanent approval requires a single verified sender.
 */
@Composable
fun EmailImagesBanner(api: Api, scope: RemoteImagesScope) {
    val blocked = scope.blockedItems
    if (blocked.isEmpty()) return
    val senderId = scope.permanentSenderId
    var error by remember(scope, senderId) { mutableStateOf<String?>(null) }
    val co = rememberCoroutineScope()
    Row(
        Modifier.fillMaxWidth().background(MaterialTheme.colorScheme.secondaryContainer).padding(horizontal = 12.dp, vertical = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(error ?: "Remote images are blocked", style = MaterialTheme.typography.labelMedium,
            color = if (error != null) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSecondaryContainer,
            modifier = Modifier.weight(1f))
        TextButton(onClick = {
            val items = blocked.toList()
            error = null
            scope.loadOnceHere(items)
            // The core remembers these emails, so a shop email's product pictures load for its order.
            co.launch { try { api.emailRemoteImagesOnce(items) } catch (e: Exception) { e.rethrowCancellation() } }
        }) { Text("Load once", style = MaterialTheme.typography.labelMedium) }
        if (senderId != null) TextButton(onClick = {
            val items = blocked.toList()
            co.launch {
                try {
                    api.emailRemoteImages(items, senderId)
                    scope.approved()
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    error = "Could not save remote image permission"
                }
            }
        }) { Text("Always for this contact", style = MaterialTheme.typography.labelMedium) }
    }
}
