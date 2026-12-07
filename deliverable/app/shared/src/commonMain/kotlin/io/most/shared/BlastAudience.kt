package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.InputChip
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private data class PickedBlastMember(
    val member: BlastMember,
    val title: String,
    val channels: List<BroadcastChannel> = emptyList(),
    val reason: String = "",
    val avatar: String = "",
    val avatarMembers: List<AvatarMember> = emptyList(),
    val networks: List<String> = channels.map { it.network }.distinct(),
)

private fun BlastGroup.pickedMembers() = members.associate { recipient ->
    recipient.threadId to PickedBlastMember(
        recipient.preferredRouteId.takeIf { it.isNotBlank() }?.let { BlastMember(recipient.threadId, routeId = it) }
            ?: BlastMember(recipient.threadId, recipient.preferredConversationId),
        recipient.name.ifBlank { "Unavailable" },
        recipient.channels,
        recipient.reason,
        avatar = recipient.avatar,
    )
}

/** The New group picker layout, with existing rooms beside people. Saving only changes this Blast. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun BlastAudienceScreen(api: Api, blastId: Long?, onBack: () -> Unit, onSaved: (Long) -> Unit) {
    var name by rememberSaveable(blastId) { mutableStateOf("") }
    var picked by remember(blastId) { mutableStateOf<Map<String, PickedBlastMember>>(emptyMap()) }
    var ready by remember(blastId) { mutableStateOf(blastId == null) }
    var groupsPage by rememberSaveable { mutableStateOf(false) }
    var editingName by rememberSaveable { mutableStateOf(blastId != null) }
    var query by rememberSaveable { mutableStateOf("") }
    var people by remember { mutableStateOf<List<PersonSummary>?>(null) }
    var groups by remember { mutableStateOf<List<Thread>?>(null) }
    var roomChoices by remember { mutableStateOf<Pair<Thread, List<Conversation>>?>(null) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val profileId = LocalProfiles.current?.scopeId

    LaunchedEffect(api, blastId) {
        if (blastId == null || ready) return@LaunchedEffect
        try {
            val blast = api.blast(blastId)
            name = blast.name
            picked = blast.pickedMembers()
            ready = true
        } catch (e: Exception) {
            e.rethrowCancellation()
            error = e.message
        }
    }
    LaunchedEffect(api, groupsPage, query, editingName, profileId) {
        if (editingName) return@LaunchedEffect
        people = null
        groups = null
        if (query.isNotBlank()) delay(250)
        try {
            if (groupsPage) {
                val offered = api.threads(HubFilter(kinds = listOf("group"), profileId = profileId), limit = 200)
                    .filter { it.conversationKind == "group" || it.groupId != 0L }
                groups = matchingGroupTitles(offered, query)
            } else {
                val mode = if (query.isBlank()) PeopleCandidateMode.Contacts else PeopleCandidateMode.People
                people = api.searchPeopleCandidates(query, null, mode, limit = 80).filterNot { it.isSelf }
            }
            error = null
        } catch (e: Exception) {
            e.rethrowCancellation()
            error = e.message
        }
    }

    fun pickGroup(group: Thread, conversation: Conversation) {
        val choice = BroadcastChannel(conversation.id, conversation.network, conversation.accountId, conversation.kind, conversation.title)
        picked += group.id to PickedBlastMember(
            BlastMember(group.id, conversation.id), group.title.ifBlank { "Unnamed group" }, listOf(choice),
            avatar = conversation.avatar.ifBlank { group.avatar }, avatarMembers = group.avatarMembers,
        )
        roomChoices = null
    }

    fun toggleGroup(group: Thread) {
        if (busy || !ready) return
        if (group.id in picked) {
            picked -= group.id
            return
        }
        val ids = group.conversationIds.ifEmpty { listOf(group.conversationId) }.filter { it != 0L }.distinct()
        if (ids.isEmpty()) {
            error = "This group has no available chats."
            return
        }
        busy = true
        scope.launch {
            try {
                val choices = ids.mapNotNull { api.conversation(it) }
                    .filter { it.kind == "group" && it.threadKind == "group" }
                when (choices.size) {
                    0 -> error = "This group has no available chats."
                    1 -> pickGroup(group, choices.single())
                    else -> roomChoices = group to choices
                }
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message
            } finally {
                busy = false
            }
        }
    }

    fun back() {
        if (busy) return
        if (editingName == (blastId == null)) editingName = !editingName else onBack()
    }
    PlatformBackHandler(enabled = busy || (editingName == (blastId == null)), onBack = ::back)

    Scaffold(topBar = {
        TopAppBar(
            title = { Text(if (blastId == null) "New broadcast" else "Edit Blast") },
            navigationIcon = { BackIconButton(::back) },
        )
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize().imePadding()) {
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(horizontal = 12.dp, vertical = 6.dp)) }
            if (!ready) {
                if (error == null) Text("Loading…", modifier = Modifier.padding(12.dp))
                return@Column
            }
            if (editingName) Row(
                Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = 12.dp, vertical = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                for ((id, entry) in picked) {
                    InputChip(
                        selected = true,
                        onClick = { picked -= id },
                        enabled = !busy,
                        label = { Text(entry.title, maxLines = 1) },
                        trailingIcon = { Icon(Glyphs.Close, contentDescription = "Remove ${entry.title}", modifier = Modifier.size(16.dp)) },
                    )
                }
            }
            if (editingName) {
                OutlinedTextField(
                    value = name, onValueChange = { name = it }, singleLine = true, enabled = !busy,
                    label = { Text("Name") }, modifier = Modifier.fillMaxWidth().padding(12.dp),
                )
                TextButton(onClick = { editingName = false }, enabled = !busy, modifier = Modifier.padding(horizontal = 4.dp)) {
                    Text("Change audience")
                }
                LazyColumn(Modifier.weight(1f).fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    items(picked.values.toList(), key = { it.member.threadId }) { entry ->
                        BlastPreferredRoute(api, entry, enabled = !busy) { chosen ->
                            val id = entry.member.threadId
                            picked += id to entry.copy(member = chosen?.blastMember(id) ?: BlastMember(id, conversationId = 0))
                        }
                    }
                }
                Button(
                    onClick = {
                        if (!busy) {
                            val draftMembers = picked.values.map { it.member }
                            val draftName = name.trim()
                            busy = true
                            scope.launch {
                                try {
                                    onSaved(api.saveBlast(blastId, draftName, draftMembers).id)
                                } catch (e: Exception) {
                                    e.rethrowCancellation()
                                    error = e.message
                                } finally {
                                    busy = false
                                }
                            }
                        }
                    },
                    enabled = !busy && name.isNotBlank() && picked.isNotEmpty(), modifier = Modifier.fillMaxWidth().padding(12.dp),
                ) { Text("Save") }
            } else {
                Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    FilterChip(selected = !groupsPage, onClick = { groupsPage = false; query = "" }, label = { Text("People") })
                    FilterChip(selected = groupsPage, onClick = { groupsPage = true; query = "" }, label = { Text("Existing groups") })
                }
                SharedSearchField(
                    query, { query = it }, if (groupsPage) "Search groups" else "Search contacts",
                    modifier = Modifier.padding(horizontal = 12.dp, vertical = 4.dp),
                    enabled = !busy,
                )
                LazyColumn(Modifier.weight(1f).fillMaxWidth()) {
                    items(picked.values.toList(), key = { it.member.threadId }) { entry ->
                        PersonSearchRow(api, entry.title, entry.avatar, entry.networks,
                            onClick = { picked -= entry.member.threadId }, selected = true, enabled = !busy)
                        HorizontalDivider(thickness = 0.5.dp)
                    }
                    if (groupsPage) {
                        items(groups.orEmpty().filterNot { it.id in picked }, key = { it.id }) { group ->
                            PersonSearchRow(api, group.title.ifBlank { "Unnamed group" }, group.avatar, group.networks,
                                onClick = { toggleGroup(group) }, selected = false, enabled = !busy)
                            HorizontalDivider(thickness = 0.5.dp)
                        }
                    } else {
                        items(people.orEmpty().filterNot { "p:${it.id}" in picked }, key = { "p:${it.id}" }) { person ->
                            val id = "p:${person.id}"
                            CandidatePersonRow(person, api, selected = false, enabled = !busy, onClick = {
                                picked += id to PickedBlastMember(BlastMember(id), person.displayName.ifBlank { "Unknown" },
                                    avatar = person.avatar, networks = person.networks)
                            })
                            HorizontalDivider(thickness = 0.5.dp)
                        }
                    }
                    val count = if (groupsPage) groups?.size else people?.size
                    if (count == 0) item { Text("Nothing found.", modifier = Modifier.padding(16.dp)) }
                    if (count == null && error == null) item { Text("Loading…", modifier = Modifier.padding(16.dp)) }
                }
                Button(enabled = !busy && picked.isNotEmpty(), onClick = { editingName = true }, modifier = Modifier.fillMaxWidth().padding(12.dp)) {
                    Text(if (picked.isEmpty()) "Select recipients" else "Next (${picked.size})")
                }
            }
        }
    }

    roomChoices?.let { (group, choices) ->
        AlertDialog(
            onDismissRequest = { roomChoices = null },
            title = { Text("Choose a group chat") },
            text = {
                Column {
                    for (choice in choices) {
                        val account = accountLabel(LocalAccounts.current, choice.accountId)
                        TextButton(onClick = { pickGroup(group, choice) }) {
                            Text(listOfNotNull(networkLabel(choice.network), account, choice.title.ifBlank { null }).joinToString(" · "))
                        }
                    }
                }
            },
            confirmButton = { TextButton(onClick = { roomChoices = null }) { Text("Back") } },
        )
    }
}

@Composable
private fun BlastPreferredRoute(api: Api, entry: PickedBlastMember, enabled: Boolean, onRoute: (BroadcastChannel?) -> Unit) {
    var expanded by remember { mutableStateOf(false) }
    val selected = entry.channels.find { channel ->
        entry.member.routeId?.let { it == channel.routeId }
            ?: (channel.conversationId > 0 && channel.conversationId == entry.member.conversationId)
    }
    val accounts = LocalAccounts.current
    val label: (BroadcastChannel) -> String = { blastPickerLabel(accounts, it, entry.title) }
    val group = !entry.member.threadId.startsWith("p:")
    Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp), verticalAlignment = Alignment.Top) {
        GroupPicture(entry.title, entry.avatar, entry.avatarMembers, api, size = 32,
            networks = if (group) listOfNotNull(selected?.network) else emptyList())
        Spacer(Modifier.width(10.dp))
        Column(Modifier.weight(1f)) {
            Text(entry.title, style = MaterialTheme.typography.bodyMedium)
            if (entry.reason.isNotBlank()) Text(entry.reason, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.error)
            if (entry.channels.isNotEmpty()) {
                TextButton(onClick = { expanded = true }, enabled = enabled && (!group || entry.channels.size > 1)) {
                    Text(selected?.let(label) ?: if (group) "Group chat" else "Automatic channel")
                }
                DropdownMenu(expanded = expanded, onDismissRequest = { expanded = false }) {
                    if (!group) DropdownMenuItem(text = { Text("Automatic channel") }, onClick = { expanded = false; onRoute(null) })
                    for (channel in entry.channels) {
                        DropdownMenuItem(
                            text = { Text(label(channel)) },
                            onClick = { expanded = false; onRoute(channel) },
                        )
                    }
                }
            }
        }
    }
}
