package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch

@Composable
internal fun ChooseNameDialog(person: PersonDetail, onSave: suspend (NameChoice?) -> Unit, onDismiss: () -> Unit) {
    val scope = rememberCoroutineScope()
    var selection by remember(person.id) { mutableStateOf(person.nameChoice?.identityId) }
    var custom by remember(person.id) { mutableStateOf(person.nameChoice?.custom ?: person.displayName) }
    var saving by remember(person.id) { mutableStateOf(false) }
    var error by remember(person.id) { mutableStateOf<String?>(null) }
    val identities = remember(person.identities, person.nameChoice) {
        identityRows(person.identities).flatMap { row ->
            row.identities.filter { it.displayName.isNotBlank() }
                .sortedBy { it.id != person.nameChoice?.identityId }
                .distinctBy { it.displayName.trim() }
        }
    }
    val valid = when (selection) {
        null -> true
        0L -> custom.isNotBlank()
        else -> identities.any { it.id == selection }
    }
    AlertDialog(
        onDismissRequest = { if (!saving) onDismiss() },
        title = { Text("Choose name") },
        text = {
            Column {
                Column(Modifier.weight(1f, fill = false).heightIn(max = 300.dp)
                    .verticalScroll(rememberScrollState()).selectableGroup()) {
                    NameOption("Automatic", null, selection == null, !saving) { selection = null }
                    for (identity in identities) {
                        val name = identity.displayName.trim()
                        val label = networkLabel(identity.network)
                        val duplicate = identities.any {
                            it.id != identity.id && it.displayName.trim() == name && it.network == identity.network
                        }
                        val source = if (duplicate) "$label · ${identity.handle}" else label
                        NameOption(name, source, selection == identity.id, !saving) { selection = identity.id }
                    }
                    NameOption("Custom name", null, selection == 0L, !saving) { selection = 0L }
                }
                if (selection == 0L) {
                    OutlinedTextField(custom, { custom = it }, Modifier.fillMaxWidth(),
                        enabled = !saving, label = { Text("Name") }, singleLine = true)
                }
                error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = {
            TextButton(enabled = valid && !saving, onClick = {
                val choice = selection?.let { id ->
                    if (id == 0L) NameChoice(custom = custom.trim()) else NameChoice(identityId = id)
                }
                saving = true
                error = null
                scope.launch {
                    try {
                        onSave(choice)
                        onDismiss()
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        error = e.message ?: "Couldn’t save the contact name."
                    } finally {
                        saving = false
                    }
                }
            }) { Text("Save") }
        },
        dismissButton = { TextButton(enabled = !saving, onClick = onDismiss) { Text("Cancel") } },
    )
}

@Composable
private fun NameOption(label: String, source: String?, selected: Boolean, enabled: Boolean, onSelect: () -> Unit) {
    Row(Modifier.fillMaxWidth().selectable(selected, enabled = enabled, role = Role.RadioButton, onClick = onSelect)
        .heightIn(min = 48.dp), verticalAlignment = Alignment.CenterVertically) {
        RadioButton(selected = selected, enabled = enabled, onClick = null)
        Column(Modifier.padding(start = 12.dp, top = 4.dp, bottom = 4.dp)) {
            Text(label, style = MaterialTheme.typography.bodyLarge)
            source?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant) }
        }
    }
}
