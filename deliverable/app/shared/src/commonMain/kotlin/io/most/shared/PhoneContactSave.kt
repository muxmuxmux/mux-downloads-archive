package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Checkbox
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Saving numbers and people as phone contacts (contacts.md "Saving and editing phone contacts").

/** Whether this platform can save phone contacts. */
val canSavePhoneContacts: Boolean get() = PhoneContactsHook.createContact != null

/** The phone contact card native IDs ("device/<lookup key>") of a person, as lookup keys. */
fun phoneContactKeys(identities: List<IdentityInfo>): List<String> =
    identities.filter { it.network == "androidcontacts" || it.network == "maccontacts" }.mapNotNull { it.nativeId.removePrefix("device/").takeIf { k -> k.isNotBlank() && k != it.nativeId } }

/** The person a just-saved phone contact belongs to, once the phone contacts read has stored its card. */
internal suspend fun Api.savedContactPerson(lookupKey: String, attempts: Int = 40): Long {
    var last: Exception? = null
    repeat(attempts) {
        try {
            val result = client.request<Map<String, Long>>("contacts.card_person", buildJsonObject {
                put("lookup_key", lookupKey); put("network", PhoneContactsHook.cardNetwork)
            })
            result["person_id"]?.takeIf { it > 0 }?.let { return it }
        } catch (e: Exception) {
            e.rethrowCancellation()
            last = e
        }
        delay(250)
    }
    throw last ?: IllegalStateException("The contact was saved but isn't in mux yet.")
}

/** The dial pad's live match: the person holding the typed number in mux, by one indexed lookup. */
internal suspend fun Api.dialContact(number: String): DialContact {
    val o = client.call("contacts.person_by_phone", buildJsonObject { put("number", number) }) as? kotlinx.serialization.json.JsonObject
    val id = (o?.get("person_id") as? kotlinx.serialization.json.JsonPrimitive)?.content?.toLongOrNull() ?: 0L
    val name = (o?.get("name") as? kotlinx.serialization.json.JsonPrimitive)?.content.orEmpty()
    return if (id > 0) DialContact.Known(name, id) else DialContact.Unsaved
}

/**
 * The dial pad's contact button for [number]: the profile of a known person, or Create contact and
 * Add to existing contact where contacts can be saved.
 */
@Composable
fun rememberDialContactActions(api: Api, number: String, onOpenProfile: (Long) -> Unit): DialContactActions {
    val saveContact = LocalSaveContact.current
    val lookup: suspend (String) -> DialContact? = remember(api) { { n -> api.dialContact(n) } }
    val found = rememberDialContact(number, lookup)
    val contact = if (found == DialContact.Unsaved && saveContact == null) null else found
    return DialContactActions(contact,
        onCreate = { saveContact?.invoke(SaveContactRequest(phone = number)) },
        onAddExisting = { saveContact?.invoke(SaveContactRequest(phone = number, existing = true)) },
        onOpenProfile = { if (it.personId > 0) onOpenProfile(it.personId) })
}

