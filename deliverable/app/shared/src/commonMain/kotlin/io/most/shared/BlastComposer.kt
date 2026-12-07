package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.Button
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties

internal fun insertBlastText(draft: TextFieldValue, insert: String): TextFieldValue {
    val start = draft.selection.min
    val end = draft.selection.max
    return TextFieldValue(
        text = draft.text.replaceRange(start, end, insert),
        selection = TextRange(start + insert.length),
    )
}

@Composable
internal fun BlastComposer(
    draft: TextFieldValue,
    onDraft: (TextFieldValue) -> Unit,
    availableTokens: List<String>,
    example: BlastExample?,
    previewing: Boolean,
    onPreview: () -> Unit,
) {
    Column(Modifier.fillMaxWidth().padding(horizontal = 10.dp, vertical = 6.dp)) {
        Row(horizontalArrangement = Arrangement.spacedBy(2.dp), verticalAlignment = Alignment.CenterVertically) {
            for ((token, label) in inlineBlastTokens) {
                TextButton(
                    onClick = { onDraft(insertBlastText(draft, "{$token}")) },
                    enabled = !previewing && token in availableTokens,
                ) { Text(label) }
            }
        }
        example?.let {
            Text("Example · ${it.name}", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
            Text(it.text, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(top = 2.dp, bottom = 4.dp))
        }
        Row(
            Modifier.fillMaxWidth().padding(top = 4.dp),
            verticalAlignment = Alignment.Bottom,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            OutlinedTextField(
                value = draft,
                onValueChange = onDraft,
                enabled = !previewing,
                placeholder = { Text("Message") },
                minLines = 1,
                maxLines = 5,
                shape = RoundedCornerShape(22.dp),
                modifier = Modifier.weight(1f),
            )
            Button(onClick = onPreview, enabled = !previewing && draft.text.isNotBlank(), modifier = Modifier.padding(bottom = 4.dp)) {
                Text(if (previewing) "Loading…" else "Preview")
            }
        }
    }
}

@Composable
internal fun BlastReviewDialog(
    api: Api,
    review: BlastPreview,
    confirming: Boolean,
    error: String?,
    onBack: () -> Unit,
    onSend: () -> Unit,
) {
    Dialog(
        onDismissRequest = onBack,
        properties = DialogProperties(usePlatformDefaultWidth = false, dismissOnClickOutside = !confirming, dismissOnBackPress = !confirming),
    ) {
        Surface(
            modifier = Modifier.padding(20.dp).widthIn(max = 560.dp).fillMaxWidth().heightIn(max = 640.dp),
            shape = RoundedCornerShape(24.dp),
            color = MaterialTheme.colorScheme.surface,
        ) {
            Column {
                Text("Preview", style = MaterialTheme.typography.headlineSmall, modifier = Modifier.padding(16.dp))
                if (confirming) LinearProgressIndicator(Modifier.fillMaxWidth())
                HorizontalDivider()
                LazyColumn(Modifier.weight(1f, fill = false).fillMaxWidth()) {
                    item {
                        Text("${review.eligible} of ${review.recipients.size} ready",
                            style = MaterialTheme.typography.labelLarge, modifier = Modifier.padding(horizontal = 16.dp, vertical = 10.dp))
                    }
                    for (warning in review.warnings) {
                        item {
                            Text(warning, color = MaterialTheme.colorScheme.onSurfaceVariant,
                                modifier = Modifier.padding(horizontal = 16.dp, vertical = 6.dp))
                        }
                    }
                    items(review.recipients, key = { it.threadId }) { recipient ->
                        BlastReviewedMessage(api, recipient)
                        HorizontalDivider()
                    }
                }
                error?.let {
                    Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(horizontal = 16.dp, vertical = 6.dp))
                }
                Row(
                    Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 4.dp),
                    horizontalArrangement = Arrangement.End,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    TextButton(onClick = onBack, enabled = !confirming) { Text("Back") }
                    Button(onClick = onSend, enabled = !confirming && blastReviewCanSend(review)) { Text("Send") }
                }
            }
        }
    }
}

@Composable
private fun BlastReviewedMessage(api: Api, recipient: BroadcastPreviewRecipient) {
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.Top,
    ) {
        Avatar(recipient.name, recipient.network, recipient.avatar, api, size = 34)
        Column(Modifier.weight(1f)) {
            Text(recipient.name.ifBlank { "Unavailable recipient" }, fontWeight = FontWeight.SemiBold)
            if (recipient.network.isNotBlank()) {
                val channel = recipient.selectedBlastRoute()
                val account = accountLabel(LocalAccounts.current, recipient.accountId) ?: channel?.accountLabel?.ifBlank { null }
                val destination = channel?.address?.ifBlank { null } ?: channel?.title?.takeIf { it.isNotBlank() && it != recipient.name }
                val route = listOfNotNull(networkLabel(recipient.network), account, destination)
                Text(route.joinToString(" · "), style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            if (!recipient.eligible) {
                Text(recipient.reason.ifBlank { "No eligible chat" }, color = MaterialTheme.colorScheme.error)
            }
            if (recipient.text.isNotBlank()) {
                SelectionContainer(Modifier.padding(top = 4.dp)) { Text(recipient.text, style = MaterialTheme.typography.bodyMedium) }
            }
        }
    }
}
