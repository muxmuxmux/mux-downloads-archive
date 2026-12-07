package io.most.shared

import androidx.compose.foundation.layout.Row
import androidx.compose.material3.Checkbox
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment

@Composable
fun BackupSelectionRow(label: String, selected: Boolean, enabled: Boolean, onSelect: (Boolean) -> Unit) {
    Row(verticalAlignment = Alignment.CenterVertically) {
        Checkbox(checked = selected, onCheckedChange = onSelect, enabled = enabled)
        Text(label)
    }
}

fun archiveLabel(id: String): String = when (id) {
    "photos", "gphotos" -> "Google Photos"
    "graph" -> "People and groups"
    "history" -> "Message and email history"
    "blasts" -> "Blast groups"
    else -> id.replace('_', ' ').replaceFirstChar { it.uppercaseChar() }
}
