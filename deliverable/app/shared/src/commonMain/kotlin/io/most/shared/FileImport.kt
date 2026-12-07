package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
internal data class FileImportStatus(
    val people: Int = 0,
    val at: Long = 0,
    val messages: Int = 0,
    val invitations: Int = 0,
    val exportState: String = "",
    val exportIssue: String = "",
    val exportDetail: String = "",
    val exportArchiveKey: String = "",
    val folderIssue: String = "",
    val skippedRows: Int = 0,
    val skippedSections: String = "",
    val match: ImportMatch? = null,
) {
    val needsAttention: Boolean get() = exportIssue.isNotBlank() || folderIssue.isNotBlank()

    fun requiresMetaArchiveType(network: String): Boolean =
        network in setOf("messenger", "instagram") && exportState in setOf("waiting", "complete")

    fun needsSetup(watching: Boolean?): Boolean =
        watching == false && at == 0L && exportState.isBlank() && !needsAttention

    fun folderIssueLabel(): String? = when (folderIssue) {
        "access" -> "Check export folder access"
        "unreadable" -> "Couldn't read the export file"
        else -> null
    }

    fun progressLabel(): String? {
        val exportWarning = when (exportIssue) {
            "sign_in" -> "Sign in to continue the import"
            "reauth_required" -> if (exportDetail == "checkpoint") "Complete verification with the provider to continue"
                else "Confirm your Facebook password to continue"
            "error" -> providerImportProblem(exportDetail)
            else -> null
        }
        val folderWarning = folderIssueLabel()
        if (exportWarning != null && folderWarning != null) return "$exportWarning · $folderWarning"
        return exportWarning ?: folderWarning ?: when {
            exportDetail == "reading" -> "Reading export…"
            exportState == "waiting" -> "Waiting for export"
            exportState == "connected" -> "Provider account verified. Check for ready exports."
            else -> null
        }
    }

    fun label(): String {
        if (at == 0L) return "Set up import"
        val records = buildList {
            if (people > 0 || messages == 0 && invitations == 0) {
                add("$people ${if (people == 1) "person" else "people"}")
            }
            if (messages > 0) add("$messages ${if (messages == 1) "message" else "messages"}")
            if (invitations > 0) add("$invitations ${if (invitations == 1) "invitation" else "invitations"}")
            addAll(skippedImportParts(skippedRows, skippedSections))
        }
        return (records + friendlyTime(at, MinuteClock.now)).joinToString(" · ")
    }
}

/** How an import's records matched the user's contacts (data-exports.md "Matching after an import"). */
@Serializable
internal data class ImportMatch(val joined: Int = 0, val suggested: Int = 0, val unmatched: Int = 0)

/** The import result's matching line, such as "2 joined contacts · 1 suggestion · 4 unmatched", or null. */
internal fun ImportMatch?.label(): String? {
    val m = this ?: return null
    if (m.joined + m.suggested + m.unmatched == 0) return null
    return listOf(
        "${m.joined} joined ${if (m.joined == 1) "a contact" else "contacts"}",
        "${m.suggested} ${if (m.suggested == 1) "suggestion" else "suggestions"}",
        "${m.unmatched} unmatched",
    ).joinToString(" · ")
}

internal fun fileImportNetwork(network: String): String? = when (network) {
    "linkedin", "linkedinexport" -> "linkedin"
    "messenger", "fbexport" -> "messenger"
    "instagram" -> "instagram"
    else -> null
}

internal fun isLegacyFileImport(network: String): Boolean = network == "fbexport" || network == "linkedinexport"

@Composable
internal expect fun rememberExportPicker(onPick: suspend (Int) -> Unit, onError: (String) -> Unit): () -> Unit

@Composable
internal expect fun ExportFolderControls(
    api: Api, accountId: String, network: String, enabled: Boolean, chooseArchiveType: Boolean,
): suspend () -> Unit

/** Null until the saved folder setting has been checked. */
@Composable
internal expect fun exportFolderConfigured(accountId: String): Boolean?

