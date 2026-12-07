package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
internal data class LocalSendChatState(
    val offer: LocalSendOffer? = null,
    val transfers: List<LocalSendTransfer> = emptyList(),
)

private fun chatParams(conversationId: Long, profileId: String, extra: JsonObjectBuilder.() -> Unit = {}) =
    buildJsonObject {
        put("conversation_id", conversationId)
        put("profile_id", profileId)
        extra()
    }

internal suspend fun Api.localsendCancel(conversationId: Long, profileId: String, transferId: String) {
    client.call("localsend.cancel", chatParams(conversationId, profileId) { put("transfer_id", transferId) })
}

@Composable
internal fun rememberLocalSendChatState(api: Api, conversationId: Long, profileId: String, active: Boolean): LocalSendChatState =
    key(api, conversationId, profileId, active) {
        val state by produceState(LocalSendChatState()) {
            if (!active) return@produceState
            suspend fun refresh() {
                value = try {
                    api.client.request("localsend.chat_state", chatParams(conversationId, profileId))
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    LocalSendChatState()
                }
            }
            refresh()
            api.client.events.collect { event ->
                if (event.type() in setOf("localsend.state", "profiles.changed", "core.ready") ||
                    localsendOfferOf(event)?.conversation_id == conversationId ||
                    localsendTransferOf(event)?.conversation_id == conversationId ||
                    value.offer?.id?.let { it == localsendOfferEndedOf(event) } == true
                ) refresh()
            }
        }
        state
    }

/** Incoming offers and PIN requests belong to the exact endpoint chat. */
@Composable
internal fun LocalSendChatControls(
    api: Api, conversationId: Long, profileId: String, state: LocalSendChatState, onError: (String) -> Unit,
) {
    val scope = rememberCoroutineScope()
    state.offer?.let { offer ->
        var answered by remember(offer.id, profileId) { mutableStateOf(false) }
        fun respond(accept: Boolean) {
            answered = true
            scope.launch {
                try {
                    api.client.call("localsend.respond", chatParams(conversationId, profileId) {
                        put("offer_id", offer.id)
                        put("accept", accept)
                    })
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    answered = false
                    onError(e.message ?: "Could not answer the LocalSend offer")
                }
            }
        }
        LocalSendControlCard {
            Text(offerTitle(offer), style = MaterialTheme.typography.titleSmall)
            Column(Modifier.heightIn(max = 160.dp).verticalScroll(rememberScrollState())) {
                if (!offer.text) Text("${offer.files.size} ${if (offer.files.size == 1) "file" else "files"} · ${byteSize(offer.size)}",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                for (line in offerLines(offer)) Text(line, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(top = 4.dp))
            }
            if (!offer.verified) Text("This device did not prove its identity.", style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
            Row {
                TextButton(enabled = !answered, onClick = { respond(true) }) { Text("Accept") }
                TextButton(enabled = !answered, onClick = { respond(false) }) { Text("Decline") }
            }
        }
    }
    state.transfers.firstOrNull { it.state == "pin_required" }?.let { transfer ->
        var pin by remember(transfer.id, transfer.pin_generation, profileId) { mutableStateOf("") }
        var submitted by remember(transfer.id, transfer.pin_generation, profileId) { mutableStateOf(false) }
        fun answer(cancel: Boolean) {
            val secret = pin
            pin = ""
            submitted = true
            scope.launch {
                try {
                    if (cancel) api.localsendCancel(conversationId, profileId, transfer.id)
                    else api.client.call("localsend.pin", chatParams(conversationId, profileId) {
                        put("transfer_id", transfer.id)
                        put("pin_generation", transfer.pin_generation)
                        put("pin", secret)
                    })
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    submitted = false
                    onError(e.message ?: "Could not answer the LocalSend PIN request")
                }
            }
        }
        LocalSendControlCard {
            Text("Enter the PIN shown on ${transfer.alias}", style = MaterialTheme.typography.titleSmall)
            if (transfer.wrong_pin) Text("That PIN was wrong.", color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
            OutlinedTextField(pin, { pin = it.take(32) }, enabled = !submitted, singleLine = true, label = { Text("PIN") },
                visualTransformation = PasswordVisualTransformation(), keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.NumberPassword))
            Row {
                TextButton(enabled = !submitted && pin.isNotBlank(), onClick = { answer(false) }) { Text("Send PIN") }
                TextButton(enabled = !submitted, onClick = { answer(true) }) { Text("Cancel transfer") }
            }
        }
    }
}

@Composable
private fun LocalSendControlCard(content: @Composable () -> Unit) {
    Surface(Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 4.dp),
        shape = MaterialTheme.shapes.medium, color = MaterialTheme.colorScheme.surfaceVariant) {
        Column(Modifier.padding(horizontal = 12.dp, vertical = 8.dp)) { content() }
    }
}
