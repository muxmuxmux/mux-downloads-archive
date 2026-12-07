package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun QaChecklistScreen(
    checklist: QaChecklist,
    onBack: () -> Unit,
    onOpen: (QaDestination) -> Unit,
) {
    Scaffold(topBar = {
        TopAppBar(title = { Text(WhatsNewTitle) }, navigationIcon = {
            IconButton(onClick = onBack) { Icon(Glyphs.Back, contentDescription = "Back") }
        })
    }) { padding ->
        val pending = checklist.pending
        LazyColumn(Modifier.fillMaxSize().padding(padding)) {
            if (pending.isEmpty()) {
                item { Text("No new updates.", Modifier.padding(16.dp)) }
            }
            items(pending, key = { it.id }) { update ->
                Row(
                    Modifier.fillMaxWidth().padding(start = 16.dp, end = 4.dp, top = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(Modifier.weight(1f).padding(vertical = 8.dp)) {
                        Text(update.description, style = MaterialTheme.typography.bodyLarge)
                        if (update.destination != QaDestination.Checklist) {
                            TextButton(onClick = { onOpen(update.destination) }) {
                                Text("Open ${update.destination.label}")
                            }
                        }
                    }
                    IconButton(onClick = { checklist.dismiss(update.id) }) {
                        Icon(Glyphs.Close, contentDescription = "Dismiss update. ${update.description}")
                    }
                }
                HorizontalDivider()
            }
        }
    }
}