/** The new phone contact form: names, numbers, addresses, a note, and the account to save it in. */
@Composable
fun NewPhoneContactDialog(api: Api, initial: PhoneContactDraft, onDismiss: () -> Unit, onSaved: (Long) -> Unit) {
    var draft by remember(initial) { mutableStateOf(initial.copy(phones = initial.phones.ifEmpty { listOf("") }, emails = initial.emails.ifEmpty { listOf("") })) }
    var accounts by remember { mutableStateOf<List<PhoneContactAccount>>(emptyList()) }
    var account by remember { mutableStateOf<PhoneContactAccount?>(null) }
    var accountMenu by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val notesSupported by PhoneContactsHook.nativeNoteSupported.collectAsState()
    // The system photo picker: no permission needed (contacts.md "Saving and editing phone contacts").
    val pickPhoto = rememberPicker(onPicked = { _, f ->
        when {
            f == null -> {}
            !f.mime.startsWith("image/") -> error = "Pick a photo, not a video."
            else -> draft = draft.copy(photoPath = f.path)
        }
    }, onError = { error = it })
    suspend fun loadAccounts() {
        val (list, systemDefault) = PhoneContactsHook.writableAccounts?.invoke() ?: (emptyList<PhoneContactAccount>() to null)
        accounts = list
        if (account == null || list.none { it.key == account?.key }) {
            account = defaultPhoneContactAccount(list, PhoneContactsHook.lastAccount?.invoke(), systemDefault)
        }
    }
    LaunchedEffect(Unit) { try { loadAccounts() } catch (e: Exception) { e.rethrowCancellation() } }
    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        title = { Text("New contact") },
        text = {
            Column(Modifier.heightIn(max = 460.dp).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(draft.given, { draft = draft.copy(given = it) }, label = { Text("First name") }, singleLine = true, enabled = !busy)
                OutlinedTextField(draft.family, { draft = draft.copy(family = it) }, label = { Text("Last name") }, singleLine = true, enabled = !busy)
                draft.phones.forEachIndexed { i, value ->
                    OutlinedTextField(value, { v -> draft = draft.copy(phones = draft.phones.toMutableList().also { it[i] = v }) },
                        label = { Text("Phone") }, singleLine = true, enabled = !busy)
                }
                TextButton(onClick = { draft = draft.copy(phones = draft.phones + "") }, enabled = !busy) { Text("Add phone") }
                draft.emails.forEachIndexed { i, value ->
                    OutlinedTextField(value, { v -> draft = draft.copy(emails = draft.emails.toMutableList().also { it[i] = v }) },
                        label = { Text("Email") }, singleLine = true, enabled = !busy)
                }
                TextButton(onClick = { draft = draft.copy(emails = draft.emails + "") }, enabled = !busy) { Text("Add email") }
                if (notesSupported) OutlinedTextField(draft.note, { draft = draft.copy(note = it) }, label = { Text("Note") }, enabled = !busy)
                Row(verticalAlignment = Alignment.CenterVertically) {
                    if (draft.photoPath.isBlank()) TextButton(onClick = { pickPhoto(PickSource.Gallery) }, enabled = !busy) { Text("Add photo") }
                    else {
                        Text("Photo added", style = MaterialTheme.typography.bodyMedium)
                        TextButton(onClick = { draft = draft.copy(photoPath = "") }, enabled = !busy) { Text("Remove") }
                    }
                }
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text("Save to ", style = MaterialTheme.typography.bodyMedium)
                    TextButton(onClick = { accountMenu = true }, enabled = !busy && (accounts.size > 1 || PhoneContactsHook.chooseWritableAccount != null)) {
                        Text(account?.label ?: "Your default contacts account")
                    }
                    DropdownMenu(expanded = accountMenu, onDismissRequest = { accountMenu = false }) {
                        for (a in accounts) DropdownMenuItem(text = { Text(a.label) }, onClick = { account = a; accountMenu = false })
                        PhoneContactsHook.chooseWritableAccount?.let { choose ->
                            DropdownMenuItem(text = { Text("Choose another account") }, onClick = {
                                accountMenu = false
                                busy = true
                                scope.launch {
                                    try {
                                        choose()?.let { selected ->
                                            loadAccounts()
                                            val offered = accounts.firstOrNull { it.key == selected.key }
                                            if (offered == null) accounts = accounts + selected
                                            account = offered ?: selected
                                        }
                                    } catch (e: Exception) {
                                        e.rethrowCancellation()
                                        error = e.message ?: "Couldn’t choose a contacts account."
                                    } finally { busy = false }
                                }
                            })
                        }
                    }
                }
                error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = {
            TextButton(enabled = !busy && draft.canSave, onClick = {
                busy = true
                scope.launch {
                    try {
                        // Access is asked here, at the first save, never earlier.
                        if (PhoneContactsHook.requestSaveAccess?.invoke() != true) {
                            error = "Allow access to your phone contacts to save this contact."
                            return@launch
                        }
                        val chosen = account
                        loadAccounts()
                        val target = if (chosen == null) account else accounts.firstOrNull { it.key == chosen.key }
                        checkNotNull(target) { "The selected contacts account is unavailable. Choose a destination again." }
                        val key = requireNotNull(PhoneContactsHook.createContact)(target, draft)
                        PhoneContactsHook.rememberAccount?.invoke(target.key)
                        onSaved(api.savedContactPerson(key))
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        error = e.message ?: "Couldn’t save the contact."
                    } finally { busy = false }
                }
            }) { Text(if (busy) "Saving…" else "Save") }
        },
        dismissButton = { TextButton(enabled = !busy, onClick = onDismiss) { Text("Cancel") } },
    )
}

/**
 * Adds a number or address to a person the user picks. It goes to that person's writable phone
 * contact entry, which the user chooses when there are several; a person without one gets a new
 * contact with their name.
 */
