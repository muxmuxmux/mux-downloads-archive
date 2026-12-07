package io.most.shared

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.*

@Serializable
private data class ImportedPage<T>(val rows: List<T>, @SerialName("next_cursor") val next: Long = 0)

@Serializable
private data class ImportedContact(val id: Long, val name: String, val identities: List<ImportedIdentity>,
    @SerialName("imported_at") val importedAt: Long = 0)

@Serializable
private data class ImportedIdentity(val network: String, val name: String, val fields: List<ImportedField>? = null)

@Serializable
private data class ImportedField(val kind: String, val value: String)

@Serializable
private data class ImportedConversation(val id: Long, val title: String, val network: String, val messages: Long,
    @SerialName("imported_at") val importedAt: Long = 0)

@Serializable
private data class ImportedItem(
    val id: Long, val kind: String, val timestamp: Long, val summary: String, val outgoing: Boolean, val retained: Boolean,
    @SerialName("sender_name") val senderName: String = "",
    val participants: List<ImportedParticipant> = emptyList(),
    val attachment: String = "",
    @SerialName("attachment_unavailable") val attachmentUnavailable: Boolean = false,
)

@Serializable
internal data class ImportedParticipant(
    val id: Long, val name: String, val role: String = "",
    @SerialName("contact_id") val contactId: Long = 0,
) {
    val label: String get() = name.ifBlank { "Unknown participant" }
}

@Serializable
private data class ImportedGraphEntity(val id: Long, val name: String, val kind: String,
    @SerialName("imported_at") val importedAt: Long)

@Serializable
private data class ImportedGraphFact(val id: Long, val predicate: String, val related: String,
    val method: String, val status: String)

