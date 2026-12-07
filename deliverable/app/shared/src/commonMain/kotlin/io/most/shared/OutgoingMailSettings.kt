package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Button
import androidx.compose.material3.FilterChip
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
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
private data class OutgoingMailInfo(
    val configured: Boolean = false,
    val host: String = "",
    val port: String = "",
    val mode: String = "",
    val username: String = "",
)

@Composable
internal fun OutgoingMailSettings(api: Api, accountId: String) {
    var saved by remember(accountId) { mutableStateOf<OutgoingMailInfo?>(null) }
    var editing by remember(accountId) { mutableStateOf(false) }
    var host by remember(accountId) { mutableStateOf("") }
    var port by remember(accountId) { mutableStateOf("") }
    var mode by remember(accountId) { mutableStateOf("") }
    var user by remember(accountId) { mutableStateOf("") }
    var password by remember(accountId) { mutableStateOf("") }
    var busy by remember(accountId) { mutableStateOf(false) }
    var error by remember(accountId) { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()

    LaunchedEffect(api, accountId) {
        try {
            saved = api.client.request<OutgoingMailInfo>("email.get_smtp", buildJsonObject {
                put("account_id", accountId)
            })
        } catch (e: Exception) {
            e.rethrowCancellation()
            error = e.message
        }
    }

    fun save(remove: Boolean) {
        scope.launch {
            busy = true
            error = null
            try {
                saved = api.client.request<OutgoingMailInfo>("email.set_smtp", buildJsonObject {
                    put("account_id", accountId)
                    if (remove) {
                        put("remove", true)
                    } else {
                        put("host", host)
                        put("port", port)
                        put("mode", mode)
                        put("username", user)
                        put("password", password)
                    }
                })
                password = ""
                editing = false
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message
            } finally {
                busy = false
            }
        }
    }

    error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
    val current = saved ?: return
    if (!editing) {
        Text(if (current.configured) "SMTP configured" else "Incoming mail only")
        Row {
            TextButton(onClick = {
                host = current.host
                port = current.port
                mode = current.mode
                user = current.username
                error = null
                editing = true
            }, enabled = !busy) { Text(if (current.configured) "Edit SMTP" else "Set up SMTP") }
            if (current.configured) {
                TextButton(onClick = { save(remove = true) }, enabled = !busy) { Text("Remove SMTP") }
            }
        }
        return
    }
    val field = Modifier.fillMaxWidth()
    OutlinedTextField(host, { host = it }, field, enabled = !busy, singleLine = true, label = { Text("SMTP hostname") })
    OutlinedTextField(port, { port = it }, field, enabled = !busy, singleLine = true, label = { Text("SMTP port") },
        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number))
    Text("SMTP security")
    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        FilterChip(selected = mode == "tls", onClick = { mode = "tls" }, enabled = !busy, label = { Text("Implicit TLS") })
        FilterChip(selected = mode == "starttls", onClick = { mode = "starttls" }, enabled = !busy, label = { Text("STARTTLS") })
    }
    OutlinedTextField(user, { user = it }, field, enabled = !busy, singleLine = true, label = { Text("SMTP username") })
    OutlinedTextField(password, { password = it }, field, enabled = !busy, singleLine = true,
        label = { Text("SMTP password or app password") }, visualTransformation = PasswordVisualTransformation(),
        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password))
    Row {
        Button(onClick = { save(remove = false) },
            enabled = !busy && host.isNotBlank() && port.isNotBlank() && mode.isNotBlank() && user.isNotBlank() && password.isNotEmpty()) {
            Text(if (busy) "Verifying…" else "Verify and save")
        }
        TextButton(onClick = { password = ""; error = null; editing = false }, enabled = !busy) { Text("Cancel") }
    }
}
