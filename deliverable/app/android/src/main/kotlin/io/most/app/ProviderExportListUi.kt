package io.most.app

import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTagsAsResourceId
import androidx.compose.ui.unit.dp
import io.most.shared.AccountExportGuide
import java.time.Instant
import java.time.ZoneId

internal data class ProviderBrowserReceipt(
    val key: String, val state: String, val requested: String?, val importedAt: Long,
    val partCount: Int, val completedParts: Int,
)

@Composable
@OptIn(androidx.compose.ui.ExperimentalComposeUiApi::class)
internal fun ProviderExportRows(
    guide: AccountExportGuide, listing: ProviderExportListing, receipts: List<ProviderBrowserReceipt>,
    receiptBindings: Map<String, String>, completedKeys: Set<String>, context: ProviderActionContext,
    scroll: ScrollState, onAction: (ProviderExportEntry, ProviderActionKind) -> Unit, onRequest: () -> Unit,
) {
    Column(Modifier.fillMaxWidth().verticalScroll(scroll).padding(horizontal = 12.dp)
        .semantics { testTagsAsResourceId = true }.testTag("provider-export-list")) {
        if (listing.state == ProviderExportState.NoExports)
            Text("No exports", Modifier.padding(vertical = 8.dp), style = MaterialTheme.typography.bodyMedium)
        for (entry in listing.entries) {
            val key = providerExportReceiptKey(guide, entry.key, receiptBindings)
            val receipt = receipts.firstOrNull { it.key == key }
            val local = receipt?.let { ProviderActionReceipt(it.importedAt > 0, it.state == "partial", it.completedParts, it.partCount) }
                ?: key?.takeIf { it in completedKeys }?.let { ProviderActionReceipt(imported = true) }
            val shown = providerExportRowPresentation(entry.key, entry.state, local,
                hasImportControl = entry.control?.disabled == false && (local?.imported != true || entry.documentSignature.isNotBlank()),
                context = context)
            Row(Modifier.fillMaxWidth().padding(vertical = 4.dp), verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Column(Modifier.weight(1f)) {
                    Text(entry.providerDate ?: "Export", style = MaterialTheme.typography.bodyMedium)
                    val state = if (shown.localState != ProviderLocalImport.NotYetImported)
                        "${shown.availability} · ${shown.localLabel}" else shown.availability
                    Text(state, style = MaterialTheme.typography.bodySmall)
                    if (shown.localState == ProviderLocalImport.Partial)
                        shown.progressLabel?.let { Text(it, style = MaterialTheme.typography.bodySmall) }
                }
                shown.action?.takeIf { it.enabled }?.let { action ->
                    Box(Modifier.testTag("provider-export-row-action-${entry.key}")) {
                        TextButton(onClick = { onAction(entry, action.kind) },
                            modifier = Modifier.testTag("provider-export-ingest-${entry.key}")) { Text(action.label) }
                    }
                }
            }
        }
        val request = providerRequestPresentation(context, listing.requestAllowed)
        if (request.enabled) {
            HorizontalDivider()
            TextButton(modifier = Modifier.fillMaxWidth().testTag("provider-export-request"), onClick = onRequest) {
                Text(request.label)
            }
        }
    }
}

@Composable
internal fun ProviderSavedImports(receipts: List<ProviderBrowserReceipt>, issue: String?) {
    Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        val saved = receipts.filter { it.importedAt > 0 || it.partCount > 0 }
        if (issue != null) Text("Import history couldn’t be checked.")
        else if (saved.isEmpty()) Text("No saved imports")
        else for (receipt in saved) {
            val state = when {
                receipt.importedAt > 0 -> "Imported ${Instant.ofEpochMilli(receipt.importedAt).atZone(ZoneId.systemDefault()).toLocalDate()}"
                receipt.state == "partial" && receipt.completedParts > 0 -> "Partial · ${receipt.completedParts} of ${receipt.partCount} files verified"
                receipt.state == "partial" -> "Not yet imported"
                receipt.state == "superseded" -> "Not imported · Replaced by a later attempt"
                else -> receipt.state.replaceFirstChar(Char::uppercase)
            }
            Text("${receipt.requested ?: "Export date unavailable"} · $state", style = MaterialTheme.typography.bodySmall)
        }
    }
}

internal fun providerExportReceiptKey(guide: AccountExportGuide, row: String, bindings: Map<String, String>): String? =
    bindings[row] ?: row.takeIf { guide == AccountExportGuide.LinkedIn }
