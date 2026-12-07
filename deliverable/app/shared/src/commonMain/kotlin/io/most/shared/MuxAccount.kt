package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.TextButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.coroutines.flow.MutableStateFlow

enum class ExchangeFolder { Inbox, Outbox }

data class ExchangeFolders(
    val inbox: String? = null,
    val outbox: String? = null,
    val status: String? = null,
    val busy: Boolean = false,
)

object SettingsExchangeHook {
    val folders = MutableStateFlow(ExchangeFolders())
    var pick: ((ExchangeFolder) -> Unit)? = null
    var clear: ((ExchangeFolder) -> Unit)? = null
    var sync: (() -> Unit)? = null
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun MuxArchiveScreen(client: CoreClient, onBack: () -> Unit) {
    val host = ArchiveTransferHook.host
    val schedule = ArchiveScheduleHook.controller
    val scheduleState = schedule?.state?.collectAsState()?.value
    val active = LocalProfiles.current?.active ?: GlobalProfileId
    val scope = rememberCoroutineScope()
    var importFile by remember { mutableStateOf<ArchiveInput?>(null) }
    var scheduling by remember { mutableStateOf<Boolean?>(null) }
    var exporting by remember { mutableStateOf(false) }
    var choosing by remember { mutableStateOf(false) }
    var importStatus by remember { mutableStateOf("") }
    var exportStatus by remember { mutableStateOf("") }
    var exportFailed by remember { mutableStateOf(false) }
    val keys = remember { ArchiveKeyDialogState() }
    val keyBusy = keys.open || keys.busy
    Scaffold(topBar = { TopAppBar(title = { Text("Mux") }, navigationIcon = { BackIconButton(onBack) }) }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize().verticalScroll(rememberScrollState())) {
            ArchiveHeading("Import")
            SettingsRow("Import", "Choose an archive and review its destination", enabled = host != null && !choosing,
                onClick = {
                    if (host != null && !choosing) {
                        choosing = true
                        scope.launch {
                            try {
                                importFile = host.chooseImport()
                            } catch (e: Exception) {
                                e.rethrowCancellation()
                                importStatus = "Could not read the selected archive."
                            } finally {
                                choosing = false
                            }
                        }
                    }
                })
            if (importStatus.isNotBlank()) ArchiveActionStatus(importStatus, error = true)
            SettingsRow("Scheduled import", enabled = schedule != null, onClick = { scheduling = true })
            ArchiveHeading("Export")
            SettingsRow("Export", "Save an encrypted archive", enabled = host != null && !exporting && !keyBusy,
                onClick = {
                    if (host != null && !exporting && !keyBusy) {
                        exporting = true
                        exportStatus = ""
                        exportFailed = false
                        scope.launch {
                            try {
                                if (host.export()) exportStatus = "Archive saved and verified."
                            } catch (e: Exception) {
                                e.rethrowCancellation()
                                exportFailed = true
                                exportStatus = (e as? ArchiveExportFailure)?.message ?: "Export could not be completed."
                            } finally {
                                exporting = false
                            }
                        }
                    }
                })
            if (exporting) ArchiveActionStatus("Export in progress.", modifier = Modifier.padding(horizontal = 16.dp))
            if (exportStatus.isNotBlank()) ArchiveActionStatus(exportStatus, error = exportFailed, modifier = Modifier.padding(horizontal = 16.dp))
            SettingsRow("Scheduled export", enabled = schedule != null, onClick = { scheduling = false })
            SettingsRow("Export key", enabled = host != null && schedule != null && !keyBusy && !exporting,
                onClick = { if (schedule != null) scope.launch { keys.reveal(schedule::revealExportKey) } })
            if (choosing) LinearProgressIndicator(Modifier.fillMaxWidth())
        }
    }
    importFile?.let { file ->
        ArchiveImportDialog(client, file, active, host,
            previousKey = schedule?.takeIf { scheduleState?.hasPreviousExportKey == true }?.let {
                { it.revealPreviousExportKey() }
            }, onClose = { importFile = null })
    }
    scheduling?.let { importing ->
        if (schedule != null) ArchiveScheduleDialog(schedule, importing, active, onClose = { scheduling = null })
    }
    if (host != null && schedule != null && keys.open) {
        ArchiveKeyDialogs(host, keys, rotatingEnabled = scheduleState?.exportSchedule?.running != true,
            onCopy = { scope.launch { keys.copy(host::copyExportKey) } },
            onRetry = { scope.launch { keys.retryReveal(schedule::revealExportKey) } },
            onRotate = { scope.launch { keys.rotate(schedule::rotateExportKey) } })
    }
}

