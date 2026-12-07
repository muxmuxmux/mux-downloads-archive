package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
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
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.AnnotatedString
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal val detailKinds = linkedMapOf(
    "name" to "Name", "given_name" to "Given name", "middle_name" to "Middle name", "family_name" to "Family name",
    "name_prefix" to "Name prefix", "name_suffix" to "Name suffix", "phonetic_given_name" to "Phonetic given name",
    "phonetic_middle_name" to "Phonetic middle name", "phonetic_family_name" to "Phonetic family name",
    "nickname" to "Nickname", "pronouns" to "Pronouns", "gender" to "Gender", "phone" to "Phone", "email" to "Email",
    "username" to "Username", "im" to "Messaging handle", "website" to "Website", "profile_url" to "Profile link",
    "company" to "Company", "title" to "Job title", "department" to "Department", "occupation" to "Occupation",
    "workspace" to "Workspace", "office_location" to "Office location", "headline" to "Headline", "bio" to "Bio", "verified" to "Verified",
    "status" to "Status", "postal" to "Address", "city" to "City", "timezone" to "Time zone", "language" to "Language",
    "birthday" to "Birthday", "anniversary" to "Anniversary", "contact_event" to "Date", "event" to "Date",
    "relationship" to "Relationship", "connection_since" to "Connected since", "follows_since" to "Follows you since",
    "following_since" to "Following since", "note" to "Note", "custom" to "Custom field",
)

private val phoneWritableKinds = setOf("phone", "email", "postal", "company", "title", "birthday", "nickname", "website", "note")

/** Kinds whose value is one identifier, kept on one line on the profile (views.md "Layout"). */
internal val profileIdentifierKinds = setOf("phone", "email", "website", "profile_url", "username", "im")

internal fun detailSection(kind: String): ProfileSection = when (kind) {
    "phone", "email", "website" -> ProfileSection.Contact
    "username", "im", "profile_url", "company", "title", "department", "occupation", "workspace", "office_location",
    "connection_since", "following_since", "follows_since" -> ProfileSection.Work
    "postal", "city", "timezone" -> ProfileSection.Places
    else -> ProfileSection.About
}

@Serializable
internal data class DetailSource(
    val network: String, val identityId: Long, val value: String, val label: String = "", val detailId: String = "",
    val account: String = "", val collection: String = "", val sourceId: String = "", val original: String = "",
    val originalNetwork: String = "",
)

@Serializable
internal data class ContactField(val kind: String, val value: String, val sources: List<DetailSource>) {
    val title: String get() = if (kind == "custom") sources.firstOrNull()?.label.orEmpty() else detailKinds[kind].orEmpty()
}

@Serializable
private data class DetailsPhoneCard(
    val key: String, val name: String, val identityId: Long, val network: String = "androidcontacts",
)

private fun String.deviceContactFieldWritable(kind: String, notesSupported: Boolean): Boolean = when (this) {
    "androidcontacts" -> kind in phoneWritableKinds
    "maccontacts" -> kind == "note" && notesSupported
    else -> false
}

@Serializable
private data class ContactDetailsData(
    val rows: List<ContactField> = emptyList(), val phoneCards: List<DetailsPhoneCard> = emptyList(),
    val canAddLocal: Boolean = false, val hasPhotos: Boolean = false, val combinedSourcesVisible: Boolean = false,
)

private data class ContactFieldDraft(
    val kind: String = "phone", val value: String = "", val label: String = "", val local: DetailSource? = null,
    val phoneOriginal: DetailSource? = null, val correction: DetailSource? = null,
)

/**
 * The About section's text when its details cannot load: always a plain sentence, never the
 * server's raw error (views.md "Contact profile").
 */
internal fun aboutLoadError(@Suppress("UNUSED_PARAMETER") serverMessage: String?): String = "Couldn’t load details."

private suspend fun Api.contactFields(personId: Long, profileId: String): ContactDetailsData =
    client.request("person.details", buildJsonObject { put("person_id", personId); put("profile_id", profileId) })

private suspend fun Api.changeContactField(
    personId: Long, profileId: String, draft: ContactFieldDraft, remove: Boolean = false,
): ContactDetailsData = client.request(if (remove) "person.detail_remove" else "person.detail_save", buildJsonObject {
    put("person_id", personId)
    put("profile_id", profileId)
    draft.local?.let { put("detail_id", it.detailId); put("identity_id", it.identityId) }
    draft.correction?.let { put("source_id", it.sourceId); put("identity_id", it.identityId) }
    if (!remove) {
        put("kind", draft.kind)
        put("label", draft.label)
        put("value", draft.value)
    }
})

