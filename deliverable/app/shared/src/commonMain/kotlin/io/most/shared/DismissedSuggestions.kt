package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
private data class DismissedCandidate(
    val id: Long = 0,
    val name: String = "",
    val person: PersonSummary? = null,
    val detail: MemberDetail? = null,
    val conversation: Conversation? = null,
)

@Serializable
private data class DismissedSuggestion(
    val id: String,
    val at: Long,
    val group: Boolean,
    val candidates: List<DismissedCandidate>,
    val canMerge: Boolean,
)

@Serializable
private data class DismissedSuggestionsPage(val rows: List<DismissedSuggestion>, val nextOffset: Int = 0)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun DismissedSuggestionsScreen(api: Api, onBack: () -> Unit, onOpenPerson: (Long) -> Unit, onOpenGroup: (Long) -> Unit) {
    val profileId = LocalProfiles.current?.scopeId ?: EverythingProfileId
    val accounts = LocalAccounts.current
    val accountNames = remember(accounts) { accounts.mapNotNull { account ->
        accountLabel(accounts, account.id)?.let { account.id to it }
    }.toMap() }
    val scope = rememberCoroutineScope()
    var offset by remember(profileId) { mutableIntStateOf(0) }
    var nextOffset by remember(profileId) { mutableIntStateOf(0) }
    var retry by remember(profileId) { mutableIntStateOf(0) }
    var rows by remember(profileId) { mutableStateOf<List<DismissedSuggestion>>(emptyList()) }
    var hidden by remember(profileId) { mutableStateOf(emptySet<String>()) }
    var loading by remember(profileId) { mutableStateOf(true) }
    var failed by remember(profileId) { mutableStateOf(false) }
    var review by remember(profileId) { mutableStateOf<DismissedSuggestion?>(null) }
    var merging by remember(profileId) { mutableStateOf<String?>(null) }
    var error by remember(profileId) { mutableStateOf<String?>(null) }

    PlatformBackHandler(enabled = LocalScreenActive.current, onBack = onBack)
    LaunchedEffect(api, profileId, offset, retry) {
        loading = true
        failed = false
        try {
            val page = api.client.request<DismissedSuggestionsPage>("people.dismissed_suggestions", buildJsonObject {
                put("profile_id", profileId)
                put("offset", offset)
            })
            rows = if (offset == 0) page.rows else (rows + page.rows).distinctBy { it.id }
            nextOffset = page.nextOffset
        } catch (e: Exception) {
            e.rethrowCancellation()
            failed = true
        } finally {
            loading = false
        }
    }

    fun merge(row: DismissedSuggestion, ids: List<Long>) {
        if (merging != null) return
        merging = row.id
        error = null
        scope.launch {
            try {
                if (row.group) {
                    api.client.call("people.merge_dismissed_groups", buildJsonObject {
                        put("id", row.id)
                        put("profile_id", profileId)
                        put("conversation_ids", longs(ids))
                    })
                } else {
                    api.mergeCluster(ids, emptyList(), profileId)
                }
                hidden += row.id
                review = null
                offset = 0
                retry++
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message ?: "Couldn’t merge this suggestion."
            } finally {
                merging = null
            }
        }
    }

    review?.let { row ->
        GroupMergeReviewDialog(api, row.candidates.mapNotNull { it.conversation }, merging != null, error,
            onDismiss = { review = null; error = null }, onConfirm = { merge(row, row.candidates.map { it.id }) })
    }
    val visible = rows.filterNot { it.id in hidden }
    Scaffold(topBar = {
        TopAppBar(title = { Text("Dismissed suggestions") }, navigationIcon = { BackIconButton(onBack) })
    }) { padding ->
        LazyColumn(Modifier.padding(padding).fillMaxSize(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            if (review == null) error?.let { message ->
                item { Text(message, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(16.dp)) }
            }
            items(visible, key = { it.id }) { row ->
                val name = row.candidates.firstNotNullOfOrNull {
                    it.person?.displayName?.ifBlank { null } ?: it.name.ifBlank { null }
                }.orEmpty()
                ClusterCard(
                    key = row.id,
                    heading = cardHeader(name, row.candidates.size),
                    reasons = listOf("Dismissed · " + calendarDate(row.at, MinuteClock.now)),
                    members = row.candidates.withIndex().toList(),
                    memberId = { (index, candidate) -> candidate.id.takeIf { it != 0L } ?: -(index + 1L) },
                    member = { (_, candidate) ->
                        val person = candidate.person
                        val group = candidate.conversation
                        when {
                            person != null -> PersonCandidate(api, person, candidate.detail, accountNames) { onOpenPerson(person.id) }
                            group != null -> GroupCandidate(api, group) { onOpenGroup(group.id) }
                            else -> Text(candidate.name.ifBlank { if (row.group) "Group unavailable" else "Contact unavailable" },
                                modifier = Modifier.padding(vertical = 6.dp))
                        }
                    },
                    onMerge = { selection ->
                        if (merging == null) {
                            error = null
                            if (row.group) review = row else merge(row, selection.chosen)
                        }
                    },
                    onDismiss = null,
                    onSkip = { hidden += row.id },
                    canMerge = { it.canMerge && row.canMerge },
                    review = row.group,
                    merging = merging == row.id,
                    unavailableReason = "The original pair is no longer available to merge.",
                )
            }
            item(key = "dismissed-status") {
                when {
                    loading -> Text("Loading…", modifier = Modifier.padding(16.dp))
                    failed -> TextButton(onClick = { retry++ }) { Text("Couldn’t load dismissed suggestions. Retry") }
                    nextOffset > 0 -> TextButton(onClick = { offset = nextOffset }) { Text("Load more") }
                    visible.isEmpty() -> Text("No dismissed suggestions.", modifier = Modifier.padding(16.dp))
                }
            }
        }
    }
}
