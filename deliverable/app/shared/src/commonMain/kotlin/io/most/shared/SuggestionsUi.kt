package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.Checkbox
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.Channel.Factory.CONFLATED
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

// The person and group suggestion cards (views.md "Merge suggestions page").

/** The person cards of the core's clusters. */
fun personCards(clusters: List<ClusterView>): List<SuggestionCard<PersonSummary>> =
    clusters.filter { it.persons.size >= 2 }.map { SuggestionCard("p:" + it.id, it.persons) }

/** How many suggestion cards are open, for the Settings and overflow badges. */
suspend fun Api.suggestionCardCount(profileId: String): Int =
    suggestionClusters(profileId).size + groupCards(groupSuggestions(profileId)).size

/**
 * The open person clusters and group suggestions, kept current from the core's events, with the
 * cards that stay after a merge and the cards the user skipped for now. Shared by the People page
 * and the Suggestions route.
 */
class SuggestionsState internal constructor(private val scope: CoroutineScope, private val profileId: String) {
    var clusters by mutableStateOf<List<ClusterView>?>(null)
        internal set
    private var loadedGroupCards by mutableStateOf<List<GroupSuggestionCard>>(emptyList())
    var error by mutableStateOf<String?>(null)
        internal set
    /** Account names by account ID, for a Slack candidate's workspace. */
    var accountNames by mutableStateOf<Map<String, String>>(emptyMap())
        internal set
    /** Card keys skipped for now (people.md "Suggestions"). */
    internal val skipped = mutableStateListOf<String>()
    internal val personLeftovers = mutableStateListOf<SuggestionCard<PersonSummary>>()
    internal val mergingPersonCards = mutableStateListOf<String>()
    /** Cards taken away at once by Merge or Dismiss while saving; restored if saving fails. */
    internal val pendingRemoval = mutableStateListOf<String>()
    /** The latest card merge or dismiss that Undo can reverse (views.md "Merge suggestions page"). */
    var lastUndo by mutableStateOf<SuggestionUndo?>(null)
        internal set
    /** True for half a second after the shown cards change, so a tap never lands on a moved card. */
    var tapGuard by mutableStateOf(false)
        internal set
    internal var groupReview by mutableStateOf<GroupMergeReview?>(null)
        private set
    internal var mergingGroups by mutableStateOf(false)
        private set
    internal var groupReviewError by mutableStateOf<String?>(null)
        private set
    internal var recalculating by mutableStateOf(false)
        private set
    internal var recalculationError by mutableStateOf<String?>(null)
        private set
    internal val refresh = Channel<Unit>(CONFLATED)
    private val reloadLock = Mutex()

    val personCardList: List<SuggestionCard<PersonSummary>>
        get() = arrangeCards(personCards(clusters.orEmpty()), personLeftovers, { it.id }, skipped.toSet() + pendingRemoval)
    internal val groupCardList: List<GroupSuggestionCard>
        get() = loadedGroupCards.filterNot { it.key in skipped || it.key in pendingRemoval }

    /** The number of open cards. */
    val count: Int get() = personCardList.size + groupCardList.size

    internal fun loaded(c: List<ClusterView>, g: List<GroupSuggestionView>) {
        clusters = c
        loadedGroupCards = groupCards(g)
        error = null
        val keepP = pruneLeftovers(personCards(c), personLeftovers.toList(), { it.id })
        personLeftovers.clear(); personLeftovers.addAll(keepP)
    }

    internal fun requestRecalculation() {
        if (recalculating) return
        recalculating = true
        recalculationError = null
        refresh.trySend(Unit)
    }

    // Event refreshes and action refreshes share one order, so a read started before Undo
    // cannot replace the restored card after the Undo refresh has already loaded it.
    internal suspend fun reload(api: Api) = reloadLock.withLock {
        val force = recalculating
        try {
            if (force) api.recalculateSuggestions(profileId)
            loaded(api.suggestionClusters(profileId), api.groupSuggestions(profileId))
        } catch (e: Exception) {
            e.rethrowCancellation()
            if (force) recalculationError = e.message ?: "Couldn’t recalculate suggestions."
            else error = e.message ?: "Couldn’t load suggestions."
        } finally {
            if (force) recalculating = false
        }
    }