internal expect suspend fun importDirectoryFile(api: Api, accountId: String, fd: Int, incremental: Boolean): FileImportStatus

private suspend fun Api.fileImportStatus(id: String): FileImportStatus =
    client.request("directory.import_status", buildJsonObject { put("account_id", id) })

private suspend fun Api.providerArchiveHistory(id: String): List<ProviderArchiveEntry> =
    client.request("directory.archive_history", buildJsonObject { put("account_id", id) })

internal fun accountImportLabels(
    network: String, status: FileImportStatus?, watching: Boolean?, legacy: Boolean, attentionText: String = "",
): Pair<String, String?> {
    val title = if (legacy) "Earlier $network Import" else "$network Import"
    val summary = status?.progressLabel() ?: attentionText.takeIf { status == null && it.isNotBlank() } ?: when {
        status != null && status.at > 0 -> status.label()
        watching == true -> "Watching export folder"
        !legacy && status?.needsSetup(watching) == true -> "Not set up"
        else -> null
    }
    return title to summary
}

@Composable
internal fun FileImportRow(api: Api, owner: Account, network: String, ownerLabel: String? = null, onOpen: () -> Unit) {
    val legacy = isLegacyFileImport(owner.network)
    val watching = if (legacy) false else exportFolderConfigured(owner.id)
    var status by remember(owner.id) { mutableStateOf<FileImportStatus?>(null) }
    LaunchedEffect(api, owner.id) {
        suspend fun load() {
            status = try { api.fileImportStatus(owner.id) } catch (e: Exception) { e.rethrowCancellation(); null }
        }
        load()
        api.client.events.collect { if (it.type() == "directory.import_changed") load() }
    }
    val provider = AccountExportGuide.forNetwork(network)?.provider ?: networkLabel(network)
    val importAttention = owner.attention?.takeIf { status == null && it.isProviderImportAttention() }
    val (title, summary) = accountImportLabels(provider, status, watching, legacy, importAttention?.text.orEmpty())
    val needsAttention = status?.needsAttention == true || importAttention != null
    val detail = listOfNotNull(ownerLabel, summary).joinToString(" · ").ifBlank { null }
    AccountImportEntry(title, detail, needsAttention,
        modifier = Modifier.testTag("account-provider-import-${owner.id}"), icon = { NetworkIcon(network, 20) }, onOpen = onOpen)
}

