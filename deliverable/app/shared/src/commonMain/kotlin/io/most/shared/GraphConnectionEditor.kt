package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal const val AddedByYouConnectionSource = "added_by_you"

@Serializable
data class GraphManualRelationship(val id: Long, val label: String)

internal data class ManualConnectionEdit(
    val person: GraphPerson? = null,
    val relationship: GraphManualRelationship? = null,
)

internal suspend fun Api.changeGraphConnection(
    profileId: String,
    personId: Long,
    otherId: Long,
    relationshipId: Long,
    label: String,
    remove: Boolean = false,
) {
    client.call(if (remove) "graph.connection.remove" else "graph.connection.save", buildJsonObject {
        put("profile_id", profileId)
        put("person_id", personId)
        put("other_id", otherId)
        if (relationshipId > 0) put("id", relationshipId)
        if (!remove) put("label", label)
    })
}

@Composable
internal fun GraphConnectionEditor(
    api: Api,
    profileId: String,
    personId: Long,
    edit: ManualConnectionEdit,
    onDismiss: () -> Unit,
    onSaved: () -> Unit,
) {
    var target by remember(edit) { mutableStateOf(edit.person) }
    var label by remember(edit) { mutableStateOf(edit.relationship?.label.orEmpty()) }
    var query by remember(edit) { mutableStateOf("") }
    var results by remember(edit) { mutableStateOf<List<PersonSummary>?>(null) }
    var error by remember(edit) { mutableStateOf<String?>(null) }
    var saving by remember(edit) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val existing = edit.relationship
    LaunchedEffect(api, profileId, personId, query, target) {
        if (target != null) return@LaunchedEffect
        results = null
        error = null
        val term = query.trim()
        delay(180)
        try {
            results = api.searchPeopleCandidates(term, profileId, PeopleCandidateMode.Audience, limit = 40)
                .filterNot { it.id == personId || it.isSelf }
        } catch (e: Exception) {
            e.rethrowCancellation()
            error = "Couldn't search contacts"
        }
    }
    AlertDialog(
        onDismissRequest = { if (!saving) onDismiss() },
        title = { Text(if (existing == null) "Add connection" else "Edit connection") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                val person = target
                if (person == null) {
                    SharedSearchField(query, { query = it }, "Search contacts")
                    val matches = results
                    when {
                        matches == null && error == null -> Text("Searching…")
                        matches?.isEmpty() == true -> Text("No matching contacts")
                        !matches.isNullOrEmpty() -> LazyColumn(Modifier.fillMaxWidth().heightIn(max = 260.dp)) {
                            items(matches, key = { it.id }) { match ->
                                CandidatePersonRow(match, api, onClick = {
                                    target = GraphPerson(match.id, match.displayName, match.avatar)
                                    error = null
                                }, showIdentities = true)
                            }
                        }
                    }
                } else {
                    Text(person.name, style = MaterialTheme.typography.titleSmall)
                    if (existing == null) TextButton(onClick = { target = null }, enabled = !saving) { Text("Choose another contact") }
                    OutlinedTextField(label, { label = it; error = null }, Modifier.fillMaxWidth(), singleLine = true,
                        enabled = !saving, label = { Text("Relationship") }, placeholder = { Text("e.g. Former classmates") })
                    Text("This connection is saved in this profile on this device.", style = MaterialTheme.typography.bodySmall)
                }
                error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
            }
        },
        confirmButton = {
            TextButton(
                enabled = target != null && label.isNotBlank() && !saving,
                onClick = {
                    val other = target ?: return@TextButton
                    saving = true
                    scope.launch {
                        try {
                            api.changeGraphConnection(profileId, personId, other.id, existing?.id ?: 0, label)
                            onSaved()
                        } catch (e: Exception) {
                            e.rethrowCancellation()
                            error = e.message ?: "Couldn't save connection"
                        } finally {
                            saving = false
                        }
                    }
                },
            ) { Text(if (saving) "Saving…" else "Save") }
        },
        dismissButton = { TextButton(onClick = onDismiss, enabled = !saving) { Text("Cancel") } },
    )
}