    internal fun act(block: suspend () -> Unit) {
        scope.launch { try { block(); refresh.trySend(Unit) } catch (e: Exception) { e.rethrowCancellation(); error = e.message } }
    }

    /**
     * Merges the ticked members of a person card; the rest stay as a card while two or more
     * remain. The card leaves at once and comes back in its place if saving fails.
     */
    fun mergePersons(api: Api, card: SuggestionCard<PersonSummary>, sel: CardSelection) {
        if (card.key in mergingPersonCards) return
        mergingPersonCards += card.key
        pendingRemoval += card.key
        scope.launch {
            try {
                val result = api.mergeCluster(sel.chosen, sel.rest, profileId)
                personLeftovers.removeAll { it.key == card.key }
                leftoverAfterMerge(card, sel.chosen, { it.id }, "p:")?.let { personLeftovers.add(it) }
                lastUndo = SuggestionUndo("Merged ${sel.chosen.size} contacts", result.undo).takeIf { result.undo.isNotEmpty() }
                error = null
                reload(api)
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = "Couldn’t merge. The suggestion is back."
            } finally {
                mergingPersonCards -= card.key
                pendingRemoval -= card.key
            }
        }
    }

    /** Dismisses the rest of a person card: every member against every other, at once, restored if it fails. */
    fun dismissPersons(api: Api, card: SuggestionCard<PersonSummary>) {
        if (card.key in pendingRemoval) return
        pendingRemoval += card.key
        scope.launch {
            try {
                val undo = api.dismissCluster(card.members.map { it.id })
                personLeftovers.removeAll { it.key == card.key }
                lastUndo = SuggestionUndo("Suggestion dismissed", undo).takeIf { undo.isNotEmpty() }
                error = null
                reload(api)
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = "Couldn’t dismiss. The suggestion is back."
            } finally {
                pendingRemoval -= card.key
            }
        }
    }

    /** Reverses the latest card merge or dismiss. */
    fun undoLast(api: Api) {
        val undo = lastUndo ?: return
        lastUndo = null
        scope.launch {
            try {
                api.undoPeopleOps(undo.ops)
                error = null
                reload(api)
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message ?: "Couldn’t undo."
            }
        }
    }

    internal fun reviewGroups(review: GroupMergeReview) {
        groupReview = review
        groupReviewError = null
    }

    internal fun closeGroupReview() {
        if (!mergingGroups) groupReview = null
    }

    internal fun confirmGroupMerge(api: Api) {
        val review = groupReview ?: return
        if (mergingGroups) return
        mergingGroups = true
        groupReviewError = null
        scope.launch {
            try {
                api.mergeGroupSuggestions(profileId, review)
                groupReview = null
            } catch (e: Exception) {
                e.rethrowCancellation()
                groupReviewError = e.message ?: "Couldn’t merge the selected groups."
            } finally {
                mergingGroups = false
                refresh.trySend(Unit)
            }
        }
    }

    /** Dismisses the displayed pair suggestions in this card. */
    internal fun dismissGroups(api: Api, card: GroupSuggestionCard) = act {
        for (pair in card.pairs) api.dismissGroupSuggestion(pair.id, profileId)
    }
}

private val suggestionRefreshEvents = setOf("account.changed", "conversation.changed", "profiles.changed", "core.ready")

@Composable
fun rememberSuggestions(api: Api): SuggestionsState {
    val scope = rememberCoroutineScope()
    val profiles = LocalProfiles.current
    val profileId = profiles?.scopeId ?: EverythingProfileId
    val profileReady = profiles?.loaded != false
    val s = remember(api, profileId) { SuggestionsState(scope, profileId) }
    LaunchedEffect(s, profileReady) {
        if (!profileReady) return@LaunchedEffect
        launch {
            api.client.events.collect {
                if (it.isPeopleEvent() || it.type() in suggestionRefreshEvents) s.refresh.trySend(Unit)
            }
        }
        launch {
            try { s.accountNames = api.accounts().associate { it.id to it.remoteName } } catch (e: Exception) { e.rethrowCancellation() }
        }
        s.refresh.trySend(Unit)
        s.refresh.receiveAsFlow().collect {
            s.reload(api)
            delay(300)
        }
    }
    return s
}

