package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.draw.clip
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay

internal class ChatSearch {
    val field = SearchSession()
    val open get() = field.searching
    var network by mutableStateOf<String?>(null)
        private set
    private var pickRevision = 0

    fun pickNetwork(network: String) {
        this.network = nextType(this.network, network)
    }

    fun claimPick(): () -> Boolean {
        val revision = ++pickRevision
        val query = field.query
        val type = field.type
        val source = network
        return { open && pickRevision == revision && field.query == query && field.type == type && network == source }
    }

    fun close() {
        pickRevision++
        network = null
        field.exit()
    }
}

@Composable
internal fun rememberChatSearch(id: Long): ChatSearch {
    val search = remember(id) { ChatSearch() }
    PlatformBackHandler(enabled = search.open, onBack = search::close)
    return search
}

@Composable
internal fun ChatSearchButton(search: ChatSearch) {
    IconButton(onClick = { if (search.open) search.close() else search.field.open() }) {
        Icon(Glyphs.Search, contentDescription = "Search in conversation", modifier = Modifier.size(22.dp))
    }
}

/** Returns true when results occupy the timeline's space. */
@Composable
internal fun ChatSearchPanel(
    api: Api,
    search: ChatSearch,
    hint: String,
    networks: List<String>,
    initialNetworks: List<String> = emptyList(),
    accountIds: List<String> = emptyList(),
    modifier: Modifier,
    fetch: suspend (TimelineQuery) -> List<TimelineEntry>,
    onPick: (TimelineEntry) -> Unit,
): Boolean {
    val focus = remember { FocusRequester() }
    val keyboard = LocalSoftwareKeyboardController.current
    LaunchedEffect(search.field.focusRequests) {
        focus.requestFocus()
        keyboard?.show()
    }
    HubSearchBar(search.field, focus, onExit = search::close, hint = hint)
    SearchFilterRow(searchChips(emptyList()), selected = { search.field.type == it }, onPick = search.field::pick)
    val choices = networks.filter { it.isNotBlank() && (initialNetworks.isEmpty() || it in initialNetworks) }.distinct()
    val network = search.network.takeIf { choices.size > 1 && it in choices }
    if (choices.size > 1) {
        SearchFilterRow(choices.map { it to networkLabel(it) },
            selected = { it == network }, onPick = search::pickNetwork,
            icon = { NetworkIcon(it, 18) })
    }
    if (!search.field.showsResults && network == null) return false

    val query = TimelineQuery(
        networks = network?.let(::listOf) ?: initialNetworks,
        accountIds = accountIds,
        query = search.field.query,
        types = listOfNotNull(search.field.type),
        search = true,
        limit = 100,
    )
    var results by remember(query) { mutableStateOf(emptyList<TimelineEntry>()) }
    var loading by remember(query) { mutableStateOf(true) }
    var error by remember(query) { mutableStateOf(false) }
    var revision by remember { mutableStateOf(0) }
    LaunchedEffect(api, query) {
        api.client.events.collect {
            if (it.type() in setOf("item.added", "item.changed", "hub.changed", "blast.changed")) {
                results = emptyList()
                revision++
            }
        }
    }
    LaunchedEffect(api, query, revision) {
        loading = true
        error = false
        delay(200)
        try {
            results = fetch(query).filter { it.item?.redacted != true }
        } catch (e: Exception) {
            e.rethrowCancellation()
            error = true
        } finally {
            loading = false
        }
    }
    TimelineSearchResults(api, isVisualSearchType(query.types.singleOrNull()), results, loading, modifier, error) {
        keyboard?.hide()
        onPick(it)
    }
    return true
}

@Composable
internal fun searchHighlightModifier(highlighted: Boolean): Modifier =
    if (highlighted) Modifier.clip(RoundedCornerShape(16.dp))
        .background(MaterialTheme.colorScheme.primary.copy(alpha = 0.10f))
    else Modifier
