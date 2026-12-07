package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

const val KdePairRequestEvent = "mux.kdeconnect.pair_request"

@Serializable
internal data class KdePairRequest(
    @SerialName("request_id") val id: String,
    @SerialName("device_id") val device: String,
    val name: String,
    val key: String,
    @SerialName("expires_at") val expiresAt: Long,
    val state: String,
)

internal fun Item.kdePairRequest(): KdePairRequest? {
    if (redacted || fromMe || eventType != KdePairRequestEvent || !accountId.startsWith("kdeconnect:")) return null
    return runCatching { MostJson.decodeFromJsonElement<KdePairRequest>(requireNotNull(payload)) }.getOrNull()
        ?.takeIf { nativeId == "$accountId/pair/${it.id}" && it.id.isNotEmpty() && it.device.isNotEmpty() && it.key.matches(Regex("[A-F0-9]{8}")) }
}

internal fun kdePairMessageState(request: KdePairRequest, account: String, status: KdeConnectStatus?, now: Long): String = when {
    request.state in setOf("accepted", "declined", "expired") -> request.state
    request.state != "pending" || now >= request.expiresAt -> "expired"
    status == null -> "checking"
    status.running && status.account_id == account && status.devices.any {
        it.id == request.device && it.request_id == request.id && it.state == "requested_by_peer" && it.reachable
    } -> "pending"
    else -> "expired"
}

@Composable
internal fun KdePairRequestCard(api: Api, item: Item, request: KdePairRequest) {
    var live by remember(api, request.id) { mutableStateOf<KdeConnectStatus?>(null) }
    var expired by remember(request.id) { mutableStateOf(false) }
    var answer by remember(request.id) { mutableStateOf<String?>(null) }
    var busy by remember(request.id) { mutableStateOf(false) }
    var error by remember(request.id) { mutableStateOf<String?>(null) }
    val profile = LocalProfiles.current?.activeProfile?.id.orEmpty()
    val scope = rememberCoroutineScope()
    val unresolved = request.state == "pending" && answer == null && !expired
    LaunchedEffect(api, request.id, unresolved) {
        if (!unresolved || request.expiresAt <= nowMillis()) return@LaunchedEffect
        try {
            live = api.kdeconnectStatus()
        } catch (exception: Exception) { exception.rethrowCancellation() }
        api.client.events.collect { kdeconnectStateOf(it)?.let { status -> live = status } }
    }
    LaunchedEffect(request.id, unresolved) {
        if (unresolved) {
            delay((request.expiresAt - nowMillis()).coerceIn(0L, 30_000L))
            expired = true
        }
    }
    val state = answer ?: kdePairMessageState(request, item.accountId, live, if (expired) request.expiresAt else nowMillis())
    fun respond(choice: String) {
        if (busy || state != "pending") return
        busy = true
        error = null
        scope.launch {
            try {
                answer = api.client.request<String>("kdeconnect.pair.respond", buildJsonObject {
                    put("item_id", item.id)
                    put("conversation_id", item.conversationId)
                    put("profile_id", profile)
                    put("request_id", request.id)
                    put("answer", choice)
                })
            } catch (exception: Exception) {
                exception.rethrowCancellation()
                error = exception.message ?: "The pairing request could not be answered."
            } finally { busy = false }
        }
    }
    Surface(Modifier.widthIn(max = 300.dp), shape = MaterialTheme.shapes.medium, color = MaterialTheme.colorScheme.surfaceVariant) {
        Column(Modifier.padding(horizontal = 12.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("KDE Connect pairing request", style = MaterialTheme.typography.titleSmall)
            when (state) {
                "accepted" -> Text("Paired with ${request.name}", style = MaterialTheme.typography.bodyMedium)
                "declined" -> Text("Declined", style = MaterialTheme.typography.bodyMedium)
                "expired" -> Text("Request expired", style = MaterialTheme.typography.bodyMedium)
                "pending" -> {
                    Text("Check that ${request.name} shows the same verification key.", style = MaterialTheme.typography.bodyMedium)
                    Text(request.key, fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.titleMedium)
                    Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                        FilledTonalButton(enabled = !busy, onClick = { respond("accept") }) { Text("Accept") }
                        TextButton(enabled = !busy, onClick = { respond("decline") }) { Text("Decline") }
                    }
                }
            }
            if (state == "pending") error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
        }
    }
}