/** The Suggestions route (people.md), for deep links: the same cards as the People page, on their own. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SuggestionsScreen(
    api: Api,
    onBack: () -> Unit,
    onOpenPerson: (Long) -> Unit,
    onOpenGroup: (Long) -> Unit = {},
) {
    val s = rememberSuggestions(api)
    var showDismissed by rememberSaveable { mutableStateOf(false) }
    if (showDismissed) {
        DismissedSuggestionsScreen(api, onBack = { showDismissed = false }, onOpenPerson, onOpenGroup)
        return
    }
    GroupMergeReviewDialog(s, api)
    SuggestionTapGuard(s)
    Scaffold(snackbarHost = { SuggestionUndoBar(s, api) }, topBar = {
        TopAppBar(
            title = { Text("Merge suggestions") },
            navigationIcon = { BackIconButton(onBack) },
            actions = { SuggestionActions(s, api, onShowDismissed = { showDismissed = true }) },
        )
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize()) {
            PhoneContactsCard(showWhenOn = false)
            SuggestionRecalculationStatus(s)
            s.error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(12.dp)) }
            when {
                s.clusters == null -> Text("Loading…", modifier = Modifier.padding(16.dp))
                s.count == 0 -> Text("No suggested merges right now.", modifier = Modifier.padding(16.dp))
                else -> LazyColumn(Modifier.fillMaxSize(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    suggestionCards(s, api, onOpenPerson, onOpenGroup)
                }
            }
        }
    }
}

/** Merge suggestions opened from Settings and the inbox. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PeoplePage(
    api: Api,
    onBack: () -> Unit,
    onOpenPerson: (Long) -> Unit,
    onOpenGroup: (Long) -> Unit,
) {
    val s = rememberSuggestions(api)
    var showDismissed by rememberSaveable { mutableStateOf(false) }
    if (showDismissed) {
        DismissedSuggestionsScreen(api, onBack = { showDismissed = false }, onOpenPerson, onOpenGroup)
        return
    }
    GroupMergeReviewDialog(s, api)
    SuggestionTapGuard(s)
    Scaffold(snackbarHost = { SuggestionUndoBar(s, api) }, topBar = {
        TopAppBar(
            title = { Text("Merge suggestions") },
            navigationIcon = { IconButton(onClick = onBack) { Icon(Glyphs.Back, contentDescription = "Back", modifier = Modifier.size(22.dp)) } },
            actions = { SuggestionActions(s, api, onShowDismissed = { showDismissed = true }) },
        )
    }) { padding ->
        LazyColumn(Modifier.padding(padding).fillMaxSize(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            if (s.recalculating || s.recalculationError != null) {
                item(key = "recalculation") { SuggestionRecalculationStatus(s) }
            }
            s.error?.let { e -> item(key = "error") { Text(e, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(horizontal = 12.dp)) } }
            val n = s.count
            item(key = "header") {
                Text(
                    when {
                        s.clusters == null -> "Loading…"
                        n == 0 -> "No suggested merges right now."
                        n == 1 -> "1 suggested merge"
                        else -> "$n suggested merges"
                    },
                    fontWeight = if (n > 0) FontWeight.Medium else FontWeight.Normal,
                    color = if (n > 0) MaterialTheme.colorScheme.onSecondaryContainer else MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.fillMaxWidth()
                        .let { if (n > 0) it.background(MaterialTheme.colorScheme.secondaryContainer) else it }
                        .padding(horizontal = 16.dp, vertical = 10.dp),
                )
            }
            suggestionCards(s, api, onOpenPerson, onOpenGroup)
            item(key = "end") { Spacer(Modifier.size(16.dp)) }
        }
    }
}

@Composable
private fun SuggestionRecalculationStatus(state: SuggestionsState) {
    if (state.recalculating) {
        Row(
            Modifier.padding(horizontal = 16.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
            Text("Recalculating suggestions…", style = MaterialTheme.typography.bodyMedium)
        }
    }
    state.recalculationError?.let {
        Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(horizontal = 16.dp, vertical = 10.dp))
    }
}

/** The suggestion cards as list items: group cards, then person cards (people.md "Suggestions"). */
/** At most this many suggestion cards show at once (views.md "Merge suggestions page"). */
const val VisibleSuggestionCards = 4