private fun detailNetworkName(network: String): String = when (network) {
    "most" -> "From you"
    "androidcontacts" -> "Phone contacts"
    else -> networkLabel(network)
}

private fun detailSourceLabel(source: DetailSource): String = listOf(
    detailNetworkName(source.network), source.account,
    when {
        source.collection.contains(".archive.") -> "Export"
        source.collection.endsWith(".profile") || source.collection == "profile" -> "Profile"
        else -> ""
    }, source.label,
).filter { it.isNotBlank() }.distinct().joinToString(" · ")

private fun DetailSource.explain(): ProfileSourceExplanation {
    val icon = if (network == "most") ProfileSourceIcon.Local else ProfileSourceIcon.Network(network)
    val method = when {
        network == "most" && original.isNotBlank() -> "Corrected in mux"
        network == "most" -> "Added in mux"
        collection.contains(".archive.") -> "Read from the account export"
        collection.endsWith(".profile") || collection == "profile" -> "Read from the network profile"
        network == "androidcontacts" || network == "maccontacts" -> "Read from the linked contact card"
        else -> "From the linked identity"
    }
    return ProfileSourceExplanation(icon, detailSourceLabel(this), method)
}

internal data class ContactDetailsView(
    val fields: List<ContactField>,
    val canEdit: Boolean,
    val hasPhotos: Boolean,
    val combinedSourcesVisible: Boolean,
    val error: String?,
    val onEdit: () -> Unit,
    val onSource: (ContactField) -> Unit,
)

internal data class ProfileFieldActions(
    val email: (String) -> Unit,
    val calendar: (Long) -> Unit,
    val city: ((String) -> Unit)?,
    val map: PersonMapFocus?,
    val address: (PersonMapFocus, PersonMapPlace) -> Unit,
)

@Composable
internal fun ContactFieldRows(view: ContactDetailsView, section: ProfileSection, routes: ProfileFieldActions) {
    val rows = view.fields.filter { detailSection(it.kind) == section }
    if (rows.isEmpty()) return
    val maps = rememberMapsOpener()
    val dial = rememberDialer()
    val clipboard = LocalClipboardManager.current
    val today = calendarDay(MinuteClock.now, localZoneId())
    var mapsNote by remember { mutableStateOf<String?>(null) }
    Column(Modifier.fillMaxWidth().padding(horizontal = ProfileCardInset)) {
        for ((index, group) in rows.groupBy { it.kind to it.title }.values.withIndex()) {
            if (index > 0) HorizontalDivider(color = MaterialTheme.colorScheme.outlineVariant)
            ProfileFieldGroup(group.first().title) {
                for (row in group) {
                    val number = row.value.takeIf { row.kind == "phone" }?.let(::profileDialNumber)
                    val date = row.value.takeIf { row.kind in setOf("birthday", "anniversary", "contact_event", "event",
                        "connection_since", "follows_since", "following_since") }?.let { profileCalendarDay(it, today) }
                    val place = routes.map?.exactAddress(row.value).takeIf { row.kind == "postal" }
                    val actionable = number != null && dial != null || row.kind in setOf("email", "postal", "city", "website", "profile_url") || date != null
                    val actions: (@Composable RowScope.() -> Unit)? = if (actionable) { {
                        if (number != null && dial != null) ProfileValueAction(Glyphs.Phone, "Dial ${row.value}") { dial(number) }
                        if (row.kind == "email") ProfileValueAction(Glyphs.Mail, "Compose to ${row.value}") { routes.email(row.value) }
                        if (row.kind == "postal" || row.kind == "city") {
                            if (place != null && routes.map != null) ProfileValueAction(Glyphs.Pin, "Show ${row.value} on mux Map") {
                                routes.address(routes.map, place)
                            }
                            if (row.kind == "city" && routes.city != null) ProfileValueAction(Glyphs.Pin, "Show ${row.value} on mux Map") {
                                routes.city.invoke(row.value)
                            }
                            ProfileValueAction(Glyphs.OpenExternal, "Open ${row.value} in the map app") {
                                mapsNote = maps.show(MapsTarget(address = row.value))
                            }
                        }
                        if (row.kind == "website" || row.kind == "profile_url") {
                            ProfileValueAction(MenuGlyphs.Copy, "Copy ${row.value}") { clipboard.setText(AnnotatedString(row.value)) }
                            ProfileValueAction(Glyphs.OpenExternal, "Open ${row.value}") {
                                Links.tap(if ("://" in row.value) row.value else "https://" + row.value)
                            }
                        }
                        if (date != null) ProfileValueAction(Glyphs.Event, "Open ${row.value} in Calendar") { routes.calendar(date) }
                    } } else null
                    ProfileFieldValue(row.value, row.sources.map { it.explain().icon },
                        onSources = { view.onSource(row) }, singleLine = row.kind in profileIdentifierKinds, trailing = actions)
                }
            }
        }
    }
    mapsNote?.let { note ->
        AlertDialog(onDismissRequest = { mapsNote = null }, text = { Text(note) },
            confirmButton = { TextButton(onClick = { mapsNote = null }) { Text("OK") } })
    }
}

