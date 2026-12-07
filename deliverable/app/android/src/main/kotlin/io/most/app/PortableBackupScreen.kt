package io.most.app

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp

@Composable
internal fun BackupFirstLaunch(
    legacyPhotos: Boolean,
    onOpen: () -> Unit,
    onImport: () -> Unit,
    onLegacyBack: () -> Unit,
    onRestore: () -> Unit,
    onDiscard: () -> Unit,
    onConfirm: () -> Unit,
) {
    LaunchedEffect(PortableBackup.ready) {
        if (PortableBackup.ready) onOpen()
    }
    MaterialTheme {
        Scaffold { padding ->
            Column(
                Modifier.padding(padding).verticalScroll(rememberScrollState()).padding(24.dp),
                verticalArrangement = Arrangement.spacedBy(16.dp),
            ) {
                Text("Set up mux", style = MaterialTheme.typography.headlineMedium)
                val preview = PortableBackup.preview
                if (!legacyPhotos) {
                    Button(onClick = onOpen, enabled = !DataArchivePanel.busy) { Text("Set up without restoring") }
                    TextButton(onClick = onImport, enabled = !DataArchivePanel.busy) { Text("Import data") }
                } else if (preview == null) {
                    TextButton(onClick = onLegacyBack, enabled = !PortableBackup.working) { Text("Back to Import data") }
                    Text("Restore Google Photos backup", style = MaterialTheme.typography.titleLarge)
                    Text(PortableBackup.Scope)
                    Text("Chat history, mail, other attachments and account sessions stay on the old phone.")
                    OutlinedTextField(PortableBackup.code, { PortableBackup.code = it.take(64) },
                        enabled = !PortableBackup.working, singleLine = true, label = { Text("Recovery code") },
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password),
                        visualTransformation = PasswordVisualTransformation())
                    Button(onClick = onRestore, enabled = !PortableBackup.working && PortableBackup.code.isNotBlank()) {
                        Text("Choose encrypted backup")
                    }
                } else {
                    Text("Restore verified Google Photos backup?", style = MaterialTheme.typography.titleLarge)
                    Text(PortableBackup.Scope)
                    Text("${preview.files} files · ${preview.bytes} bytes")
                    Text("Allow photo access after setup to match local photos. Sign in again to connect your accounts.")
                    Button(onClick = onConfirm, enabled = !PortableBackup.working) { Text("Restore and open mux") }
                    TextButton(onClick = onDiscard, enabled = !PortableBackup.working) { Text("Cancel restore") }
                }
                if (PortableBackup.working) LinearProgressIndicator(Modifier.fillMaxWidth())
                if (PortableBackup.message.isNotBlank()) Text(PortableBackup.message)
            }
        }
    }
}

@Composable
internal fun BackupRestoredDialog() {
    if (!PortableBackup.ready) return
    AlertDialog(
        onDismissRequest = PortableBackup::acknowledgeRestore,
        title = { Text("Google Photos backup restored") },
        text = { Text("Allow photo access in Google Photos settings to match this phone’s gallery to the restored index.") },
        confirmButton = { TextButton(onClick = PortableBackup::acknowledgeRestore) { Text("Done") } },
    )
}
