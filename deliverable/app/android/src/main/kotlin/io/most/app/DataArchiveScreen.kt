package io.most.app

import android.content.Context
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.SecureFlagPolicy
import io.most.shared.BackupSelectionRow
import io.most.shared.archiveLabel

@Composable
internal fun BackupEncryptionChoice(encrypted: Boolean, enabled: Boolean, onSelect: (Boolean) -> Unit) {
    for ((value, label) in listOf(true to "Encrypted", false to "Unencrypted")) {
        Row(
            Modifier.fillMaxWidth().selectable(encrypted == value, enabled, Role.RadioButton) { onSelect(value) },
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            RadioButton(selected = encrypted == value, onClick = null, enabled = enabled)
            Text(label)
        }
    }
    Text(if (encrypted) "A recovery code is required to open the archive."
        else "Anyone with access to the archive can read its contents.")
}

@Composable
internal fun DataArchiveDialog(
    context: Context,
    onImport: () -> Unit,
    onLegacyPhotos: () -> Unit,
) {
    val panel = DataArchivePanel
    if (panel.screen == null) return
    val coverage = panel.coverage
    val selected = coverage?.filter(panel.selection::includes).orEmpty()
    val total = selected.sumOf { it.rows }
    val prepared = panel.prepared
    AlertDialog(
        onDismissRequest = { if (prepared != null) panel.cancelRestore(context) else panel.close() },
        title = { Text(when {
            prepared != null -> "Restore selected data?"
            else -> "Import data"
        }) },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                when {
                    prepared != null -> {
                        if (prepared.selectedRows == 0L) {
                            Text("No records matched this selection. Go back to change it.")
                        } else {
                            Text("${prepared.installedRows} of ${prepared.selectedRows} selected records will be restored to this installation.")
                        }
                        if (prepared.preservedRows > 0) {
                            Text("${prepared.preservedRows} records will be kept in a private recovery bundle. They won’t appear in your inbox.")
                        }
                        Text("Sign in again to reconnect your accounts.")
                    }
                    coverage == null -> {
                        if (panel.hasInput && panel.needsCode) {
                            OutlinedTextField(
                                panel.code, { panel.code = it.take(128) },
                                enabled = !panel.busy, singleLine = true,
                                label = { Text("Recovery code") },
                                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password),
                                visualTransformation = PasswordVisualTransformation(),
                            )
                        }
                        TextButton(enabled = !panel.busy, onClick = onImport) {
                            Text(if (panel.hasInput) "Choose another data archive" else "Choose data archive")
                        }
                        TextButton(enabled = !panel.busy, onClick = onLegacyPhotos) { Text("Restore an older Google Photos backup") }
                    }
                    coverage != null -> {
                        if (coverage.isEmpty()) Text("This archive contains no restorable records.")
                        if (coverage.isNotEmpty()) {
                            Text("Categories")
                            coverage.groupBy { it.category }.forEach { (category, rows) ->
                                BackupSelectionRow(
                                    "${archiveLabel(category)} · ${rows.sumOf { it.rows }}",
                                    category in panel.selection.categories, !panel.busy,
                                ) { checked ->
                                    val categories = panel.selection.categories
                                    panel.selection = panel.selection.copy(categories = if (checked) categories + category else categories - category)
                                }
                                Text(rows.joinToString(" · ") { row ->
                                    val label = "${archiveLabel(row.network)} ${row.rows}"
                                    if (row.carriedRows > 0) "$label (${row.carriedRows} previously preserved)" else label
                                })
                            }
                            val networks = coverage.filterNot { it.network == "local" }.groupBy { it.network }
                            if (networks.isNotEmpty()) {
                                Text("Networks")
                                networks.forEach { (network, rows) ->
                                    BackupSelectionRow(
                                        "${archiveLabel(network)} · ${rows.sumOf { it.rows }}",
                                        network in panel.selection.networks, !panel.busy,
                                    ) { checked ->
                                        val choices = panel.selection.networks
                                        panel.selection = panel.selection.copy(networks = if (checked) choices + network else choices - network)
                                    }
                                }
                                if (coverage.any { it.network == "local" }) Text("Local data follows the category selection.")
                            }
                            Text("$total records selected")
                        }
                        TextButton(enabled = !panel.busy, onClick = onImport) { Text("Choose another data archive") }
                    }
                }
                if (panel.busy) LinearProgressIndicator(Modifier.fillMaxWidth())
                if (panel.message.isNotBlank()) Text(panel.message)
            }
        },
        confirmButton = {
            when {
                prepared != null -> TextButton(enabled = !panel.busy && prepared.selectedRows > 0, onClick = { panel.restore(context) }) { Text("Restore") }
                coverage == null && panel.needsCode ->
                    TextButton(enabled = !panel.busy && panel.code.isNotBlank(), onClick = { panel.checkCode(context) }) { Text("Verify") }
                total > 0 ->
                    TextButton(enabled = !panel.busy, onClick = { panel.prepareRestore(context) }) { Text("Review restore") }
            }
        },
        dismissButton = {
            TextButton(enabled = !panel.busy, onClick = {
                if (prepared != null) panel.cancelRestore(context) else panel.close()
            }) { Text(if (prepared != null) "Back" else "Close") }
        },
        properties = DialogProperties(securePolicy = SecureFlagPolicy.SecureOn),
    )
}
