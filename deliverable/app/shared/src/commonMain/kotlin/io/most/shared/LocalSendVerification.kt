package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Scaffold
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.MaterialTheme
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
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

private const val localSendVerificationType = "io.mux.localsend.verification-request"
internal fun Item.isHistoricalLocalSendVerification(): Boolean =
    !redacted && accountId.startsWith("localsend:") && msgType() == localSendVerificationType

private fun localSendVerificationParams(conversationId: Long, profileId: String) = buildJsonObject {
    put("conversation_id", conversationId)
    put("profile_id", profileId)
}

@Composable
internal fun LocalSendVerificationAction(onVerify: () -> Unit) {
    TextButton(onClick = onVerify, modifier = Modifier.padding(horizontal = 16.dp)) { Text("Verify device") }
}

@Serializable
private data class LocalSendTrustStatus(
    val alias: String = "",
    val saved: Boolean = false,
    @SerialName("comparison_token") val comparisonToken: String = "",
    @SerialName("local_fingerprint") val localFingerprint: String = "",
    @SerialName("peer_fingerprint") val peerFingerprint: String = "",
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun LocalSendVerificationSheet(api: Api, conversationId: Long, profileId: String, onDismiss: () -> Unit) {
    val scope = rememberCoroutineScope()
    var attempt by remember(api, conversationId, profileId) { mutableStateOf(0) }
    var marking by remember(api, conversationId, profileId) { mutableStateOf(false) }
    var marked by remember(api, conversationId, profileId) { mutableStateOf(false) }
    var error by remember(api, conversationId, profileId) { mutableStateOf<String?>(null) }
    val result = key(api, conversationId, profileId, attempt) {
        val observed by produceState<Result<LocalSendTrustStatus>?>(null) {
            // Give the sheet its initial frame before dispatching work to Core.
            withFrameNanos { }
            coroutineScope {
                val watchdog = launch {
                    delay(7_000)
                    value = Result.failure(IllegalStateException("The verification check did not finish. Try again"))
                }
                val outcome = try {
                    Result.success(api.client.request<LocalSendTrustStatus>(
                        "localsend.compare_device", localSendVerificationParams(conversationId, profileId),
                    ))
                } catch (exception: Exception) {
                    exception.rethrowCancellation()
                    Result.failure(exception)
                } finally {
                    watchdog.cancel()
                }
                if (value == null) value = outcome
            }
        }
        observed
    }
    val reviewed = result?.getOrNull()
    Scaffold(topBar = {
        TopAppBar(
            title = { Text(if (marked) "Device verified" else "Verify device") },
            navigationIcon = { if (!marking) BackIconButton(onDismiss) },
        )
    }) { padding ->
        Column(
            Modifier.padding(padding).fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (reviewed != null) {
                Text(reviewed.alias, style = MaterialTheme.typography.titleSmall)
                LocalSendFingerprintComparison(reviewed.localFingerprint, reviewed.peerFingerprint)
            } else if (result == null) {
                CircularProgressIndicator()
                Text("Checking the nearby device…")
            }
            val message = error ?: result?.exceptionOrNull()?.message
            message?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                when {
                    marked -> TextButton(onClick = onDismiss) { Text("Done") }
                    error != null || result?.isFailure == true -> TextButton(onClick = {
                        error = null
                        attempt++
                    }) { Text("Try again") }
                    reviewed != null -> TextButton(enabled = !marking, onClick = {
                        marking = true
                        scope.launch {
                            try {
                                api.client.call("localsend.mark_verified", buildJsonObject {
                                    put("conversation_id", conversationId)
                                    put("profile_id", profileId)
                                    put("alias", reviewed.alias)
                                    put("comparison_token", reviewed.comparisonToken)
                                })
                                marked = true
                            } catch (exception: Exception) {
                                exception.rethrowCancellation()
                                error = exception.message ?: "Could not mark this device verified"
                            } finally {
                                marking = false
                            }
                        }
                    }) { Text("Mark verified") }
                    else -> Unit
                }
                if (!marked) TextButton(enabled = !marking, onClick = onDismiss) { Text("Cancel") }
            }
        }
    }
}

@Composable
internal fun LocalSendTrustMenuItem(api: Api, conversationId: Long, onError: (String) -> Unit, dismiss: () -> Unit) {
    val profileId = LocalProfiles.current?.scopeId ?: EverythingProfileId
    val params = localSendVerificationParams(conversationId, profileId)
    val saved by produceState(false, api, conversationId, profileId) {
        value = try {
            api.client.request<LocalSendTrustStatus>("localsend.verification_trust", params).saved
        } catch (exception: Exception) {
            exception.rethrowCancellation()
            false
        }
    }
    val scope = rememberCoroutineScope()
    if (saved) DropdownMenuItem(text = { Text("Remove verification") }, onClick = {
        scope.launch {
            try {
                api.client.call("localsend.revoke_verification", params)
                dismiss()
            } catch (exception: Exception) {
                exception.rethrowCancellation()
                onError(exception.message ?: "Could not remove verification")
                dismiss()
            }
        }
    })
}

@Composable
internal fun HistoricalLocalSendVerification() {
    Surface(
        Modifier.widthIn(max = 300.dp),
        shape = MaterialTheme.shapes.large,
        color = MaterialTheme.colorScheme.surfaceVariant,
    ) {
        Text(
            "Historical verification request",
            modifier = Modifier.padding(horizontal = 12.dp, vertical = 8.dp),
            style = MaterialTheme.typography.bodyMedium,
        )
    }
}
