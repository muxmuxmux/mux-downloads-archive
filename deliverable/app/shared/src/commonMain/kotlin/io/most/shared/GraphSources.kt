package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch

// Add more sources (graph.md "Add more sources"): the sources that feed the people graph and are
// not on yet, each with the action that already turns it on elsewhere. Nothing here turns a source
// on by itself.

/** A source that feeds the people graph, with its one line on what it adds. */
enum class PeopleSource(val title: String, val line: String) {
    Contacts("Phone contacts", "Links chats and email to the same person by number and address, with birthdays and addresses."),
    CallHistory("Call history", "Who called whom, beside their chats."),
    Calendar("Phone calendar", "Meetings, which link the people in them."),
    Sms("Text messages", "SMS conversations from the phone."),
    GooglePhotos("Google Photos", "Faces, places and dates from a Takeout export."),
    Email("Email", "Shared email threads and signatures."),
}

/** One row of the sheet: the source and whether it is already on. */
data class PeopleSourceRow(val source: PeopleSource, val on: Boolean)

/** What the device and the accounts say about each source. */
data class PeopleSourceStates(
    val deviceSources: Boolean = true,
    val contacts: ContactsAccess = ContactsAccess.Unavailable,
    val calls: CallHistoryAccess = CallHistoryAccess.Unavailable,
    val calendar: CalendarAccess = CalendarAccess.Unavailable,
    val sms: PhoneSmsAccess = PhoneSmsAccess.Unavailable,
    val accounts: List<Account> = emptyList(),
)

/**
 * The sheet's rows: phone sources only where the device offers them (Text messages only where
 * Accounts offers it), then Google Photos and Email; connected ones are marked on.
 */
fun peopleSourceRows(s: PeopleSourceStates): List<PeopleSourceRow> = buildList {
    if (s.deviceSources) {
        if (s.contacts != ContactsAccess.Unavailable) add(PeopleSourceRow(PeopleSource.Contacts, s.contacts == ContactsAccess.On))
        if (s.calls != CallHistoryAccess.Unavailable) add(PeopleSourceRow(PeopleSource.CallHistory, s.calls == CallHistoryAccess.On))
        if (s.calendar != CalendarAccess.Unavailable) add(PeopleSourceRow(PeopleSource.Calendar, s.calendar == CalendarAccess.On))
        if (s.sms != PhoneSmsAccess.Unavailable) add(PeopleSourceRow(PeopleSource.Sms, s.sms == PhoneSmsAccess.Enabled))
    }
    val configured = configuredAccounts(s.accounts)
    add(PeopleSourceRow(PeopleSource.GooglePhotos, configured.any { it.network == GPhotosNetwork }))
    add(PeopleSourceRow(PeopleSource.Email, configured.any { it.kind == "email" }))
}

/** "Still syncing WhatsApp, Messenger…" while a chat or email account is on its first sync, else null. */
fun stillSyncingText(accounts: List<Account>): String? {
    val names = accounts.filter(::firstSyncing).map { accountNetworkLabel(it.network) }.distinct()
    return if (names.isEmpty()) null else "Still syncing ${names.joinToString(", ")}…"
}

/** The global pref that remembers the hub's one-time prompt was dismissed or used. */
const val SourcesPromptPrefKey = "graph.sources_prompt"

private val PromptExcludedNetworks = setOf(MuxAINetwork, PhoneSmsNetwork, PhoneNetwork, "androidcontacts")

/**
 * Whether the hub shows its one-time "Add more sources" card: not dismissed or used before, a chat
 * account has finished connecting, and at least one source is still off.
 */
fun sourcesPromptShown(accounts: List<Account>, pref: String?, rows: List<PeopleSourceRow>): Boolean =
    pref.isNullOrEmpty() && rows.any { !it.on } && accounts.any {
        it.kind == "chat" && it.network !in PromptExcludedNetworks && it.state in setOf("CONNECTED", "RUNNING")
    }

/** What the Map's empty note says (graph.md "Map"). */
sealed interface MapEmptyNote {
    /** Every placed person is a guess and the Guesses toggle hides them. */
    data class HiddenGuesses(val count: Int) : MapEmptyNote
    /** Nobody is placed; [syncing] is the "Still syncing…" line, if any. */
    data class Nobody(val syncing: String?) : MapEmptyNote
}

/**
 * The Map's empty note: none while a marker is visible or the Map is busy, searching, focused or
 * picking; hidden guesses when the toggle is what hides everyone; otherwise "Nobody on the map yet".
 */
fun mapEmptyNote(
    data: GraphMapData?, visibleMarkers: Int, guessesOn: Boolean, busy: Boolean, searching: Boolean,
    focused: Boolean, picking: Boolean, accounts: List<Account>,
): MapEmptyNote? {
    if (data == null || busy || visibleMarkers > 0 || searching || focused || picking) return null
    val hidden = if (guessesOn) 0 else data.people.values.count { it.tier == "guess" }
    return if (hidden > 0) MapEmptyNote.HiddenGuesses(hidden) else MapEmptyNote.Nobody(stillSyncingText(accounts))
}

fun hiddenGuessesText(count: Int): String =
    if (count == 1) "1 person placed from their phone number is hidden"
    else "$count people placed from their phone numbers are hidden"

/** Fewer people than this drawn on the Graph page shows its growth card. */
const val GraphGrowthThreshold = 10

/** The Graph page's small-graph card (graph.md "Graph page"): its buttons and where it sits. */
data class GraphGrowthCard(val showUnlinked: Boolean, val showMe: Boolean, val centred: Boolean, val syncing: String?)

