package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Checkbox
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
internal data class EncryptedHistoryProgress(
    val supported: Boolean = false,
    val connected: Boolean = true,
    val active: Boolean = false,
    val paused: Boolean = false,
    val total: Int = 0,
    val done: Int = 0,
    val messages: Int = 0,
    val status: String = "",
    val enrolled: Boolean = false,
)

@Serializable
internal data class EncryptedHistoryStatus(
    val enrolled: Boolean = false,
    val pending: Boolean = false,
    val has_backup: Boolean = false,
    val attempts_remaining: Int? = null,
)

@Serializable
internal data class EncryptedHistoryAttempt(
    val accepted: Boolean = false,
    val needs_confirm: Boolean = false,
    val attempts_remaining: Int? = null,
    val total: Int = 0,
)

/** Attempts left at or below which Restore needs "I understand history may be lost" (safety.md). */
internal const val EncryptedHistoryConfirmAt = 2

internal fun messengerHistoryEligible(account: Account): Boolean =
    account.network == "messenger" && !account.importedPlaceholder && account.loginId.isNotBlank()

internal fun editMessengerPIN(previous: String, edited: String): String =
    when {
        edited.length > 6 -> ""
        edited.all { it in '0'..'9' } -> edited
        else -> previous
    }

private fun messengerHistoryError(error: Exception, fallback: String): String = when ((error as? CoreError)?.code) {
    "messenger_history_offline" -> "Reconnect your Messenger account to check its Secure Storage PIN backup."
    "messenger_history_status_failed" -> "Could not check the Messenger PIN backup. No PIN attempt was sent."
    "messenger_history_no_pin_backup" -> "Messenger reports no Secure Storage PIN backup for this account."
    "messenger_history_pending" -> "Messenger hasn't confirmed history setup for this device yet."
    "messenger_history_running" -> "A PIN attempt is already running. Check backup status when it finishes."
    else -> fallback
}

internal fun encryptedHistorySummary(p: EncryptedHistoryProgress): String = when {
    !p.supported -> "PIN restore is unavailable for this account on this device"
    !p.connected && !p.active -> "Reconnect your Messenger account to check its Secure Storage PIN backup"
    p.active && p.paused -> "Paused · ${p.done} of ${p.total} chats · ${p.messages} messages"
    p.active -> "${p.done} of ${p.total} chats · ${p.messages} messages restored"
    p.status.isNotBlank() -> p.status
    p.enrolled -> "This device is enrolled in your Messenger backup"
    else -> "Bring back older end-to-end encrypted chats with your PIN"
}

/** Whether Restore may send an attempt: six digits, attempts left, and the risk confirmed when few remain. */
internal fun encryptedHistoryCanAttempt(pin: String, attempts: Int?, confirmed: Boolean): Boolean =
    pin.length == 6 && pin.all { it in '0'..'9' } && (attempts == null || attempts > 0) &&
        (attempts == null || attempts > EncryptedHistoryConfirmAt || confirmed)

/** Messenger account settings: Restore encrypted chat history (chat-networks.md "Messenger encrypted history"). */
@Composable
internal fun MessengerHistoryControls(api: Api, account: Account) {
    if (!messengerHistoryEligible(account)) return
    var progress by remember(account.id) { mutableStateOf<EncryptedHistoryProgress?>(null) }
    var open by remember(account.id) { mutableStateOf(false) }
    var error by remember(account.id) { mutableStateOf("") }
    val scope = rememberCoroutineScope()
    suspend fun refresh() {
        try {
            progress = api.client.request("messenger_history.progress", buildJsonObject { put("account_id", account.id) })
            error = ""
        } catch (e: Exception) {
            e.rethrowCancellation()
            progress = null
            error = "Could not check encrypted history on this device."
        }
    }
    LaunchedEffect(api, account.id) {
        refresh()
        api.client.events.collect {
            when (it.type()) {
                "account.changed", "account.removed", "network.changed", "core.ready", "messenger_history.changed" -> refresh()
            }
        }
    }
    val p = progress
    SettingsRow("Restore encrypted chat history",
        summary = p?.let(::encryptedHistorySummary) ?: error.ifBlank { "Checking restore status…" },
        onClick = when {
            p == null && error.isNotBlank() -> ({ scope.launch { refresh() } })
            p?.supported == true && p.connected && !p.active -> ({ open = true })
            else -> null
        })
    if (p == null) return
    if (p.active) {
        TextButton(onClick = {
            scope.launch {
                try {
                    api.client.call(if (p.paused) "messenger_history.resume" else "messenger_history.pause",
                        buildJsonObject { put("account_id", account.id) })
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    error = "Could not change encrypted history progress."
                }
            }
        }) { Text(if (p.paused) "Resume" else "Stop") }
    }
    if (error.isNotBlank()) Text(error, color = MaterialTheme.colorScheme.error)
    if (open) RestoreEncryptedHistoryDialog(api, account.id) { open = false }
}