@Composable
private fun ArchiveHeading(label: String) {
    Text(label, Modifier.padding(start = 16.dp, top = 16.dp, bottom = 4.dp), style = MaterialTheme.typography.titleMedium)
}

@Composable
internal fun ArchiveActionStatus(message: String, error: Boolean = false, modifier: Modifier = Modifier) {
    Text(message, modifier.semantics { liveRegion = LiveRegionMode.Polite },
        color = if (error) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
}

@Composable
private fun ArchiveKeyDialogs(
    host: ArchiveTransferHost, state: ArchiveKeyDialogState, rotatingEnabled: Boolean,
    onCopy: () -> Unit, onRetry: () -> Unit, onRotate: () -> Unit,
) {
    DisposableEffect(host) {
        host.protectKey(true)
        onDispose { host.protectKey(false) }
    }
    if (state.confirmingRotation) {
        AlertDialog(
            onDismissRequest = state::cancelRotation,
            title = { Text("Rotate export key?") },
            text = { Text("Save the current key first. You still need it to open archives encrypted with it.") },
            dismissButton = { TextButton(onClick = state::cancelRotation) { Text("Cancel") } },
            confirmButton = { TextButton(enabled = rotatingEnabled, onClick = onRotate) { Text("Rotate key") } },
        )
    } else {
        AlertDialog(
            onDismissRequest = state::close,
            title = { Text("Export key") },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    state.key?.let { Text(it) }
                    state.message?.let { ArchiveActionStatus(it) }
                    if (state.busy) LinearProgressIndicator(Modifier.fillMaxWidth())
                }
            },
            dismissButton = {
                Row {
                    if (state.key != null) {
                        TextButton(enabled = !state.busy, onClick = onCopy) { Text("Copy") }
                        TextButton(enabled = !state.busy && rotatingEnabled, onClick = state::requestRotation) { Text("Rotate") }
                    } else if (!state.busy) TextButton(onClick = onRetry) { Text("Retry") }
                }
            },
            confirmButton = { TextButton(enabled = !state.busy, onClick = state::close) { Text("Close") } },
        )
    }
}