private enum class ImportedTab(val label: String, val rpc: String) {
    Conversations("Conversations", "archive.current.conversations"),
    Contacts("Contacts", "archive.current.contacts"),
    Graph("Graph", "archive.current.graph"),
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun CurrentArchiveScreen(api: Api, id: Long?, title: String?, onBack: () -> Unit, onOpen: (Long, String) -> Unit) {
    val profile = LocalProfiles.current?.active ?: GlobalProfileId
    var tab by remember { mutableStateOf(ImportedTab.Conversations) }
    var query by remember { mutableStateOf("") }
    var graphEntity by remember(profile) { mutableStateOf<ImportedGraphEntity?>(null) }
    var showInfo by remember(profile, id) { mutableStateOf(false) }
    var contact by remember(profile, id) { mutableStateOf<ImportedParticipant?>(null) }
    Scaffold(topBar = { TopAppBar(
        title = {
            val heading = when {
                contact != null -> contact?.label
                showInfo -> "Chat info"
                else -> title ?: graphEntity?.name?.ifBlank { "Recorded Graph" }
            }
            Text(heading ?: "Imported archive data", maxLines = 1)
        },
        navigationIcon = { BackIconButton {
            when {
                contact != null -> contact = null
                showInfo -> showInfo = false
                graphEntity != null -> graphEntity = null
                else -> onBack()
            }
        } },
        actions = {
            if (id != null && !showInfo && contact == null) {
                TextButton(onClick = { showInfo = true }) { Text("Info") }
            }
        },
    ) }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize()) {
            val archivedEntity = graphEntity
            val selectedContact = contact
            if (selectedContact != null) {
                ImportedRows<ImportedContact>(api, profile, "archive.current.contacts", contact = selectedContact.contactId,
                    empty = "Archived contact unavailable", keyOf = ImportedContact::id) { row -> ImportedContactRow(row, initiallyExpanded = true) }
            } else if (showInfo && id != null) {
                Text("Members", style = MaterialTheme.typography.labelLarge, modifier = Modifier.padding(16.dp))
                ImportedRows<ImportedParticipant>(api, profile, "archive.current.members", conversation = id,
                    empty = "No recorded members", keyOf = ImportedParticipant::id) { member ->
                    SettingsRow(member.label, onClick = if (member.contactId > 0) ({ contact = member }) else null)
                }
            } else if (archivedEntity != null) {
                Text("Archived Graph · Read only", modifier = Modifier.padding(16.dp))
                ImportedRows<ImportedGraphFact>(api, profile, "archive.current.graph.facts", graphEntity = archivedEntity.id,
                    empty = "No recorded facts", keyOf = ImportedGraphFact::id) { fact ->
                    SettingsRow(archiveLabel(fact.predicate),
                        listOf(fact.related, archiveLabel(fact.method), archiveLabel(fact.status))
                            .filter(String::isNotBlank).joinToString(" · "))
                }
            } else if (id == null) {
                SecondaryTabRow(selectedTabIndex = tab.ordinal) {
                    ImportedTab.entries.forEach { option ->
                        Tab(selected = tab == option, onClick = { tab = option }, text = { Text(option.label) })
                    }
                }
                SharedSearchField(query, { query = it.take(256) }, "Search ${tab.label.lowercase()}",
                    modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp).fillMaxWidth())
                when (tab) {
                    ImportedTab.Conversations -> ImportedRows<ImportedConversation>(api, profile, tab.rpc, query,
                        empty = "No imported conversations", keyOf = ImportedConversation::id) { row ->
                        val name = row.title.ifBlank { "Conversation" }
                        SettingsRow(name, listOfNotNull(networkLabel(row.network), "${row.messages} messages",
                            row.importedAt.takeIf { it > 0 }?.let { "Imported ${calendarDate(it)}" }).joinToString(" · "),
                            onClick = { onOpen(row.id, name) })
                    }
                    ImportedTab.Contacts -> ImportedRows<ImportedContact>(api, profile, tab.rpc, query,
                        empty = "No imported contacts", keyOf = ImportedContact::id) { row -> ImportedContactRow(row) }
                    ImportedTab.Graph -> {
                        Text("Recorded relationships and facts. Visual Graph unavailable.", modifier = Modifier.padding(horizontal = 16.dp))
                        ImportedRows<ImportedGraphEntity>(api, profile, tab.rpc, query,
                            empty = "No imported Graph records", keyOf = ImportedGraphEntity::id) { row ->
                            SettingsRow(row.name.ifBlank { archiveLabel(row.kind) },
                                "Imported ${calendarDate(row.importedAt)}", onClick = { graphEntity = row })
                        }
                    }
                }
            } else {
                Text("Imported history · Read only", style = MaterialTheme.typography.labelLarge,
                    modifier = Modifier.padding(horizontal = 16.dp, vertical = 10.dp))
                ImportedRows<ImportedItem>(api, profile, "archive.current.items", conversation = id,
                    empty = "No archived messages", keyOf = ImportedItem::id) { row -> ImportedMessage(api, row) { contact = it } }
            }
        }
    }
}

@Composable
private inline fun <reified T> ImportedRows(
    api: Api, profile: String, method: String, query: String = "", conversation: Long? = null, graphEntity: Long? = null,
    contact: Long? = null, empty: String, noinline keyOf: (T) -> Long, crossinline row: @Composable (T) -> Unit,
) {
    val scope = rememberCoroutineScope()
    var rows by remember(api, profile, method, query, conversation, graphEntity, contact) { mutableStateOf<List<T>>(emptyList()) }
    var next by remember(api, profile, method, query, conversation, graphEntity, contact) { mutableLongStateOf(0) }
    var busy by remember(api, profile, method, query, conversation, graphEntity, contact) { mutableStateOf(true) }
    var error by remember(api, profile, method, query, conversation, graphEntity, contact) { mutableStateOf(false) }
    val load: suspend (Long) -> Unit = { after ->
        busy = true
        error = false
        try {
            val page = api.client.request<ImportedPage<T>>(method, buildJsonObject {
                put("profile_id", profile)
                put("after", after)
                put("limit", 30)
                if (query.isNotBlank()) put("query", query.trim())
                if (conversation != null) put("archive_conversation_id", conversation)
                if (contact != null) put("archive_contact_id", contact)
                if (graphEntity != null) put("graph_entity_id", graphEntity)
            })
            rows = if (after == 0L) page.rows else rows + page.rows
            next = page.next
        } catch (failure: Exception) {
            failure.rethrowCancellation()
            error = true
        } finally { busy = false }
    }
    LaunchedEffect(api, profile, method, query, conversation, graphEntity, contact) {
        if (query.isNotBlank()) delay(180)
        load(0)
    }
    LazyColumn(Modifier.fillMaxSize()) {
        items(rows, key = keyOf) { value -> row(value) }
        if (busy) item { LinearProgressIndicator(Modifier.fillMaxWidth()) }
        if (error) item {
            TextButton(onClick = { scope.launch { load(if (rows.isEmpty()) 0 else next) } }) { Text("Couldn’t load. Retry") }
        } else if (!busy && next > 0) item {
            TextButton(onClick = { scope.launch { load(next) } }) { Text("Load more") }
        } else if (!busy && rows.isEmpty()) item {
            Text(if (query.isBlank()) empty else "No matching results", Modifier.padding(16.dp))
        }
    }
}

