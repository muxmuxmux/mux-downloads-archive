package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/**
 * The Merge contacts screen (people.md): search persons and identities across all networks, select
 * several and merge them. Opened from a person, that person is preselected.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun MergeScreen(
    api: Api,
    preselect: List<Long>,
    onBack: () -> Unit,
    onDone: (Long) -> Unit,
) {
    var query by remember { mutableStateOf("") }
    var results by remember { mutableStateOf<List<PersonSummary>>(emptyList()) }
    val selected = remember { mutableStateListOf<PersonSummary>() }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()

    LaunchedEffect(preselect) {
        for (id in preselect) {
            try {
                val p = api.person(id)
                if (selected.none { it.id == p.id }) {
                    selected.add(PersonSummary(p.id, p.displayName, p.avatar, p.isSelf, p.networks, p.identities))
                }
            } catch (e: Exception) { e.rethrowCancellation();
                error = e.message
            }
        }
    }
    LaunchedEffect(query) {
        delay(if (query.isBlank()) 0 else 250)
        results = try { api.searchPeopleCandidates(query, null, PeopleCandidateMode.Merge, limit = 80) } catch (e: Exception) { e.rethrowCancellation(); error = e.message; emptyList() }
    }

    fun toggle(p: PersonSummary) {
        val i = selected.indexOfFirst { it.id == p.id }
        if (i >= 0) selected.removeAt(i) else selected.add(p)
    }

    Scaffold(topBar = {
        TopAppBar(
            title = { Text("Merge contacts") },
            navigationIcon = { BackIconButton(onBack) },
        )
    }) { padding ->
        val selectedIds = selected.map(PersonSummary::id)
        val shown = retainedSearchRows(results, selectedIds, selected, PersonSummary::id)
        Column(Modifier.padding(padding).fillMaxSize().imePadding()) {
            SharedSearchField(query, { query = it }, "Search by name, phone, email or handle",
                modifier = Modifier.padding(horizontal = 12.dp, vertical = 6.dp), enabled = !busy)
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(horizontal = 12.dp)) }
            LazyColumn(Modifier.weight(1f).fillMaxWidth()) {
                if (selectedIds.isNotEmpty()) item { SectionLabel("Selected (${selectedIds.size})") }
                items(shown, key = PersonSummary::id) { p ->
                    CandidatePersonRow(p, api, selected = p.id in selectedIds, showIdentities = true, enabled = !busy,
                        onClick = { toggle(p) })
                    HorizontalDivider(thickness = 0.5.dp)
                }
            }
            if (selectedIds.isNotEmpty()) {
                Button(enabled = !busy && selectedIds.size >= 2, modifier = Modifier.fillMaxWidth().padding(12.dp), onClick = {
                    busy = true
                    scope.launch {
                        try {
                            onDone(api.merge(selectedIds).personId)
                        } catch (e: Exception) {
                            e.rethrowCancellation()
                            error = e.message
                        } finally {
                            busy = false
                        }
                    }
                }) { Text("Merge ${selectedIds.size}") }
            }
        }
    }
}