@Composable
private fun ArchiveImportDialog(
    client: CoreClient,
    input: ArchiveInput,
    active: String,
    host: ArchiveTransferHost?,
    previousKey: (suspend () -> String?)?,
    onClose: () -> Unit,
) {
    val scope = rememberCoroutineScope()
    var key by remember(input) { mutableStateOf("") }
    var chosen by remember(input) { mutableStateOf(archiveCategories.keys.toSet()) }
    var review by remember(input) { mutableStateOf<ArchiveReview?>(null) }
    var reviewedProfile by remember(input) { mutableStateOf<String?>(null) }
    var applied by remember(input) { mutableStateOf<ArchiveApplied?>(null) }
    var error by remember(input) { mutableStateOf<String?>(null) }
    var busy by remember(input) { mutableStateOf(false) }
    val destination = archiveDestination(active)
    val proof = review
    val keyVisible = proof == null && applied == null
    DisposableEffect(input) {
        onDispose { input.remove() }
    }
    DisposableEffect(host, keyVisible) {
        if (keyVisible) host?.protectKey(true)
        onDispose { if (keyVisible) host?.protectKey(false) }
    }
    fun run(action: suspend () -> Unit) {
        if (busy) return
        busy = true
        error = null
        scope.launch {
            try {
                action()
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = archiveImportIssue(e)
            } finally {
                busy = false
            }
        }
    }
    fun verify() = run {
        val previous = review
        review = null
        if (previous != null) client.discardArchive(previous)
        review = client.reviewArchive(input, key, active, chosen)
        reviewedProfile = active
    }
    fun close() {
        if (busy) return
        val staged = review
        if (staged == null) onClose() else run {
            try {
                client.discardArchive(staged)
            } finally {
                onClose()
            }
        }
    }
    LaunchedEffect(input) { verify() }
    val ready = proof != null && reviewedProfile == active && proof.profileId == destination && proof.selection.categories == chosen
    AlertDialog(
        onDismissRequest = ::close,
        title = { Text(if (applied == null) "Import" else "Archive imported") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                val result = applied
                when {
                    result != null -> {
                        Text("Imported data appears in Contacts, chat history, Graph and Map.")
                        result.added.forEach { (category, count) ->
                            if (count > 0) Text("${archiveCategoryName(category)} · $count added")
                        }
                        if (result.added.values.none { it > 0 }) Text("No new records were added.")
                    }
                    proof != null -> {
                        Text("Destination · ${proof.profileName}")
                        archiveCategories.forEach { (id, label) ->
                            val count = proof.counts[id]
                            BackupSelectionRow(if (count == null) label else "$label · $count", id in chosen, !busy) { selected ->
                                chosen = if (selected) chosen + id else chosen - id
                            }
                        }
                        proof.counts["contact_decisions"]?.takeIf { it > 0 }?.let { Text("Contact merge and split decisions · $it") }
                        proof.counts["contact_decision_conflicts"]?.takeIf { it > 0 }?.let {
                            Text("Decisions that differ from existing contacts · $it. Your existing contacts keep their grouping.")
                        }
                        proof.counts["accounts"]?.let { Text("Account descriptors · $it") }
                        if (proof.unsupported.values.any { it > 0 }) {
                            Text("Stays in the archive")
                            proof.unsupported.forEach { (id, count) ->
                                if (count > 0) Text("${archiveCategoryName(id)} · $count")
                            }
                        }
                    }
                    else -> {
                        OutlinedTextField(key, { key = it }, label = { Text("Encryption key") },
                            enabled = !busy, singleLine = true, visualTransformation = PasswordVisualTransformation())
                        if (previousKey != null) TextButton(enabled = !busy, onClick = {
                            run { key = checkNotNull(previousKey()) }
                        }) { Text("Use previous backup recovery code") }
                    }
                }
                error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
                if (busy) LinearProgressIndicator(Modifier.fillMaxWidth())
            }
        },
        dismissButton = { if (applied == null) TextButton(enabled = !busy, onClick = ::close) { Text("Cancel") } },
        confirmButton = {
            when {
                applied != null -> TextButton(onClick = ::close) { Text("Done") }
                ready && proof != null -> TextButton(enabled = !busy, onClick = {
                    run {
                        applied = client.applyArchive(proof, destination, chosen)
                        review = null
                        key = ""
                        HubRefreshRequests.request()
                    }
                }) { Text("Import into current library") }
                else -> TextButton(enabled = !busy, onClick = ::verify) {
                    Text(if (proof == null) "Verify archive" else "Review selection")
                }
            }
        },
    )
}

private fun archiveCategoryName(category: String): String =
    archiveCategories[category] ?: when (category) {
        "accounts" -> "Account descriptors"
        "contact_decisions" -> "Contact merge and split decisions"
        else -> archiveLabel(category)
    }

private fun archiveImportIssue(error: Exception): String = when ((error as? CoreError)?.code) {
    "archive_disk_full", "archive_workspace_full" -> "There is insufficient private storage to verify the archive."
    "archive_empty" -> "The archive is empty."
    "archive_incomplete" -> "The archive is incomplete. Wait for the full file and try again."
    "archive_unsupported" -> "This archive format is unsupported."
    "archive_key_required", "archive_wrong_key" -> "Enter the encryption key for this archive."
    "archive_wrong_profile", "archive_review_expired", "archive_mismatch" -> "Review this archive and destination again."
    "archive_unavailable", "archive_corrupt" -> "The archive is unreadable."
    else -> "Could not verify or import this archive. Check the file, key and destination."
}