/** The card for [drawnPeople] people drawn after the filters (the You node not counted), or null. */
fun graphGrowthCard(
    drawnPeople: Int, wantsUnlinked: Boolean, showMe: Boolean, canShowMe: Boolean, hidden: Boolean, accounts: List<Account>,
): GraphGrowthCard? {
    if (hidden || drawnPeople >= GraphGrowthThreshold) return null
    return GraphGrowthCard(showUnlinked = !wantsUnlinked, showMe = !showMe && canShowMe, centred = drawnPeople == 0,
        syncing = stillSyncingText(accounts))
}

const val GraphGrowthText = "Your graph grows from group chats, emails, meetings and photos you share with people."

/** The accounts, read again on every account change, for the syncing line and the sources sheet. */
@Composable
internal fun rememberAccountsList(api: Api): List<Account> {
    var accounts by remember(api) { mutableStateOf<List<Account>>(emptyList()) }
    LaunchedEffect(api) {
        suspend fun load() {
            try { accounts = api.accounts() } catch (e: Exception) { e.rethrowCancellation() }
        }
        load()
        api.client.events.collect { if (it.type() in AccountListEvents) load() }
    }
    return accounts
}

@Composable
private fun rememberPeopleSourceRows(accounts: List<Account>): List<PeopleSourceRow> {
    val contacts by PhoneContactsHook.access.collectAsState()
    val calls by CallHistoryHook.access.collectAsState()
    val calendar by CalendarHook.access.collectAsState()
    val sms by PhoneSmsHook.access.collectAsState()
    return remember(contacts, calls, calendar, sms, accounts) {
        peopleSourceRows(PeopleSourceStates(platformCapabilities.deviceSources, contacts, calls, calendar, sms, accounts))
    }
}

/** The Add more sources sheet. Each button runs the source's existing enable action. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AddSourcesSheet(accounts: List<Account>, onDismiss: () -> Unit) {
    val rows = rememberPeopleSourceRows(accounts)
    val calls by CallHistoryHook.access.collectAsState()
    val sms by PhoneSmsHook.access.collectAsState()
    ModalBottomSheet(onDismissRequest = onDismiss) {
        LazyColumn(contentPadding = PaddingValues(bottom = 24.dp), modifier = Modifier.heightIn(max = 560.dp)) {
            item {
                Text("Add more sources", style = MaterialTheme.typography.titleLarge, modifier = Modifier.padding(16.dp))
            }
            items(rows, key = { it.source.name }) { row ->
                Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        Text(row.source.title, style = MaterialTheme.typography.titleSmall)
                        Text(row.source.line, style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    Spacer(Modifier.width(12.dp))
                    if (row.on) Text("On", style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary)
                    else when (row.source) {
                        PeopleSource.Contacts -> Button(onClick = { PhoneContactsHook.request?.invoke() }) { Text("Use") }
                        PeopleSource.CallHistory ->
                            if (calls == CallHistoryAccess.Restricted) Unit
                            else Button(onClick = { CallHistoryHook.request?.invoke() }) { Text("Use") }
                        PeopleSource.Calendar -> Button(onClick = { CalendarHook.request?.invoke() }) { Text("Use") }
                        PeopleSource.Sms -> Button(onClick = { PhoneSmsHook.request?.invoke() }) {
                            Text(if (sms == PhoneSmsAccess.NeedsAccess) "Try again" else "Use")
                        }
                        PeopleSource.GooglePhotos -> Button(onClick = {
                            onDismiss()
                            AppNavigation.request(NavRequest.Settings(SettingsSection.GooglePhotos.key))
                        }) { Text("Set up") }
                        PeopleSource.Email -> Button(onClick = {
                            onDismiss()
                            AccountsPicker.openOnShow = true
                            AppNavigation.request(NavRequest.Settings(SettingsSection.Accounts.key))
                        }) { Text("Add") }
                    }
                }
                // Android's restricted-settings steps for the call history (phone.md "Access").
                if (row.source == PeopleSource.CallHistory && !row.on && calls == CallHistoryAccess.Restricted) CallHistoryPrompt()
            }
        }
    }
}

/** Asks Accounts to open its Add account picker once, for Email in Add more sources. */
internal object AccountsPicker {
    var openOnShow = false

    fun consume(): Boolean = openOnShow.also { openOnShow = false }
}

/**
 * The hub's one-time card (graph.md "Add more sources"), shown after the first chat account
 * connects. Add sources and Not now both retire it on this device.
 */
@Composable
fun AddSourcesPrompt(api: Api, accounts: List<Account>) {
    val rows = rememberPeopleSourceRows(accounts)
    // Unknown until the prefs are read, so it never flashes for a user who dismissed it.
    var pref by remember(api) { mutableStateOf<String?>("loading") }
    var sheet by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api) {
        pref = try { api.prefs(0)[SourcesPromptPrefKey].orEmpty() } catch (e: Exception) { e.rethrowCancellation(); "loading" }
    }
    fun retire(value: String) {
        pref = value
        scope.launch { try { api.setPref(0, SourcesPromptPrefKey, value) } catch (e: Exception) { e.rethrowCancellation() } }
    }
    if (sourcesPromptShown(accounts, pref, rows)) {
        Card(Modifier.fillMaxWidth().padding(12.dp)) {
            Column(Modifier.padding(12.dp)) {
                Text("Add more sources to fill your people graph", style = MaterialTheme.typography.titleSmall)
                Row(Modifier.fillMaxWidth().padding(top = 6.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Button(onClick = { retire("used"); sheet = true }) { Text("Add sources") }
                    TextButton(onClick = { retire("dismissed") }) { Text("Not now") }
                }
            }
        }
    }
    if (sheet) AddSourcesSheet(accounts, onDismiss = { sheet = false })
}