@Composable
internal fun AccountImportEntry(
    title: String, summary: String?, needsAttention: Boolean = false, modifier: Modifier = Modifier,
    icon: @Composable () -> Unit, onOpen: () -> Unit,
) {
    Row(modifier.fillMaxWidth().heightIn(min = 56.dp).clickable(onClickLabel = "Open import", onClick = onOpen)
        .padding(horizontal = 16.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically) {
        icon()
        Column(Modifier.weight(1f).padding(start = 14.dp)) {
            Text(title, style = MaterialTheme.typography.bodyLarge)
            if (summary != null) Text(summary, style = MaterialTheme.typography.bodySmall,
                color = if (needsAttention) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Icon(SettingsGlyphs.Chevron, contentDescription = null, modifier = Modifier.size(20.dp), tint = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

@Composable
internal fun FileImportPanel(api: Api, accountId: String, network: String, onDone: () -> Unit,
    legacy: Boolean = false, accountName: String = "", openImporterOnEntry: Boolean = true) {
    val guide = AccountExportGuide.forNetwork(network)
    val browserOpen = AccountExportBrowserHook.open
    val automatic = !legacy && guide != null && browserOpen != null
    var status by remember(accountId) { mutableStateOf(FileImportStatus()) }
    var history by remember(accountId) { mutableStateOf<List<ProviderArchiveEntry>?>(null) }
    var loaded by remember(accountId) { mutableStateOf(false) }
    var activityError by remember(accountId) { mutableStateOf<String?>(null) }
    var error by remember(accountId) { mutableStateOf<String?>(null) }
    var busy by remember(accountId) { mutableStateOf(false) }
    var forgetting by remember(accountId) { mutableStateOf(false) }
    var viewArchive by remember(accountId) { mutableStateOf(false) }
    var options by rememberSaveable(accountId) { mutableStateOf(false) }
    var openedImporter by rememberSaveable(accountId) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    suspend fun load() {
        try {
            status = api.fileImportStatus(accountId)
            loaded = true
        } catch (e: Exception) {
            e.rethrowCancellation()
            activityError = "Couldn’t read import status"
            return
        }
        if (automatic) try {
            history = api.providerArchiveHistory(accountId)
            activityError = null
        } catch (e: Exception) {
            e.rethrowCancellation()
            activityError = "Couldn’t read export activity"
        } else activityError = null
    }
    LaunchedEffect(api, accountId, automatic) {
        load()
        api.client.events.collect { event ->
            val account = (event["account_id"] as? kotlinx.serialization.json.JsonPrimitive)?.content
            if (event.type() == "directory.import_changed" && (account == null || account == accountId)) load()
        }
    }
    suspend fun importFile(fd: Int, incremental: Boolean) {
        busy = true
        error = null
        try {
            status = importDirectoryFile(api, accountId, fd, incremental)
        } finally {
            busy = false
        }
    }
    val pick = rememberExportPicker(onPick = { fd -> importFile(fd, incremental = false) },
        onError = { error = it })
    val pickMonthly = rememberExportPicker(onPick = { fd ->
        importFile(fd, incremental = true)
    }, onError = { error = it })
    val browser = LocalUriHandler.current
    val watching = if (legacy) false else exportFolderConfigured(accountId)
    val canSetUp = !legacy && guide != null
    val chooseArchiveType = !legacy && status.requiresMetaArchiveType(network)
    val setupFirst = canSetUp && status.needsSetup(watching)
    fun openSetup(mode: AccountExportMode = AccountExportMode.Check) {
        if (guide != null) {
            error = null
            runCatching {
                if (browserOpen != null) browserOpen(guide, accountId, accountName, mode) else browser.openUri(guide.url)
            }.onFailure { error = "Couldn’t open the ${guide.provider} export page" }
        }
    }
    val startSetup = { openSetup() }
    val title = "${guide?.provider ?: networkLabel(network)} Import"

    if (viewArchive) {
        LinkedInArchivePanel(api, accountId, status, onBack = { viewArchive = false })
        return
    }
    if (automatic && !options) {
        val action = providerImportAction(status, history)
        val entryReady = openImporterOnEntry && (loaded || activityError != null)
        LaunchedEffect(accountId, entryReady) {
            if (entryReady && !openedImporter) {
                openedImporter = true
                openSetup(providerImportEntryMode(status))
            }
        }
        ProviderImportOverview(
            provider = guide.provider, accountName = accountName, status = status, exports = history.orEmpty(),
            loading = !loaded && activityError == null, checking = false, action = action, error = error ?: activityError,
            onAction = { openSetup(providerImportEntryMode(status)) },
            onBrowser = null,
            onViewArchive = ({ viewArchive = true }).takeIf { network == "linkedin" && (status.messages > 0 || status.invitations > 0) },
            onOptions = { options = true },
        )
        return
    }
    var stopWatching: suspend () -> Unit = {}
    Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 16.dp, vertical = 8.dp)) {
        Text(if (automatic) "Import options" else title, style = MaterialTheme.typography.titleMedium)
        if (automatic) TextButton(onClick = { options = false }, enabled = !busy) { Text("Back to import activity") }
        if (setupFirst && !automatic) Button(onClick = startSetup, enabled = !busy) { Text("Start browser setup") }
        if (!legacy) {
            val label = when {
                busy -> "Reading…"
                chooseArchiveType -> "Choose full archive"
                else -> "Choose file"
            }
            if (setupFirst && !automatic) TextButton(onClick = pick, enabled = !busy) { Text(label) }
            else Button(onClick = pick, enabled = !busy) { Text(label) }
            if (chooseArchiveType) {
                TextButton(onClick = pickMonthly, enabled = !busy) { Text("Choose monthly archive") }
                Text("Use the monthly option for a date-limited export. It keeps people from earlier imports.",
                    style = MaterialTheme.typography.bodySmall)
            }
        }
        if (canSetUp && !setupFirst && !automatic) TextButton(onClick = startSetup, enabled = !busy) { Text("Start browser setup") }
        status.progressLabel()?.let { label ->
            Text(label, style = MaterialTheme.typography.bodySmall,
                color = if (status.needsAttention) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
        }
        if (status.at > 0L) Text(status.label(), style = MaterialTheme.typography.bodySmall)
        if (status.at > 0L) status.match.label()?.let { Text(it, style = MaterialTheme.typography.bodySmall) }
        error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
        if (legacy) {
            Text("This import was saved before imports belonged to individual accounts.")
        } else if (!automatic && network == "linkedin") {
            guide?.let { Text(it.instructions) }
            Text("Mux imports connections, messages and invitations from the ZIP. New exports may omit connection emails, companies and job titles.")
            Text("When LinkedIn emails you, download the archive within 72 hours. Choose the ZIP or Connections.csv, or save it in your export folder.")
        } else if (!automatic && network == "instagram") {
            guide?.let { Text(it.instructions) }
            if (!chooseArchiveType) Text("When Meta has prepared the export, choose the ZIP or save it in your export folder.")
        } else if (!automatic) {
            guide?.let { Text(it.instructions) }
            if (!chooseArchiveType) Text("When Facebook makes the archive available, choose the ZIP or friends JSON, or save it in your export folder.")
        }
        if (!legacy) stopWatching = ExportFolderControls(api, accountId, network, enabled = !busy, chooseArchiveType = chooseArchiveType)
        if (network == "linkedin" && (status.messages > 0 || status.invitations > 0)) {
            TextButton(onClick = { viewArchive = true }, enabled = !busy) { Text("View archive") }
        }
        Row(verticalAlignment = Alignment.CenterVertically) {
            if (status.at > 0L || status.exportState.isNotBlank()) {
                TextButton(onClick = { forgetting = true }, enabled = !busy) { Text("Forget") }
            }
            if (!automatic) TextButton(onClick = onDone, enabled = !busy) { Text("Done") }
        }
    }
    if (forgetting) AlertDialog(
        onDismissRequest = { forgetting = false },
        title = { Text("Forget this import?") },
        text = { Text("Mux stops export setup and removes imported people, facts and archive history. Your live chats stay here.") },
        confirmButton = { TextButton(onClick = {
            forgetting = false
            busy = true
            error = null
            scope.launch {
                try {
                    stopWatching()
                    status = api.client.request("directory.remove_import", buildJsonObject { put("account_id", accountId) })
                    if (guide != null) AccountExportBrowserHook.forgetSetup?.invoke(guide, accountId)
                    if (legacy) onDone()
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    error = "Couldn't forget this import"
                } finally {
                    busy = false
                }
            }
        }) { Text("Forget") } },
        dismissButton = { TextButton(onClick = { forgetting = false }) { Text("Cancel") } },
    )
}

@Composable
internal fun ProviderImportOverview(
    provider: String,
    accountName: String,
    status: FileImportStatus,
    exports: List<ProviderArchiveEntry>,
    loading: Boolean,
    checking: Boolean,
    action: ProviderImportAction,
    error: String?,
    onAction: () -> Unit,
    onBrowser: (() -> Unit)?,
    onViewArchive: (() -> Unit)?,
    onOptions: () -> Unit,
) {
    val reading = status.exportDetail == "reading" && status.exportIssue.isBlank()
    val lastImport = maxOf(status.at, exports.maxOfOrNull { it.importedAt } ?: 0L)
    val archiveResolved = action == ProviderImportAction.ImportReady || action == ProviderImportAction.Request
    val progress = if (archiveResolved && !reading && status.exportIssue.isBlank()) null
        else status.copy(folderIssue = "").progressLabel()
    Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 16.dp, vertical = 8.dp)) {
        Text("$provider Import", style = MaterialTheme.typography.titleMedium)
        if (accountName.isNotBlank()) Text(accountName, style = MaterialTheme.typography.bodyMedium)
        Text(if (lastImport > 0L) "Last import ${friendlyTime(lastImport, MinuteClock.now)}" else "No imports yet",
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.padding(top = 4.dp))
        if (loading || checking || reading) LinearProgressIndicator(Modifier.fillMaxWidth().padding(top = 12.dp))
        progress?.let {
            Text(it, color = if (status.exportIssue.isNotBlank()) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
                style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(top = 8.dp))
        }
        status.folderIssueLabel()?.let {
            Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodyMedium,
                modifier = Modifier.padding(top = 8.dp))
        }
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(top = 8.dp)) }
        Button(onClick = onAction, enabled = !loading && !checking, modifier = Modifier.padding(top = 10.dp)) {
            Text(when {
                loading || checking -> "Checking status…"
                action == ProviderImportAction.SignIn -> "Sign in to $provider"
                action == ProviderImportAction.ConfirmPassword -> "Continue in $provider"
                else -> "Open export list"
            })
        }
        if (onBrowser != null) TextButton(onClick = onBrowser, enabled = !checking && !reading) {
            Text("Open in-app browser")
        }
        if (exports.isNotEmpty()) {
            Text("Export activity", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 12.dp))
            val ordered = exports.sortedWith(compareBy<ProviderArchiveEntry> {
                when {
                    it.key == status.exportArchiveKey -> 0
                    it.importedAt == 0L -> 1
                    else -> 2
                }
            }.thenByDescending { it.importedAt })
            for (entry in ordered) ProviderArchiveRow(entry, status)
        }
        if (onViewArchive != null) TextButton(onClick = onViewArchive) { Text("View archive") }
        TextButton(onClick = onOptions) { Text("Import options") }
    }
}