@Composable
fun AddToExistingContactDialog(api: Api, phone: String, email: String, onDismiss: () -> Unit, onDone: (Long) -> Unit,
                               onCreateNew: (PhoneContactDraft) -> Unit) {
    var query by remember { mutableStateOf("") }
    var results by remember { mutableStateOf<List<PersonSummary>>(emptyList()) }
    var picked by remember { mutableStateOf<Pair<Long, List<PhoneContactTarget>>?>(null) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(query) {
        delay(200)
        results = try { api.searchPeopleCandidates(query, null, PeopleCandidateMode.Contacts, limit = 20) } catch (e: Exception) { e.rethrowCancellation(); results }
    }
    val kind = if (phone.isNotBlank()) "phone" else "email"
    val value = phone.ifBlank { email }
    suspend fun addTo(personId: Long, target: PhoneContactTarget) {
        requireNotNull(PhoneContactsHook.addDetail)(target, kind, value, "")
        onDone(personId)
    }
    fun pick(person: PersonSummary) {
        busy = true
        scope.launch {
            try {
                if (PhoneContactsHook.requestSaveAccess?.invoke() != true) {
                    error = "Allow access to your phone contacts to save this number."
                    return@launch
                }
                val detail = api.person(person.id)
                val targets = phoneContactKeys(detail.identities).flatMap { key ->
                    PhoneContactsHook.writableTargets?.invoke(key).orEmpty()
                }.distinctBy { it.id }
                when (targets.size) {
                    0 -> {
                        val (given, family) = splitDisplayName(detail.displayName)
                        onCreateNew(PhoneContactDraft(given, family, listOfNotNull(phone.ifBlank { null }), listOfNotNull(email.ifBlank { null })))
                    }
                    1 -> addTo(person.id, targets.single())
                    else -> picked = person.id to targets
                }
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message ?: "Couldn’t add to this contact."
            } finally { busy = false }
        }
    }
    val choice = picked
    if (choice != null) {
        // Several writable entries: the user picks the one to update; mux never picks silently.
        AlertDialog(
            onDismissRequest = { if (!busy) picked = null },
            title = { Text("Save to which entry?") },
            text = {
                Column {
                    for (t in choice.second) TextButton(enabled = !busy, onClick = {
                        busy = true
                        scope.launch {
                            try { addTo(choice.first, t) } catch (e: Exception) {
                                e.rethrowCancellation(); error = e.message ?: "Couldn’t add to this contact."
                            } finally { busy = false }
                        }
                    }) { Text(t.label) }
                    error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
                }
            },
            confirmButton = {},
            dismissButton = { TextButton(enabled = !busy, onClick = { picked = null }) { Text("Back") } },
        )
        return
    }
    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        title = { Text("Add to existing contact") },
        text = {
            Column {
                SharedSearchField(query, { query = it }, "Search people")
                LazyColumn(Modifier.heightIn(max = 300.dp)) {
                    items(results, key = { it.id }) { p -> CandidatePersonRow(p, api, onClick = { if (!busy) pick(p) }, enabled = !busy, showIdentities = true) }
                }
                error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = {},
        dismissButton = { TextButton(enabled = !busy, onClick = onDismiss) { Text("Cancel") } },
    )
}

/**
 * Changes a person's name on their writable phone contact entries. The dialog lists the entries
 * the change will update, preselects those holding the shown name, and the user confirms.
 */
@Composable
fun EditPhoneContactNameDialog(lookupKeys: List<String>, shownName: String, onDismiss: () -> Unit, onSaved: () -> Unit) {
    data class Entry(val target: PhoneContactTarget, val given: String, val family: String)
    var entries by remember { mutableStateOf<List<Entry>>(emptyList()) }
    var chosen by remember { mutableStateOf<Set<String>>(emptySet()) }
    val (shownGiven, shownFamily) = remember(shownName) { splitDisplayName(shownName) }
    var given by remember { mutableStateOf(shownGiven) }
    var family by remember { mutableStateOf(shownFamily) }
    var busy by remember { mutableStateOf(true) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    suspend fun load() {
        val list = lookupKeys.flatMap { key -> PhoneContactsHook.writableTargets?.invoke(key).orEmpty() }.distinctBy { it.id }.map { t ->
            val (g, f) = PhoneContactsHook.currentName?.invoke(t) ?: ("" to "")
            Entry(t, g, f)
        }
        entries = list
        chosen = phoneNameTargets(list.map { Triple(it.target.id, it.given, it.family) }, shownName)
        list.firstOrNull { it.target.id in chosen }?.let { given = it.given; family = it.family }
    }
    LaunchedEffect(lookupKeys) {
        try {
            if (PhoneContactsHook.requestSaveAccess?.invoke() != true) error = "Allow access to your phone contacts to edit this name."
            else load()
        } catch (e: Exception) { e.rethrowCancellation(); error = e.message ?: "Couldn’t read the phone contact." } finally { busy = false }
    }
    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        title = { Text("Edit name in phone contacts") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(given, { given = it }, label = { Text("First name") }, singleLine = true, enabled = !busy)
                OutlinedTextField(family, { family = it }, label = { Text("Last name") }, singleLine = true, enabled = !busy)
                if (entries.isNotEmpty()) Text("Updates", style = MaterialTheme.typography.labelMedium)
                for (e in entries) Row(verticalAlignment = Alignment.CenterVertically) {
                    Checkbox(e.target.id in chosen, enabled = !busy, onCheckedChange = { on -> chosen = if (on) chosen + e.target.id else chosen - e.target.id })
                    Text("${e.target.label} · ${listOf(e.given, e.family).filter(String::isNotBlank).joinToString(" ").ifBlank { "no name" }}")
                }
                error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = {
            TextButton(enabled = !busy && chosen.isNotEmpty() && (given.isNotBlank() || family.isNotBlank()), onClick = {
                busy = true
                scope.launch {
                    try {
                        for (e in entries.filter { it.target.id in chosen }) {
                            requireNotNull(PhoneContactsHook.editName)(e.target, e.given, e.family, given, family)
                        }
                        onSaved()
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        error = e.message ?: "Couldn’t save the name."
                        // Show the current values instead of overwriting them.
                        try { load() } catch (r: Exception) { r.rethrowCancellation() }
                    } finally { busy = false }
                }
            }) { Text("Save") }
        },
        dismissButton = { TextButton(enabled = !busy, onClick = onDismiss) { Text("Cancel") } },
    )
}

/** The entries a name edit preselects: those holding the shown name, else every entry when there is one. */
fun phoneNameTargets(entries: List<Triple<String, String, String>>, shownName: String): Set<String> {
    val shown = shownName.trim().lowercase().split(Regex("\\s+")).filter(String::isNotEmpty)
    val holding = entries.filter { (_, g, f) ->
        listOf(g, f).joinToString(" ").trim().lowercase().split(Regex("\\s+")).filter(String::isNotEmpty) == shown
    }.map { it.first }.toSet()
    return holding.ifEmpty { if (entries.size == 1) setOf(entries.single().first) else emptySet() }
}

/** A request to save a number or address as a phone contact, new or added to an existing one. */
data class SaveContactRequest(
    val phone: String = "", val email: String = "", val name: String = "", val existing: Boolean = false,
)

/** A save requested from outside the app's screens, such as the in-call screen; the host opens it. */
object SaveContactRequests {
    val pending = kotlinx.coroutines.flow.MutableStateFlow<SaveContactRequest?>(null)
}

/** Opens the save dialogs from anywhere below [SaveContactHost]; null where contacts cannot be saved. */
val LocalSaveContact = androidx.compose.runtime.staticCompositionLocalOf<((SaveContactRequest) -> Unit)?> { null }

/** Hosts the save dialogs for call rows, the in-call screen and profiles, and opens the saved person. */
@Composable
fun SaveContactHost(api: Api, onOpenPerson: (Long) -> Unit, content: @Composable () -> Unit) {
    var request by remember { mutableStateOf<SaveContactRequest?>(null) }
    var creating by remember { mutableStateOf<PhoneContactDraft?>(null) }
    val open: ((SaveContactRequest) -> Unit)? = if (canSavePhoneContacts) { r -> request = r } else null
    LaunchedEffect(Unit) {
        SaveContactRequests.pending.collect { r ->
            if (r != null && canSavePhoneContacts) { request = r; SaveContactRequests.pending.value = null }
        }
    }
    androidx.compose.runtime.CompositionLocalProvider(LocalSaveContact provides open) { content() }
    request?.let { r ->
        if (r.existing) AddToExistingContactDialog(api, r.phone, r.email, onDismiss = { request = null },
            onDone = { request = null; onOpenPerson(it) }, onCreateNew = { request = null; creating = it })
        else {
            val (given, family) = splitDisplayName(r.name)
            request = null
            creating = PhoneContactDraft(given, family, listOfNotNull(r.phone.ifBlank { null }), listOfNotNull(r.email.ifBlank { null }))
        }
    }
    creating?.let { draft ->
        NewPhoneContactDialog(api, draft, onDismiss = { creating = null }, onSaved = { creating = null; onOpenPerson(it) })
    }
}