@Composable
private fun RestoreEncryptedHistoryDialog(api: Api, accountId: String, onDismiss: () -> Unit) {
    var status by remember { mutableStateOf<EncryptedHistoryStatus?>(null) }
    var pin by remember { mutableStateOf("") }
    var confirmed by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    var message by remember { mutableStateOf("") }
    var check by remember { mutableStateOf(0) }
    val scope = rememberCoroutineScope()
    fun close() {
        pin = ""
        onDismiss()
    }
    LaunchedEffect(api, accountId, check) {
        message = ""
        try {
            status = api.client.request("messenger_history.status", buildJsonObject { put("account_id", accountId) })
        } catch (e: Exception) {
            e.rethrowCancellation()
            message = messengerHistoryError(e, "Could not check this Messenger PIN backup.")
        }
    }
    fun attempt() {
        val backup = status ?: return
        if (busy || backup.enrolled || backup.pending || !backup.has_backup ||
            !encryptedHistoryCanAttempt(pin, backup.attempts_remaining, confirmed)) return
        // One tap, one attempt. Clear the field before the request leaves.
        val entered = pin
        val acknowledged = confirmed
        pin = ""
        busy = true
        message = ""
        scope.launch {
            try {
                val result: EncryptedHistoryAttempt = api.client.request("messenger_history.restore", buildJsonObject {
                    put("account_id", accountId)
                    put("pin", entered)
                    put("confirm_risk", acknowledged)
                })
                if (result.accepted) {
                    close()
                } else {
                    status = status?.copy(attempts_remaining = result.attempts_remaining)
                    confirmed = false
                    message = when {
                        result.needs_confirm -> "Messenger reports fewer attempts left. Confirm the risk before trying again."
                        result.attempts_remaining != null && result.attempts_remaining <= 0 -> ""
                        else -> result.attempts_remaining?.let { "Messenger didn't accept that PIN. $it attempts left." }
                            ?: "Messenger didn't accept that PIN."
                    }
                }
            } catch (e: Exception) {
                e.rethrowCancellation()
                status = null
                confirmed = false
                message = messengerHistoryError(e, "Messenger did not confirm the outcome. Check backup status before trying another PIN.")
            } finally {
                busy = false
            }
        }
    }
    fun startEnrolled() {
        busy = true
        scope.launch {
            try {
                api.client.call("messenger_history.start", buildJsonObject { put("account_id", accountId) })
                close()
            } catch (e: Exception) {
                e.rethrowCancellation()
                message = "Could not start restoring encrypted history."
            } finally {
                busy = false
            }
        }
    }
    val s = status
    val attempts = s?.attempts_remaining
    AlertDialog(
        onDismissRequest = { if (!busy) close() },
        title = { Text("Restore encrypted chat history") },
        text = {
            Column {
                when {
                    s == null && message.isBlank() -> Text("Checking your Messenger backup…")
                    s == null -> Unit
                    s.enrolled -> Text("This device is already enrolled in your Messenger backup. Restore your encrypted chats now?")
                    s.pending -> Text("Messenger hasn't confirmed history setup for this device yet.")
                    !s.has_backup -> Text("Messenger reports no Secure Storage PIN backup for this account.")
                    attempts != null && attempts <= 0 ->
                        Text("Messenger reports no PIN attempts left. Reset your PIN in Messenger on a device where your chats are available.")
                    else -> {
                        Text("Enter your six-digit Messenger Secure Storage PIN. mux never stores it.")
                        Text("Use Messenger for a 40-character recovery code or another recovery method.")
                        Text("Restore enrolls this device in your backup. From then on, encrypted messages you send from mux are backed up by Messenger.")
                        Text(
                            "Messenger limits PIN attempts. Each tap on Restore uses one, and running out may make your " +
                                "backup unrecoverable." + (attempts?.let { " $it attempts left." } ?: ""),
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.error,
                        )
                        OutlinedTextField(
                            pin, { value -> pin = editMessengerPIN(pin, value) },
                            enabled = !busy, singleLine = true, label = { Text("PIN") },
                            visualTransformation = PasswordVisualTransformation(),
                            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.NumberPassword),
                            modifier = Modifier.fillMaxWidth(),
                        )
                        if (attempts != null && attempts <= EncryptedHistoryConfirmAt) {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Checkbox(checked = confirmed, onCheckedChange = { confirmed = it }, enabled = !busy)
                                Text("I understand history may be lost")
                            }
                        }
                    }
                }
                if (busy) Text("Checking with Messenger…", style = MaterialTheme.typography.bodySmall)
                if (message.isNotBlank()) Text(message, color = MaterialTheme.colorScheme.error)
            }
        },
        confirmButton = {
            when {
                s == null && message.isNotBlank() -> TextButton(enabled = !busy, onClick = {
                    message = ""
                    check++
                }) { Text("Check backup status") }
                s?.enrolled == true -> TextButton(enabled = !busy, onClick = ::startEnrolled) { Text("Restore") }
                s != null && s.has_backup && !s.pending ->
                    TextButton(enabled = !busy && encryptedHistoryCanAttempt(pin, attempts, confirmed), onClick = ::attempt) { Text("Restore") }
                else -> Unit
            }
        },
        dismissButton = { TextButton(enabled = !busy, onClick = ::close) { Text("Cancel") } },
    )
}