/** The cards on screen, in order (group cards first), and how many more wait. Display only. */
data class VisibleSuggestions<G, P>(val groups: List<G>, val persons: List<P>, val more: Int)

fun <G, P> visibleSuggestionCards(groups: List<G>, persons: List<P>, limit: Int = VisibleSuggestionCards): VisibleSuggestions<G, P> {
    val shownGroups = groups.take(limit)
    val shownPersons = persons.take(limit - shownGroups.size)
    return VisibleSuggestions(shownGroups, shownPersons, groups.size + persons.size - shownGroups.size - shownPersons.size)
}

/** The line under the shown cards: "1 more suggestion", "6 more suggestions". */
fun moreSuggestionsLine(more: Int): String = "$more more ${if (more == 1) "suggestion" else "suggestions"}"

fun LazyListScope.suggestionCards(
    state: SuggestionsState,
    api: Api,
    onOpenPerson: (Long) -> Unit,
    onOpenGroup: (Long) -> Unit,
) {
    // Up to 4 at a time; the next moves up when one is merged, dismissed or skipped.
    val visible = visibleSuggestionCards(state.groupCardList, state.personCardList)
    items(visible.groups, key = { it.key }) { card ->
        ClusterCard(
            key = card.key,
            heading = card.heading,
            reasons = card.evidence,
            members = card.members,
            memberId = { it.id },
            member = { c -> GroupCandidate(api, c, onOpen = { onOpenGroup(c.id) }) },
            onMerge = { selection -> card.review(selection)?.let(state::reviewGroups) },
            onDismiss = { state.dismissGroups(api, card) },
            onSkip = { state.skipped += card.key },
            canMerge = { card.review(it) != null },
            review = true,
            actionsEnabled = !state.tapGuard,
        )
    }
    items(visible.persons, key = { it.key }) { card ->
        val cluster = state.clusters.orEmpty().firstOrNull { "p:" + it.id == card.key }
        val details = state.clusters.orEmpty().flatMap { it.details }.associateBy { it.personId }
        ClusterCard(
            key = card.key,
            heading = cardHeader(cluster?.title?.ifBlank { null } ?: card.members.first().displayName, card.members.size),
            reasons = cluster?.reasons.orEmpty(),
            members = card.members,
            memberId = { it.id },
            member = { p -> PersonCandidate(api, p, details[p.id], state.accountNames, onOpen = { onOpenPerson(p.id) }) },
            onMerge = { sel -> state.mergePersons(api, card, sel) },
            merging = card.key in state.mergingPersonCards,
            onDismiss = { state.dismissPersons(api, card) },
            onSkip = { state.skipped += card.key },
            actionsEnabled = !state.tapGuard,
        )
    }
    if (visible.more > 0) item(key = "more-suggestions") {
        Text(moreSuggestionsLine(visible.more), style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp))
    }
}

