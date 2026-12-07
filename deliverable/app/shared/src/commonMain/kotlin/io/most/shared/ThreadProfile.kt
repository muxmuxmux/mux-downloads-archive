package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.TextButton
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

private data class ThreadProfileData(
    val conversation: Conversation,
    val people: List<AvatarMember>,
    val emailRoster: List<EmailRosterEntry>? = null,
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun ThreadProfileScreen(api: Api, conversationId: Long, title: String, onBack: () -> Unit, onOpenPerson: (Long) -> Unit) {
    val profileId = LocalProfiles.current?.scopeId ?: EverythingProfileId
    val active = LocalScreenActive.current
    val result = key(api, conversationId, profileId) {
        val loaded by produceState<Result<ThreadProfileData>?>(null, active) {
            suspend fun load() {
                value = try {
                    val conversation = api.conversation(conversationId, profileId)
                        ?.takeIf { it.hasThreadProfile() } ?: error("Conversation unavailable")
                    val people = api.client.request<List<AvatarMember>>("conversation.participants", buildJsonObject {
                        put("conversation_id", conversationId)
                        put("profile_id", profileId)
                    })
                    // An email thread lists every participant with their address and roles (email.md "Thread participants").
                    val roster = if (conversation.kind == "email_thread") {
                        api.emailThreadParticipants(conversationId, profileId).roster
                    } else null
                    Result.success(ThreadProfileData(conversation, people, roster))
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    Result.failure(e)
                }
            }
            if (active) {
                load()
                api.client.events.collect { event ->
                    if (event.type() in setOf("people.changed", "person.avatars_changed", "profiles.changed") ||
                        (event.type() in setOf("item.added", "item.changed") && event.long("conversation_id") == conversationId)) load()
                }
            }
        }
        loaded
    }
    var addressShown by remember { mutableStateOf<EmailRosterEntry?>(null) }
    addressShown?.let { EmailRosterAddressDialog(it, onDismiss = { addressShown = null }) }
    Scaffold(topBar = {
        TopAppBar(title = { Text("Conversation profile") }, navigationIcon = { BackIconButton(onBack) })
    }) { padding ->
        val data = result?.getOrNull()
        if (data == null) {
            Text(if (result == null) "Loading…" else "Conversation unavailable",
                modifier = Modifier.padding(padding).padding(16.dp))
            return@Scaffold
        }
        val conversation = data.conversation
        val heading = conversation.title.ifBlank { title }
        val networks = listOf(conversation.network)
        LazyColumn(Modifier.padding(padding).fillMaxSize()) {
            item {
                Column(Modifier.fillMaxWidth().padding(16.dp), horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    when {
                        conversation.isGitHubThread() ->
                            GitHubThreadPicture(heading, conversation.avatar, conversation.avatarMembers, api, size = 84, networks = networks)
                        else -> EmailThreadPicture(heading, conversation.avatarMembers, api, size = 84, networks = networks)
                    }
                    Text(heading, style = MaterialTheme.typography.headlineSmall)
                    Text(networkLabel(conversation.network), style = MaterialTheme.typography.bodySmall)
                }
                HorizontalDivider()
                SectionLabel("Participants")
                if (data.emailRoster != null) {
                    if (data.emailRoster.isEmpty()) {
                        Text("No participants found", modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp))
                    }
                } else if (data.people.isEmpty()) {
                    Text("No participants found", modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp))
                }
            }
            data.emailRoster?.let { roster ->
                items(roster, key = { "email/${it.addr.lowercase()}" }) { entry ->
                    EmailRosterRow(api, entry, onOpenPerson, onShowAddress = { addressShown = it })
                }
            }
            if (data.emailRoster == null) items(data.people, key = { it.personId }) { person ->
                Row(
                    Modifier.fillMaxWidth().clickable(enabled = person.personId > 0, onClickLabel = "Open contact profile") {
                        onOpenPerson(person.personId)
                    }.padding(horizontal = 16.dp, vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Avatar(person.name, "", person.avatar, api, size = 40)
                    Text(person.name.ifBlank { "Unknown participant" }, style = MaterialTheme.typography.bodyLarge)
                }
            }
        }
    }
}

/** "From · To", the roles a participant had across the thread. */
internal fun emailRosterRoles(entry: EmailRosterEntry): String = entry.roles.joinToString(" · ") { emailRoleLabel(it) }

internal fun emailRosterName(entry: EmailRosterEntry): String =
    if (entry.self) "You" else entry.contact?.name?.takeIf { it.isNotBlank() } ?: entry.name.ifBlank { entry.addr }

@Composable
private fun EmailRosterRow(api: Api, entry: EmailRosterEntry, onOpenPerson: (Long) -> Unit, onShowAddress: (EmailRosterEntry) -> Unit) {
    val contact = entry.contact
    val name = emailRosterName(entry)
    Row(
        Modifier.fillMaxWidth().clickable(onClickLabel = if (contact != null) "Open contact profile" else "Show email address") {
            if (contact != null) onOpenPerson(contact.personId) else onShowAddress(entry)
        }.padding(horizontal = 16.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Avatar(name, "", contact?.avatar.orEmpty(), api, size = 40)
        Column(Modifier.weight(1f)) {
            Text(name, style = MaterialTheme.typography.bodyLarge)
            Text(entry.addr, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            Text(
                emailRosterRoles(entry) + if (entry.baseline) "" else " · Added later",
                style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}

@Composable
private fun EmailRosterAddressDialog(entry: EmailRosterEntry, onDismiss: () -> Unit) {
    val clipboard = LocalClipboardManager.current
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(emailRosterName(entry)) },
        text = {
            Column {
                Text(emailRosterRoles(entry), style = MaterialTheme.typography.labelSmall)
                Text(entry.addr)
            }
        },
        confirmButton = { TextButton(onClick = { clipboard.setText(AnnotatedString(entry.addr)) }) { Text("Copy") } },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Close") } },
    )
}