@Composable
internal fun ContactDetailsPresentation(
    api: Api, personId: Long, profileId: String, onProfileChanged: () -> Unit,
    content: @Composable (ContactDetailsView) -> Unit,
) {
    var details by remember(personId, profileId) { mutableStateOf(ContactDetailsData()) }
    var editing by remember(personId, profileId) { mutableStateOf(false) }
    var editor by remember(personId, profileId) { mutableStateOf<ContactFieldDraft?>(null) }
    var storage by remember(personId, profileId) { mutableStateOf<ContactField?>(null) }
    var removing by remember(personId, profileId) { mutableStateOf<ContactFieldDraft?>(null) }
    var error by remember(personId, profileId) { mutableStateOf<String?>(null) }
    var busy by remember(personId, profileId) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()

    suspend fun refresh() {
        try {
            details = api.contactFields(personId, profileId)
            error = null
        } catch (e: Exception) {
            e.rethrowCancellation()
            error = aboutLoadError(e.message)
        }
    }
    LaunchedEffect(api, personId, profileId) {
        refresh()
        api.client.events.collect { event ->
            if (event.type() in setOf("people.changed", "directory.changed", "profile.about.changed", "profiles.changed", "account.changed") ||
                (event.type() == "contact.details_changed" && event.long("person_id") == personId)) refresh()
        }
    }
    content(ContactDetailsView(details.rows, details.canAddLocal, details.hasPhotos, details.combinedSourcesVisible, error, { editing = true }, { storage = it }))
    if (editing && storage == null && editor == null && removing == null) {
        AlertDialog(
            onDismissRequest = { editing = false }, title = { Text("Edit contact fields") },
            text = {
                Column(Modifier.heightIn(max = 440.dp).verticalScroll(rememberScrollState())) {
                    for (row in details.rows) {
                        Column(Modifier.fillMaxWidth().clickable(onClickLabel = "Edit ${row.title}") {
                            val source = row.sources.singleOrNull()
                            editor = when {
                                source == null -> null
                                source.detailId.isNotBlank() -> ContactFieldDraft(row.kind, row.value, source.label, source)
                                source.sourceId.isNotBlank() -> ContactFieldDraft(row.kind, row.value, source.label, correction = source)
                                else -> ContactFieldDraft(row.kind, row.value, source.label)
                            }
                            if (editor == null) storage = row
                        }.padding(vertical = 8.dp)) {
                            Text(row.title, style = MaterialTheme.typography.labelMedium)
                            Text(row.value, style = MaterialTheme.typography.bodyMedium)
                            Text(row.sources.map(::detailSourceLabel).distinct().joinToString(" • "),
                                style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                    }
                    TextButton(onClick = { editor = ContactFieldDraft() }, enabled = details.canAddLocal && !busy) { Text("Add field") }
                }
            },
            confirmButton = { TextButton(onClick = { editing = false }) { Text("Done") } },
        )
    }
    storage?.let { field ->
        AlertDialog(
            onDismissRequest = { storage = null }, title = { Text("${field.title} sources") },
            text = {
                Column(Modifier.heightIn(max = 380.dp).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(field.value, style = MaterialTheme.typography.bodyLarge)
                    for (source in field.sources) {
                        ProfileEvidenceItem(source.explain())
                        if (source.original.isNotBlank()) Text(
                            "Originally from ${detailNetworkName(source.originalNetwork)}: ${source.original}",
                            style = MaterialTheme.typography.bodySmall,
                        )
                        if (editing && source.sourceId.isNotBlank()) TextButton(onClick = {
                            storage = null
                            editor = ContactFieldDraft(field.kind, source.value, source.label, correction = source)
                        }) { Text("Correct in mux") }
                        if (source.value != field.value) Text(source.value, style = MaterialTheme.typography.bodySmall)
                        if (source.detailId.isNotBlank()) Row {
                            val current = ContactFieldDraft(field.kind, source.value, source.label, source)
                            TextButton(onClick = { storage = null; editor = current }) { Text("Edit in mux") }
                            TextButton(onClick = { storage = null; removing = current }) { Text("Remove") }
                        }
                        val notesSupported by PhoneContactsHook.nativeNoteSupported.collectAsState()
                        if (source.network == PhoneContactsHook.cardNetwork &&
                            source.network.deviceContactFieldWritable(field.kind, notesSupported) && PhoneContactsHook.editDetail != null) {
                            TextButton(onClick = {
                                storage = null
                                editor = ContactFieldDraft(field.kind, source.value, source.label, phoneOriginal = source)
                            }) { Text(if (source.network == "maccontacts") "Edit in Mac Contacts" else "Edit in Phone contacts") }
                        }
                    }
                    TextButton(onClick = {
                        storage = null
                        editor = ContactFieldDraft(field.kind, field.value, field.sources.firstOrNull()?.label.orEmpty())
                    }) { Text("Copy to…") }
                    if (field.kind == "website") TextButton(enabled = !busy, onClick = {
                        storage = null
                        busy = true
                        scope.launch {
                            try {
                                api.client.call("person.detail_website_icon", buildJsonObject {
                                    put("person_id", personId); put("profile_id", profileId); put("value", field.value)
                                })
                                error = null
                                onProfileChanged()
                            } catch (e: Exception) {
                                e.rethrowCancellation()
                                error = e.message ?: "Couldn’t load the website icon."
                            } finally { busy = false }
                        }
                    }) { Text("Use website icon as photo") }
                }
            },
            confirmButton = { TextButton(onClick = { storage = null }) { Text("Close") } },
        )
    }
    editor?.let { draft ->
        val nativeCards = details.phoneCards.filter { it.network == PhoneContactsHook.cardNetwork }
        val cards = draft.phoneOriginal?.let { source -> nativeCards.filter { it.identityId == source.identityId } }
            ?: nativeCards
        EditContactFieldDialog(draft, cards, busy = busy, failure = error,
            onDismiss = { editor = null; error = null }) { changed, target ->
            busy = true
            scope.launch {
                try {
                    val original = changed.phoneOriginal
                    when {
                        target == null -> details = api.changeContactField(personId, profileId, changed)
                        original != null -> requireNotNull(PhoneContactsHook.editDetail)(
                            target, changed.kind, original.value, original.label, changed.value, changed.label)
                        else -> requireNotNull(PhoneContactsHook.addDetail)(target, changed.kind, changed.value, changed.label)
                    }
                    editor = null
                    error = null
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    error = e.message ?: "Couldn’t save the detail."
                } finally { busy = false }
            }
        }
    }
    removing?.let { draft ->
        AlertDialog(
            onDismissRequest = { if (!busy) removing = null }, title = { Text("Remove detail from mux?") },
            text = { Text(draft.value) },
            confirmButton = { TextButton(enabled = !busy, onClick = {
                busy = true
                scope.launch {
                    try {
                        details = api.changeContactField(personId, profileId, draft, remove = true)
                        error = null
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        error = e.message ?: "Couldn’t remove the detail."
                    } finally { removing = null; busy = false }
                }
            }) { Text("Remove") } },
            dismissButton = { TextButton(enabled = !busy, onClick = { removing = null }) { Text("Cancel") } },
        )
    }
}

@Composable
private fun EditContactFieldDialog(
    initial: ContactFieldDraft, phoneCards: List<DetailsPhoneCard>, busy: Boolean, failure: String?, onDismiss: () -> Unit,
    onSave: (ContactFieldDraft, PhoneContactTarget?) -> Unit,
) {
    var draft by remember(initial) { mutableStateOf(initial) }
    var typeMenu by remember { mutableStateOf(false) }
    var targetMenu by remember { mutableStateOf(false) }
    var selectedStorage by remember { mutableStateOf<String?>(null) }
    var targets by remember { mutableStateOf<List<PhoneContactTarget>>(emptyList()) }
    val writeAccess by PhoneContactsHook.writeAccess.collectAsState()
    val notesSupported by PhoneContactsHook.nativeNoteSupported.collectAsState()
    val network = PhoneContactsHook.cardNetwork
    val contactsLabel = if (network == "maccontacts") "Mac Contacts" else "Phone contacts"
    val phoneSupported = PhoneContactsHook.addDetail != null && phoneCards.isNotEmpty() && initial.local == null &&
        initial.correction == null && network.deviceContactFieldWritable(draft.kind, notesSupported)
    val phoneOnly = initial.phoneOriginal != null
    var checkingTargets by remember(phoneCards, writeAccess, phoneSupported) {
        mutableStateOf(writeAccess && phoneSupported)
    }
    LaunchedEffect(phoneCards, writeAccess, phoneSupported) {
        targets = if (writeAccess && phoneSupported) {
            val list = PhoneContactsHook.writableTargets
            phoneCards.flatMap { card ->
                try { list?.invoke(card.key).orEmpty() } catch (e: Exception) { e.rethrowCancellation(); emptyList() }
            }.distinctBy { it.id }
        } else emptyList()
        checkingTargets = false
    }
    val target = if (phoneSupported) {
        selectedStorage?.let { id -> targets.firstOrNull { it.id == id } } ?: targets.singleOrNull().takeIf { selectedStorage == null }
    } else null
    val needsDestination = phoneOnly || (phoneSupported && when (selectedStorage) {
        null -> targets.size > 1
        "most" -> false
        else -> true
    })
    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        title = { Text(if (initial.local == null && !phoneOnly && initial.correction == null) "Add field" else "Edit field") },
        text = {
            Column(Modifier.heightIn(max = 420.dp).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    TextButton(onClick = { typeMenu = true }, enabled = !busy && !phoneOnly) { Text(detailKinds[draft.kind].orEmpty()) }
                    DropdownMenu(expanded = typeMenu, onDismissRequest = { typeMenu = false }) {
                        for ((kind, label) in detailKinds) DropdownMenuItem(text = { Text(label) }, onClick = {
                            draft = draft.copy(kind = kind)
                            if (kind == "custom") selectedStorage = null
                            typeMenu = false
                        })
                    }
                }
                OutlinedTextField(draft.label, { draft = draft.copy(label = it) }, modifier = Modifier.fillMaxWidth(),
                    label = { Text(if (draft.kind == "custom") "Field name" else "Label") }, singleLine = true, enabled = !busy)
                OutlinedTextField(draft.value, { draft = draft.copy(value = it) }, modifier = Modifier.fillMaxWidth(),
                    label = { Text(if (draft.kind == "birthday") "Date · YYYY-MM-DD" else "Value") },
                    singleLine = draft.kind !in setOf("postal", "note", "bio"), enabled = !busy)
                TextButton(onClick = { targetMenu = true }, enabled = !busy && phoneSupported) {
                    Text(target?.let { "$contactsLabel · ${it.label}" } ?: when {
                        checkingTargets -> "Checking phone contacts…"
                        phoneOnly -> "Choose phone card"
                        needsDestination -> "Choose storage"
                        else -> "Save in mux"
                    })
                }
                DropdownMenu(expanded = targetMenu, onDismissRequest = { targetMenu = false }) {
                    if (!phoneOnly) DropdownMenuItem(text = { Text("mux") }, onClick = {
                        selectedStorage = "most"; targetMenu = false
                    })
                    if (phoneSupported) {
                        if (!writeAccess) DropdownMenuItem(text = { Text("Allow editing $contactsLabel") }, onClick = {
                            targetMenu = false
                            PhoneContactsHook.requestWrite?.invoke()
                        })
                        for (destination in targets) DropdownMenuItem(text = { Text("$contactsLabel · ${destination.label}") }, onClick = {
                            selectedStorage = destination.id; targetMenu = false
                        })
                    }
                }
                failure?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = { TextButton(enabled = !busy && !checkingTargets && draft.value.isNotBlank() &&
            (draft.kind != "custom" || draft.label.isNotBlank()) && (!needsDestination || target != null),
            onClick = { onSave(draft, target) }) { Text("Save") } },
        dismissButton = { TextButton(enabled = !busy, onClick = onDismiss) { Text("Cancel") } },
    )
}