@Composable
private fun ImportedContactRow(row: ImportedContact, initiallyExpanded: Boolean = false) {
    var expanded by remember(row.id) { mutableStateOf(initiallyExpanded) }
    val networks = row.identities.map { networkLabel(it.network) }.distinct()
    SettingsRow(row.name.ifBlank { "Contact" },
        (networks + listOfNotNull(row.importedAt.takeIf { it > 0 }?.let { "Imported ${calendarDate(it)}" })).joinToString(" · "),
        onClick = { expanded = !expanded })
    if (expanded) SelectionContainer {
        Column(Modifier.padding(start = 24.dp, end = 16.dp, bottom = 12.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            for (identity in row.identities) {
                Text(listOf(networkLabel(identity.network), identity.name).filter(String::isNotBlank).joinToString(" · "),
                    style = MaterialTheme.typography.labelLarge)
                for (field in identity.fields.orEmpty()) Text("${archiveLabel(field.kind)} · ${field.value}")
            }
        }
    }
}

@Composable
private fun ImportedMessage(api: Api, row: ImportedItem, onContact: (ImportedParticipant) -> Unit) {
    val scope = rememberCoroutineScope()
    var notice by remember(row.id) { mutableStateOf("") }
    val actions = rememberAttachmentActions({ notice = "Couldn’t save the attachment." }, { notice = it })
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 10.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        val sender = if (row.outgoing) "You" else row.senderName.ifBlank { if (row.kind == "email") "Email" else "Message" }
        Text(listOfNotNull(sender, row.timestamp.takeIf { it > 0 }?.let(::exactTime),
            "Retained".takeIf { row.retained }).joinToString(" · "), style = MaterialTheme.typography.labelLarge)
        if (row.kind == "email") {
            for ((label, participants) in archivedEmailHeaders(row.participants, row.outgoing)) {
                Text(label, style = MaterialTheme.typography.labelMedium)
                for (participant in participants) {
                    if (participant.contactId > 0) {
                        TextButton(onClick = { onContact(participant) }) { Text(participant.label) }
                    } else {
                        Text(participant.label, style = MaterialTheme.typography.bodySmall)
                    }
                }
            }
        }
        if (row.summary.isNotEmpty()) SelectionContainer { Text(row.summary) }
        if (row.attachment.isNotEmpty()) TextButton(onClick = {
            scope.launch {
                val path = api.mediaPath(row.attachment)
                if (path == null) notice = "The saved attachment is unavailable."
                else actions.saveToDownloads(path, "application/octet-stream", "mux-attachment-${row.id}")
            }
        }) { Text("Save attachment") }
        if (row.attachmentUnavailable) Text("Attachment unavailable in backup", style = MaterialTheme.typography.bodySmall)
        if (notice.isNotBlank()) Text(notice, style = MaterialTheme.typography.bodySmall)
        HorizontalDivider()
    }
}

internal fun archivedEmailHeaders(
    participants: List<ImportedParticipant>,
    outgoing: Boolean,
): List<Pair<String, List<ImportedParticipant>>> {
    val headers = listOf("from" to "From", "to" to "To", "cc" to "Cc", "bcc" to "Bcc")
    return headers.mapNotNull { (role, label) ->
        if (role == "bcc" && !outgoing) return@mapNotNull null
        val matching = participants.filter { it.role == role }
        if (matching.isEmpty()) null else label to matching
    }
}