@Composable
internal fun GroupCandidate(api: Api, conversation: Conversation, onOpen: (() -> Unit)? = null) {
    val accounts = LocalAccounts.current
    val account = accounts.firstOrNull { it.id == conversation.accountId }
    val label = account?.prefs?.label?.takeIf { it.isNotBlank() }
        ?: account?.remoteName?.takeIf { it.isNotBlank() && accounts.count { a -> a.network == conversation.network } > 1 }
        ?: accountLabel(accounts, conversation.accountId)
    val detail = listOfNotNull(
        networkLabel(conversation.network),
        label,
        memberActivity(conversation.lastActivityTs, 0, MinuteClock.now).ifBlank { null },
    ).distinct().joinToString(" · ")
    val title = conversation.title.ifBlank { "Unnamed group" }
    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(vertical = 4.dp)) {
        Avatar(title, conversation.network, conversation.avatar, api, size = 36)
        Column(Modifier.padding(start = 10.dp).weight(1f)) {
            Text(title, fontWeight = FontWeight.Medium, maxLines = 2, overflow = TextOverflow.Ellipsis,
                modifier = if (onOpen == null) Modifier else Modifier.clickable(onClick = onOpen))
            Text(detail, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
    }
}

@Composable
private fun GroupMergeReviewDialog(state: SuggestionsState, api: Api) {
    val review = state.groupReview ?: return
    GroupMergeReviewDialog(api, review.conversations, state.mergingGroups, state.groupReviewError,
        onDismiss = state::closeGroupReview, onConfirm = { state.confirmGroupMerge(api) },
        leavesUncheckedApart = review.dismissSuggestionIds.isNotEmpty())
}

@Composable
internal fun GroupMergeReviewDialog(
    api: Api,
    conversations: List<Conversation>,
    merging: Boolean,
    error: String?,
    onDismiss: () -> Unit,
    onConfirm: () -> Unit,
    leavesUncheckedApart: Boolean = false,
) {
    AlertDialog(
        onDismissRequest = { if (!merging) onDismiss() },
        title = { Text("Merge ${conversations.size} groups?") },
        text = {
            Column(
                Modifier.heightIn(max = 320.dp).verticalScroll(rememberScrollState()),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Text("This changes how the conversations appear in mux. Each original chat stays on its network.")
                conversations.forEach { GroupCandidate(api, it) }
                if (leavesUncheckedApart) {
                    Text("Unchecked chats will stay separate and won’t be suggested against this merged group again.")
                }
                error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = {
            TextButton(enabled = !merging, onClick = onConfirm) {
                Text(if (merging) "Merging…" else "Merge groups")
            }
        },
        dismissButton = {
            TextButton(enabled = !merging, onClick = onDismiss) { Text("Cancel") }
        },
    )
}

/**
 * A card offers Merge, Dismiss and Skip. Larger cards let the user choose which members to merge.
 */
@Composable
fun <M> ClusterCard(
    key: String,
    heading: String,
    reasons: List<String>,
    members: List<M>,
    memberId: (M) -> Long,
    member: @Composable (M) -> Unit,
    onMerge: (CardSelection) -> Unit,
    onDismiss: (() -> Unit)?,
    onSkip: () -> Unit,
    canMerge: (CardSelection) -> Boolean = { it.canMerge },
    review: Boolean = false,
    merging: Boolean = false,
    unavailableReason: String = "Choose groups supported by the same suggestion.",
    /** False briefly after the shown cards change, so a tap never lands on a card that moved. */
    actionsEnabled: Boolean = true,
) {
    val ids = members.map(memberId)
    var selection by remember(key) { mutableStateOf(CardSelection(ids)) }
    val sel = selection.reconcile(ids)
    val ready = canMerge(sel)
    Card(Modifier.fillMaxWidth().padding(horizontal = 12.dp)) {
        Column(Modifier.padding(vertical = 6.dp)) {
            Text(heading, fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis,
                modifier = Modifier.padding(horizontal = 12.dp, vertical = 2.dp))
            if (reasons.isNotEmpty()) Text(reasons.joinToString(" · "), style = MaterialTheme.typography.labelSmall,
                color = MaterialTheme.colorScheme.primary, modifier = Modifier.padding(horizontal = 12.dp))
            for (m in members) {
                val id = memberId(m)
                val rowModifier = if (sel.showsCheckboxes) {
                    Modifier.clickable(enabled = !merging) { selection = sel.toggle(id) }.padding(end = 8.dp)
                } else Modifier.padding(horizontal = 12.dp)
                Row(Modifier.fillMaxWidth().then(rowModifier), verticalAlignment = Alignment.CenterVertically) {
                    if (sel.showsCheckboxes) {
                        Checkbox(checked = id in sel.ticked, enabled = !merging, onCheckedChange = { selection = sel.toggle(id) })
                    }
                    Column(Modifier.weight(1f)) { member(m) }
                }
            }
            if (sel.canMerge && !ready) Text(unavailableReason,
                style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(horizontal = 12.dp))
            Row(Modifier.fillMaxWidth().padding(horizontal = 8.dp), horizontalArrangement = Arrangement.spacedBy(4.dp),
                verticalAlignment = Alignment.CenterVertically) {
                Button(enabled = ready && !merging && actionsEnabled, onClick = { onMerge(sel) }) {
                    Text(when {
                        merging -> "Merging…"
                        review -> "Review merge"
                        sel.showsCheckboxes && sel.chosen.size > 1 -> "Merge ${sel.chosen.size}"
                        else -> "Merge"
                    })
                }
                if (onDismiss != null) TextButton(onClick = onDismiss, enabled = actionsEnabled) { Text("Dismiss") }
                Spacer(Modifier.weight(1f))
                TextButton(onClick = onSkip, enabled = actionsEnabled) { Text("Skip") }
            }
        }
    }
}

/**
 * One candidate person: picture, name, and one line per network with its glyph and the detail that
 * identifies it there, then when it was last active (people.md "Suggestions").
 */
@Composable
fun PersonCandidate(api: Api, p: PersonSummary, detail: MemberDetail?, accountNames: Map<String, String>, onOpen: () -> Unit) {
    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(vertical = 4.dp)) {
        Avatar(p.displayName, p.networks.firstOrNull { !it.endsWith("contacts") } ?: p.networks.firstOrNull() ?: "", p.avatar, api, size = 36)
        Spacer(Modifier.width(10.dp))
        Column(Modifier.weight(1f)) {
            Text(p.displayName.ifBlank { "Unknown" }, fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis,
                modifier = Modifier.clickable(onClick = onOpen))
            for (row in identityRows(p.identities).take(4)) {
                val ids = row.identities.map { it.id }.toSet()
                val names = detail?.accounts.orEmpty().filter { it.identityId in ids }.mapNotNull { accountNames[it.accountId] }
                val what = identityDetail(row.network, row.identities, names)
                val name = row.name.takeIf { it.isNotBlank() && it != p.displayName && it != what }
                val line = listOfNotNull(name, what.ifBlank { null }).joinToString(" · ").ifBlank { networkLabel(row.network) }
                Row(verticalAlignment = Alignment.CenterVertically) {
                    NetworkIcon(row.network, 13)
                    Text("  $line", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                        maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            val activity = memberActivity(p.lastActivityTs, detail?.messages ?: 0, MinuteClock.now)
            if (activity.isNotBlank()) Text(activity, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            // A directory person has no chat: say how it is known instead (directory.md "Provenance").
            if (p.tier == "directory") {
                val known = p.identities.mapNotNull { provenanceText(it.sources, it.network) }.distinct()
                if (known.isNotEmpty()) Text(known.joinToString(" · "), style = MaterialTheme.typography.labelSmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
    }
}

/** A card merge or dismiss Undo can reverse: its message and the ops it wrote. */
data class SuggestionUndo(val message: String, val ops: List<String>)

/** How long the Undo bar stays after a merge or dismiss. */
const val SuggestionUndoMillis = 10_000L

/** How long the cards ignore taps after the shown cards change. */
const val SuggestionTapGuardMillis = 500L

/** The keys of the cards on screen, in order: a change of this list starts the tap guard. */
fun shownSuggestionKeys(state: SuggestionsState): List<String> {
    val visible = visibleSuggestionCards(state.groupCardList, state.personCardList)
    return visible.groups.map { it.key } + visible.persons.map { it.key }
}

/** Turns on the tap guard for half a second whenever the shown cards change. */
@Composable
fun SuggestionTapGuard(state: SuggestionsState) {
    val keys = shownSuggestionKeys(state)
    var first by remember(state) { mutableStateOf(true) }
    LaunchedEffect(keys) {
        if (first) { first = false; return@LaunchedEffect }
        state.tapGuard = true
        delay(SuggestionTapGuardMillis)
        state.tapGuard = false
    }
}

/** The floating Undo bar above the bottom of the page, for about ten seconds after a merge or dismiss. */
@Composable
fun SuggestionUndoBar(state: SuggestionsState, api: Api, modifier: Modifier = Modifier) {
    val undo = state.lastUndo ?: return
    LaunchedEffect(undo) {
        delay(SuggestionUndoMillis)
        if (state.lastUndo == undo) state.lastUndo = null
    }
    androidx.compose.material3.Snackbar(
        modifier = modifier.padding(12.dp),
        action = { TextButton(onClick = { state.undoLast(api) }) { Text("Undo") } },
    ) { Text(undo.message) }
}

