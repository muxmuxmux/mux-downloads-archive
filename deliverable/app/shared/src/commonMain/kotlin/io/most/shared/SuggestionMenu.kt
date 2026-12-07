package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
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

private enum class SuggestionDialog { Settings, Explanation }

@Composable
internal fun SuggestionActions(state: SuggestionsState, api: Api, onShowDismissed: () -> Unit) {
    var menuOpen by remember(state) { mutableStateOf(false) }
    var dialog by remember(state) { mutableStateOf<SuggestionDialog?>(null) }
    val ready = LocalProfiles.current?.loaded != false && !state.recalculating
    Box {
        IconButton(onClick = { menuOpen = true }) {
            Icon(Glyphs.More, contentDescription = "More", modifier = Modifier.size(22.dp))
        }
        DropdownMenu(expanded = menuOpen, onDismissRequest = { menuOpen = false }) {
            DropdownMenuItem(
                text = { Text("Force recalculate") },
                enabled = ready,
                onClick = {
                    menuOpen = false
                    state.requestRecalculation()
                },
            )
            DropdownMenuItem(
                text = { Text("Show dismissed") },
                onClick = {
                    menuOpen = false
                    onShowDismissed()
                },
            )
            DropdownMenuItem(
                text = { Text("Suggestion settings") },
                enabled = ready,
                onClick = {
                    menuOpen = false
                    dialog = SuggestionDialog.Settings
                },
            )
            DropdownMenuItem(
                text = { Text("How it works") },
                onClick = {
                    menuOpen = false
                    dialog = SuggestionDialog.Explanation
                },
            )
        }
    }
    val close = { dialog = null }
    when (dialog) {
        SuggestionDialog.Settings -> SuggestionSettingsDialog(api, onClose = close, onSaved = {
            state.refresh.trySend(Unit)
            close()
        })
        SuggestionDialog.Explanation -> SuggestionExplanation(close)
        null -> Unit
    }
}

@Composable
private fun SuggestionSettingsDialog(api: Api, onClose: () -> Unit, onSaved: () -> Unit) {
    val scope = rememberCoroutineScope()
    var saved by remember { mutableStateOf<SuggestionSettings?>(null) }
    var draft by remember { mutableStateOf<SuggestionSettings?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var loading by remember { mutableStateOf(true) }
    var saving by remember { mutableStateOf(false) }
    var loadAttempt by remember { mutableStateOf(0) }
    LaunchedEffect(api, loadAttempt) {
        loading = true
        error = null
        try {
            val settings = api.suggestionSettings()
            saved = settings
            draft = settings
        } catch (e: Exception) {
            e.rethrowCancellation()
            error = e.message ?: "Couldn’t load suggestion settings."
        } finally {
            loading = false
        }
    }
    val selected = draft
    val close = { if (!saving) onClose() }
    AlertDialog(
        onDismissRequest = close,
        title = { Text("Suggestion settings") },
        text = {
            Column(
                Modifier.heightIn(max = 320.dp).verticalScroll(rememberScrollState()),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                if (selected != null) {
                    Text("Applies to all profiles.", style = MaterialTheme.typography.bodySmall)
                    Text("People suggestions", style = MaterialTheme.typography.titleSmall)
                    Column(Modifier.selectableGroup()) {
                        for (mode in PeopleSuggestionMode.entries) {
                            val checked = selected.peopleMode == mode
                            Row(
                                Modifier.fillMaxWidth().selectable(checked, enabled = !saving, role = Role.RadioButton,
                                    onClick = { draft = selected.copy(peopleMode = mode) }).padding(vertical = 8.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(12.dp),
                            ) {
                                RadioButton(selected = checked, onClick = null, enabled = !saving)
                                Text(if (mode == PeopleSuggestionMode.Standard) "Standard" else "Stricter")
                            }
                        }
                    }
                    Row(
                        Modifier.fillMaxWidth().toggleable(selected.includePossibleGroups, enabled = !saving, role = Role.Switch,
                            onValueChange = { draft = selected.copy(includePossibleGroups = it) }).padding(vertical = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(12.dp),
                    ) {
                        Column(Modifier.weight(1f)) {
                            Text("Include possible group matches")
                            Text("Verified group matches are always included.", style = MaterialTheme.typography.bodySmall)
                        }
                        Switch(checked = selected.includePossibleGroups, onCheckedChange = null, enabled = !saving)
                    }
                }
                if (loading || saving) {
                    LinearProgressIndicator(Modifier.fillMaxWidth())
                    Text(if (saving) "Updating suggestions…" else "Loading settings…")
                }
                error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = {
            if (selected == null && error != null && !loading) {
                TextButton(onClick = { loadAttempt++ }) { Text("Retry") }
            } else {
                TextButton(enabled = selected != null && selected != saved && !loading && !saving, onClick = {
                    val settings = draft ?: return@TextButton
                    if (saving || settings == saved) return@TextButton
                    saving = true
                    error = null
                    scope.launch {
                        try {
                            api.setSuggestionSettings(settings)
                            onSaved()
                        } catch (e: Exception) {
                            e.rethrowCancellation()
                            error = e.message ?: "Couldn’t update suggestion settings."
                        } finally {
                            saving = false
                        }
                    }
                }) { Text("Save") }
            }
        },
        dismissButton = { TextButton(enabled = !saving, onClick = close) { Text("Cancel") } },
    )
}

@Composable
private fun SuggestionExplanation(onClose: () -> Unit) {
    AlertDialog(
        onDismissRequest = onClose,
        title = { Text("How merge suggestions work") },
        text = {
            Column(
                Modifier.heightIn(max = 360.dp).verticalScroll(rememberScrollState()),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Text("People", style = MaterialTheme.typography.titleSmall)
                Text("Standard compares whole name words, ignoring case, accents and punctuation. " +
                    "Stronger evidence, such as full names and contact cards, ranks higher.")
                Text("Standard can also suggest a match from profile pictures saved on this device, including directory entries and pictures on the same network. " +
                    "It skips blank, generic-looking, and widely shared pictures. You choose whether to merge.")
                Text("Stricter needs the same full name, with at least two words in the same order. " +
                    "A matching saved GitHub handle can qualify in either mode.")
                Text("Groups", style = MaterialTheme.typography.titleSmall)
                Text("Verified matches have the same complete member list. Possible matches use saved members " +
                    "in common and, in some cases, a matching group title.")
                Text("Recalculating and changing settings keep your earlier merges, splits and dismissals.")
            }
        },
        confirmButton = { TextButton(onClick = onClose) { Text("Done") } },
    )
}
