package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch

@Composable
internal fun ArchiveScheduleDialog(
    controller: ArchiveScheduleController,
    importing: Boolean,
    profile: String,
    onClose: () -> Unit,
) {
    val state by controller.state.collectAsState()
    val current = if (importing) state.importSchedule else state.exportSchedule
    val target = current.profileId?.takeIf { current.enabled } ?: profile
    val destinationId = archiveDestination(target)
    val destination = LocalProfiles.current?.profile(destinationId)?.name
        ?: if (destinationId == GlobalProfileId) "Global" else "Unavailable profile"
    val scope = rememberCoroutineScope()
    val host = ArchiveTransferHook.host
    var categories by remember(current.profileId, current.categories) {
        mutableStateOf(if (current.profileId == null) archiveCategories.keys.toSet() else current.categories)
    }
    var key by remember { mutableStateOf("") }
    var retention by remember(state.exportRetention) { mutableStateOf(state.exportRetention.toString()) }
    var busy by remember { mutableStateOf(false) }
    var issue by remember { mutableStateOf<String?>(null) }
    var exportIssue by remember { mutableStateOf<String?>(null) }
    var refreshRequest by remember { mutableStateOf(0) }
    var refreshing by remember { mutableStateOf(true) }
    val enabled = !busy && !refreshing && !current.running
    DisposableEffect(host, importing) {
        if (importing) host?.protectKey(true)
        onDispose { if (importing) host?.protectKey(false) }
    }
    LaunchedEffect(controller, refreshRequest) {
        refreshing = true
        issue = null
        try {
            controller.refresh()
        } catch (e: Exception) {
            e.rethrowCancellation()
            issue = "Could not refresh the archive folder or keys."
        } finally {
            refreshing = false
        }
    }
    fun run(exporting: Boolean = false, action: suspend () -> Unit) {
        if (busy) return
        busy = true
        issue = null
        if (exporting) exportIssue = null
        scope.launch {
            try {
                action()
            } catch (e: Exception) {
                e.rethrowCancellation()
                if (exporting) exportIssue = (e as? ArchiveExportFailure)?.message ?: "Could not start or update the export."
                else issue = "Could not update this schedule."
            } finally {
                busy = false
            }
        }
    }
    AlertDialog(
        onDismissRequest = { if (!busy) onClose() },
        title = { Text(if (importing) "Scheduled import" else "Scheduled export") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                SettingsRow("Shared archive folder", state.folderLabel ?: "Choose a folder for both schedules",
                    enabled = enabled, onClick = controller::chooseFolder)
                if (state.folderMessage.isNotBlank()) Text(state.folderMessage)
                TextButton(enabled = enabled, onClick = {
                    refreshing = true
                    refreshRequest++
                }) { Text("Refresh") }
                if (importing && current.message.isNotBlank()) ArchiveActionStatus(current.message)
                current.lastSuccessAt?.let { Text("Last successful run · ${exactTime(it)}") }
                current.nextDueAt?.let { Text("Next scheduled run · ${exactTime(it)}") }
                if (importing) {
                    Text("Destination · $destination")
                    if (current.enabled && current.profileId != profile) {
                        Text("This schedule belongs to another profile. Switch to that profile to review its destination.")
                    }
                    archiveCategories.forEach { (id, label) ->
                        BackupSelectionRow(label, id in categories, enabled && !current.enabled) { checked ->
                            categories = if (checked) categories + id else categories - id
                        }
                    }
                    Text("Account descriptors are always included.")
                    OutlinedTextField(key, { key = it }, label = { Text("Import encryption key") },
                        supportingText = { if (state.hasImportKey) Text("An import key is saved") },
                        enabled = enabled, singleLine = true, visualTransformation = PasswordVisualTransformation())
                    TextButton(enabled = enabled && key.isNotBlank(), onClick = {
                        run { controller.saveImportKey(key); key = "" }
                    }) { Text("Save import key") }
                } else {
                    OutlinedTextField(retention, { retention = it.filter(Char::isDigit).take(2) },
                        label = { Text("Exports to keep") }, enabled = enabled, singleLine = true,
                        supportingText = { Text("Keep 1–10 verified exports made by this device.") })
                    val count = retention.toIntOrNull()
                    TextButton(enabled = enabled && count != null && count in 1..10 && count != state.exportRetention,
                        onClick = { run { controller.setExportRetention(checkNotNull(count)) } }) { Text("Save retention") }
                    Text("Detected files", style = MaterialTheme.typography.titleSmall)
                    if (state.exportFiles.isEmpty() && state.folderAccessible && !refreshing) Text("No archive files detected.")
                    state.exportFiles.forEach { file ->
                        val label = when (file.status.name) {
                            "VerifiedOwned" -> "Previously verified"
                            "Empty" -> "Empty file"
                            "Unreadable" -> "Unreadable"
                            "Pending" -> "Pending"
                            else -> "Detected"
                        }
                        val size = file.bytes?.let { " · " + formatBytes(it) }.orEmpty()
                        Text("${file.name} · $label$size")
                    }
                    val validRetention = count != null && count in 1..10
                    TextButton(enabled = enabled && state.folderAccessible && validRetention, onClick = {
                        run(exporting = true) {
                            if (count != state.exportRetention) controller.setExportRetention(checkNotNull(count))
                            controller.exportNow()
                        }
                    }) { Text("Export now") }
                    exportIssue?.let { ArchiveActionStatus(it, error = true) }
                    if (!validRetention) ArchiveActionStatus("Enter a retention count from 1 to 10.", error = true)
                    if (current.message.isNotBlank()) ArchiveActionStatus(current.message,
                        error = current.message.startsWith("Export failed"))
                    if (!state.folderAccessible && state.folderMessage.isBlank() && !refreshing) {
                        ArchiveActionStatus("Choose a writable shared folder to export.")
                    }
                }
                TextButton(enabled = enabled && (current.enabled || state.folderAccessible &&
                    (!importing || state.hasImportKey && categories.isNotEmpty())), onClick = {
                    run {
                        if (importing) controller.setImportEnabled(!current.enabled, profile, categories)
                        else controller.setExportEnabled(!current.enabled)
                    }
                }) { Text(if (current.enabled) "Turn off schedule" else "Turn on schedule") }
                issue?.let { Text(it, color = MaterialTheme.colorScheme.error) }
                if (busy || refreshing || current.running) LinearProgressIndicator(Modifier.fillMaxWidth())
            }
        },
        confirmButton = { TextButton(enabled = !busy, onClick = onClose) { Text("Done") } },
    )
}