@Composable
private fun ProviderArchiveRow(entry: ProviderArchiveEntry, status: FileImportStatus) {
    fun dated(label: String, value: String?) = value?.takeIf(String::isNotBlank)?.let { "$label $it" }
    val dates = listOfNotNull(
        dated("Requested", entry.requested),
        dated("Ready", entry.ready),
        dated("Expires", entry.expires),
        entry.importedAt.takeIf { it > 0L }?.let { "Imported ${calendarDate(it, MinuteClock.now)}" },
        if (!entry.rangeStart.isNullOrBlank() && !entry.rangeEnd.isNullOrBlank()) "${entry.rangeStart} – ${entry.rangeEnd}" else null,
    )
    Column(Modifier.fillMaxWidth().padding(vertical = 8.dp)) {
        Text(providerArchiveLabel(entry, status), style = MaterialTheme.typography.bodyMedium)
        if (dates.isNotEmpty()) Text(dates.joinToString(" · "), style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant)
        if (entry.importedAt > 0L) {
            val counts = listOfNotNull(
                if (entry.people > 0) "${entry.people} ${if (entry.people == 1) "person" else "people"}" else null,
                if (entry.messages > 0) "${entry.messages} ${if (entry.messages == 1) "message" else "messages"}" else null,
                if (entry.invitations > 0) "${entry.invitations} ${if (entry.invitations == 1) "invitation" else "invitations"}" else null,
            )
            if (counts.isNotEmpty()) Text(counts.joinToString(" · "), style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

/** Describes rows and sections the last archive import left out; earlier data for a skipped section is kept. */
internal fun skippedImportParts(rows: Int, sections: String): List<String> = buildList {
    if (rows > 0) add("$rows ${if (rows == 1) "row" else "rows"} skipped")
    sections.split(',').mapNotNull {
        when (it) {
            "connections.csv" -> "connections"
            "messages.csv" -> "messages"
            "invitations.csv" -> "invitations"
            else -> null
        }
    }.takeIf { it.isNotEmpty() }?.let { add("couldn’t read ${it.joinToString(", ")}") }
}
