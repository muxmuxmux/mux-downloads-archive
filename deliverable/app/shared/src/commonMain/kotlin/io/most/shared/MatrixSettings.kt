package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// A Matrix account's encryption (matrix.md "Verification and key backup").

@Serializable
data class MatrixEncryption(
    val deviceId: String = "",
    val fingerprint: String = "",
    val verified: Boolean = false,
    val secretStorage: Boolean = false,
    val backupVersion: String = "",
    val backupKeys: Int = 0,
)

@Serializable
data class MatrixRecovery(val verified: Boolean = false, val backupVersion: String = "", val backupKeys: Int = 0)

suspend fun Api.matrixEncryption(accountId: String): MatrixEncryption =
    client.request("account.matrix_encryption", buildJsonObject { put("account_id", accountId) })

suspend fun Api.matrixVerify(accountId: String, recoveryKey: String): MatrixRecovery =
    client.request("account.matrix_verify", buildJsonObject { put("account_id", accountId); put("recovery_key", recoveryKey) })

/** The lines the Encryption section shows for an account's state. */
fun matrixEncryptionLines(e: MatrixEncryption): List<String> = buildList {
    add(
        when {
            e.verified -> "This device is verified."
            e.secretStorage -> "This device is not verified yet. Enter your recovery key below."
            else -> "This device is not verified. The account has no secure backup to verify with; set it up in another Matrix app."
        },
    )
    if (e.deviceId.isNotBlank()) add("Device ID: ${e.deviceId}")
    if (e.fingerprint.isNotBlank()) add("Fingerprint: ${groupFingerprint(e.fingerprint)}")
    if (e.backupVersion.isNotBlank()) add("Key backup restored: ${e.backupKeys} ${if (e.backupKeys == 1) "key" else "keys"}")
}

/** A fingerprint in groups of four, as other Matrix apps show it. */
fun groupFingerprint(fp: String): String = fp.filterNot { it.isWhitespace() }.chunked(4).joinToString(" ")

/** What verifying did, in one line. */
fun matrixRecoveryMessage(r: MatrixRecovery): String = when {
    !r.verified -> "Not verified."
    r.backupKeys > 0 -> "Verified. Restored ${r.backupKeys} ${if (r.backupKeys == 1) "key" else "keys"} from the backup."
    r.backupVersion.isNotBlank() -> "Verified. The key backup held no keys."
    else -> "Verified. The account has no key backup."
}

/**
 * A Matrix account's Encryption section (login-and-health.md "Account settings"): its device, whether
 * it is verified and its key backup, with the recovery key field and Verify. The key is sent once
 * and never kept.
 */
@Composable
fun MatrixEncryptionSection(api: Api, accountId: String) {
    var info by remember { mutableStateOf<MatrixEncryption?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var done by remember { mutableStateOf<String?>(null) }
    var key by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api, accountId) {
        try {
            info = api.matrixEncryption(accountId)
            error = null
        } catch (e: Exception) {
            e.rethrowCancellation(); error = e.message
        }
    }
    Column(Modifier.fillMaxWidth()) {
        val i = info
        if (i == null && error == null) Text("Loading…", style = MaterialTheme.typography.bodySmall)
        i?.let { matrixEncryptionLines(it).forEach { line -> Text(line, style = MaterialTheme.typography.bodySmall) } }
        done?.let { Text(it, color = MaterialTheme.colorScheme.primary, style = MaterialTheme.typography.bodySmall) }
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
        if (i != null && i.secretStorage) {
            OutlinedTextField(key, { key = it }, singleLine = true, enabled = !busy,
                label = { Text("Recovery key or security phrase") },
                visualTransformation = PasswordVisualTransformation(),
                supportingText = { Text("Element calls it the Security Key. Used once, never stored.") },
                modifier = Modifier.fillMaxWidth().padding(top = 8.dp))
            OutlinedButton(enabled = key.isNotBlank() && !busy, onClick = {
                busy = true
                scope.launch {
                    try {
                        done = matrixRecoveryMessage(api.matrixVerify(accountId, key))
                        key = ""
                        error = null
                        info = api.matrixEncryption(accountId)
                    } catch (e: Exception) {
                        e.rethrowCancellation(); error = e.message
                    } finally {
                        busy = false
                    }
                }
            }, modifier = Modifier.fillMaxWidth()) { Text(if (busy) "Verifying…" else "Verify") }
        }
    }
}
