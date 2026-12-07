package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

// The Share to chooser and its several-chats review (views.md "Sharing to mux").

/** One chooser row: a recent hub thread or a person found by search. */
internal data class ShareRow(
    val destination: ShareDestination,
    val title: String,
    val thread: Thread? = null,
    val person: PersonSummary? = null,
) {
    val key: String get() = destination.key
}

/** The rows for [query]: matching recent threads first, then people found by search not already listed. */
internal fun shareRows(threads: List<Thread>, people: List<PersonSummary>, query: String, profileId: String?): List<ShareRow> {
    val q = query.trim()
    val recent = threads.asSequence()
        .filter { !it.blocked && !it.archived && it.conversationKind != "event" }
        .filter { q.isEmpty() || it.title.contains(q, ignoreCase = true) }
        .mapNotNull { t -> t.shareDestination(profileId)?.let { ShareRow(it, t.title.ifBlank { "Chat" }, thread = t) } }
        .distinctBy { it.key }
        .toList()
    if (q.isEmpty()) return recent
    val listed = recent.map { it.key }.toSet()
    val found = people.asSequence()
        .filter { !it.isSelf && it.id > 0 }
        .map { ShareRow(ShareDestination.Person(it.id, profileId), it.displayName.ifBlank { "Unnamed" }, person = it) }
        .filter { it.key !in listed }
        .distinctBy { it.key }
        .toList()
    return recent + found
}

/** The exact route a destination sends on, and what it can take, for the chooser and the review. */
internal data class ShareRoute(
    val conversationId: Long? = null,
    /** A person's default route with no chat yet: the chat starts on Send. */
    val newChat: NewChatOption? = null,
    val network: String = "",
    val accountId: String = "",
    val media: MediaFeatures? = null,
    /** Why the several-chats review cannot send here; the row says to open it alone instead. */
    val reviewBlock: String? = null,
    /** Why nothing can be sent here at all. */
    val sendBlock: String? = null,
)

/** Whether the row can be picked for this share: a files-only share needs a route that takes one of them. */
internal fun ShareRoute.fileReason(files: List<PickedFile>): String? =
    if (files.isEmpty()) null else sharedAttachments(files, media).error

internal fun ShareRoute.selectable(content: SharedContent): Boolean {
    if (sendBlock != null) return false
    if (content.text.isNotBlank() || content.files.isEmpty()) return true
    return sharedAttachments(content.files, media).attachments.isNotEmpty()
}

private suspend fun Api.shareRoute(destination: ShareDestination, thread: Thread?, profileId: String?, accounts: List<Account>): ShareRoute =
    when (destination) {
        is ShareDestination.Chat -> {
            val f = features(destination.conversationId)
            val noFiles = thread?.conversationKind == "email_thread" || thread?.networks?.contains("github") == true
            ShareRoute(destination.conversationId, null, thread?.networks?.firstOrNull().orEmpty(), thread?.accountIds?.firstOrNull().orEmpty(),
                composerMedia(f).takeUnless { noFiles }, sendBlock = f.replySendBlock())
        }
        is ShareDestination.Person -> {
            val scope = profileId ?: EverythingProfileId
            val p = person(destination.personId, scope).forPersonComposer(accounts)
            val emails = try { emailAddresses(destination.personId, scope) } catch (e: Exception) { e.rethrowCancellation(); emptyList() }
            when (val t = resolveReply(p, null, emails)) {
                is ReplyTarget.Existing -> {
                    val f = features(t.channel.id)
                    ShareRoute(t.channel.id, null, t.channel.network, t.channel.accountId, composerMedia(f), sendBlock = f.replySendBlock())
                }
                is ReplyTarget.New -> ShareRoute(null, t.option, t.option.network, t.option.accountId,
                    composerMedia(ChatFeatures.Unknown, t.option.media),
                    reviewBlock = "Steam chats start in the person view. Open them alone to send.".takeIf { t.option.network == "steam" })
                is ReplyTarget.Email -> ShareRoute(network = t.network, accountId = t.option.defaultAccountId,
                    reviewBlock = "Their default route is email. Open them alone to send.")
                null -> ShareRoute(sendBlock = "No way to message them in this profile")
            }
        }
    }

/**
 * Puts the shared content into one destination's composer and opens it: the text joins its draft,
 * the files wait for its attachment preview. The user reviews and taps Send there.
 */
internal suspend fun Api.openShared(content: SharedContent, destination: ShareDestination) {
    when (destination) {
        is ShareDestination.Chat -> addSharedToDraft(null, destination.conversationId, content.text)
        is ShareDestination.Person -> addSharedToDraft("p:${destination.personId}", 0, content.text)
    }
    ShareLaunch.offer(destination, content.files)
    ShareHook.used(destination)
    AppNavigation.request(when (destination) {
        is ShareDestination.Chat -> NavRequest.Conversation(destination.conversationId, destination.title)
        is ShareDestination.Person -> NavRequest.Person(destination.personId, destination.profileId)
    })
}

/** Shows the chooser for a share, or opens its Direct Share destination at once. */
@Composable
fun ShareHost(api: Api) {
    val incoming by ShareHook.incoming.collectAsState()
    val content = incoming ?: return
    val destination = content.destination
    if (destination != null) {
        LaunchedEffect(content) {
            val err = runAction { api.openShared(content, destination) }
            if (err != null) AppNavigation.request(when (destination) {
                is ShareDestination.Chat -> NavRequest.Conversation(destination.conversationId, destination.title)
                is ShareDestination.Person -> NavRequest.Person(destination.personId, destination.profileId)
            })
            ShareHook.incoming.compareAndSet(content, null)
        }
        return
    }
    ShareChooser(api, content, onDone = { ShareHook.incoming.compareAndSet(content, null) })
}

@Composable
private fun ShareChooser(api: Api, content: SharedContent, onDone: () -> Unit) {
    val profileId = LocalProfiles.current?.scopeId
    val accounts = LocalAccounts.current
    val scope = rememberCoroutineScope()
    var query by remember { mutableStateOf("") }
    var threads by remember { mutableStateOf<List<Thread>?>(null) }
    var people by remember { mutableStateOf<List<PersonSummary>>(emptyList()) }
    val routes = remember(profileId) { mutableStateMapOf<String, ShareRoute>() }
    val selected = remember(profileId) { mutableStateListOf<ShareRow>() }
    var reviewing by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }

    LaunchedEffect(profileId) {
        threads = try { api.threads(HubFilter(profileId = profileId), 80) } catch (e: Exception) {
            e.rethrowCancellation(); error = e.message; emptyList()
        }
    }
    LaunchedEffect(query, profileId) {
        if (query.isBlank()) { people = emptyList(); return@LaunchedEffect }
        delay(200)
        people = try { api.searchPeopleCandidates(query, profileId, PeopleCandidateMode.NewConversation, 40) } catch (e: Exception) {
            e.rethrowCancellation(); emptyList()
        }
    }
    val rows = remember(threads, people, query, profileId) { shareRows(threads.orEmpty(), people, query, profileId) }

    Dialog(onDismissRequest = onDone, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize()) {
            if (reviewing) {
                ShareReview(api, content, selected.toList(), routes, profileId, onBack = { reviewing = false }, onDone = onDone)
                return@Surface
            }
            Column(Modifier.fillMaxSize().imePadding()) {
                Row(Modifier.fillMaxWidth().padding(start = 4.dp, end = 12.dp, top = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                    TextButton(onClick = onDone) { Text("Cancel") }
                    Text("Share to", style = MaterialTheme.typography.titleLarge, modifier = Modifier.weight(1f).padding(start = 4.dp))
                    Button(enabled = selected.isNotEmpty(), onClick = {
                        if (selected.size == 1) {
                            val row = selected.single()
                            scope.launch {
                                error = runAction { api.openShared(content, row.destination) }
                                if (error == null) onDone()
                            }
                        } else reviewing = true
                    }) { Text(if (selected.size > 1) "Next (${selected.size})" else "Open") }
                }
                Text(shareSummary(content), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
                OutlinedTextField(query, { query = it }, singleLine = true, placeholder = { Text("Search chats and people") },
                    modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp))
                error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall,
                    modifier = Modifier.padding(horizontal = 16.dp)) }
                LazyColumn(Modifier.weight(1f)) {
                    if (LocalSendHook.available && query.isBlank()) item("localsend") {
                        Row(Modifier.fillMaxWidth().clickable {
                            LocalSendHook.shared.value = SharedPayload(content.files, if (content.files.isEmpty()) content.text else "")
                            onDone()
                        }.padding(horizontal = 16.dp, vertical = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                            NetworkIcon("localsend", 40)
                            Spacer(Modifier.width(12.dp))
                            Text("Send with LocalSend", style = MaterialTheme.typography.bodyLarge)
                        }
                        HorizontalDivider()
                    }
                    if (threads == null) item("loading") { Text("Loading…", Modifier.padding(16.dp)) }
                    else if (rows.isEmpty()) item("empty") {
                        Text(if (query.isBlank()) "No recent chats in this profile." else "No chats or people match.", Modifier.padding(16.dp),
                            color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    items(rows, key = { it.key }) { row ->
                        LaunchedEffect(row.key) {
                            if (row.key !in routes) routes[row.key] = try { api.shareRoute(row.destination, row.thread, profileId, accounts) } catch (e: Exception) {
                                e.rethrowCancellation(); ShareRoute(sendBlock = e.message ?: "Couldn’t check this chat")
                            }
                        }
                        val route = routes[row.key]
                        val checked = selected.any { it.key == row.key }
                        val enabled = route == null || route.selectable(content) || checked
                        val note = route?.sendBlock ?: route?.fileReason(content.files)
                        ShareRowView(api, row, checked, enabled, note) {
                            if (checked) selected.removeAll { it.key == row.key } else if (route?.selectable(content) != false) selected.add(row)
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun ShareRowView(api: Api, row: ShareRow, checked: Boolean, enabled: Boolean, note: String?, onToggle: () -> Unit) {
    Row(Modifier.fillMaxWidth().clickable(enabled = enabled, onClick = onToggle).padding(horizontal = 16.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically) {
        val t = row.thread
        if (t != null) ThreadPicture(t, row.title, api, 40)
        else Avatar(row.title, row.person?.networks?.firstOrNull().orEmpty(), row.person?.avatar.orEmpty(), api, 40, row.person?.networks.orEmpty())
        Spacer(Modifier.width(12.dp))
        Column(Modifier.weight(1f)) {
            Text(row.title, style = MaterialTheme.typography.bodyLarge, maxLines = 1, overflow = TextOverflow.Ellipsis,
                color = if (enabled) MaterialTheme.colorScheme.onSurface else MaterialTheme.colorScheme.onSurfaceVariant)
            note?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 2) }
        }
        Checkbox(checked = checked, onCheckedChange = { onToggle() }, enabled = enabled)
    }
}

/** A row's state in the review: waiting, sending, or its outcome. */
internal sealed interface ShareSendState {
    data object Ready : ShareSendState
    data object Sending : ShareSendState
    data object Sent : ShareSendState
    data class Failed(val reason: String) : ShareSendState
}

/** Fails a submission the core could not confirm, as the composer does. */
private fun Item.requireSubmitted() {
    if (chatSendProfileId.isBlank() && sendStatus in setOf("failed", "uncertain")) {
        throw CoreError(sendError.ifBlank { "Couldn’t confirm the message was sent" })
    }
}

/** Sends one copy to one exact route, only from the review's Send: the text, then each file it takes. */
private suspend fun Api.sendSharedCopy(row: ShareRow, route: ShareRoute, text: String, files: List<PickedFile>, profileId: String?): ShareSendState {
    route.sendBlock?.let { return ShareSendState.Failed(it) }
    route.reviewBlock?.let { return ShareSendState.Failed(it) }
    var conversationId = route.conversationId
    val startError = if (conversationId == null) runAction {
        val person = row.destination as ShareDestination.Person
        conversationId = startPersonChat(person.personId, profileId ?: EverythingProfileId, route.newChat!!).id
    } else null
    val conv = conversationId ?: return ShareSendState.Failed(startError ?: "Couldn’t start the chat")
    if (text.isNotBlank()) {
        runAction { sendMessage(conv, text, profileId = profileId).requireSubmitted() }?.let { return ShareSendState.Failed(it) }
    }
    val taken = sharedAttachments(files, route.media)
    if (taken.attachments.isNotEmpty()) {
        val result = sendGallerySelection(conv, taken.attachments, "", null, profileId)
        result.error?.let { return ShareSendState.Failed(it) }
    }
    taken.error?.let { if (text.isBlank() && taken.attachments.isEmpty()) return ShareSendState.Failed(it) }
    return ShareSendState.Sent
}

@Composable
private fun ShareReview(
    api: Api, content: SharedContent, rows: List<ShareRow>, routes: Map<String, ShareRoute>, profileId: String?,
    onBack: () -> Unit, onDone: () -> Unit,
) {
    val accounts = LocalAccounts.current
    val scope = rememberCoroutineScope()
    var text by remember { mutableStateOf(content.text) }
    val states = remember { mutableStateMapOf<String, ShareSendState>() }
    var sending by remember { mutableStateOf(false) }
    val finished = states.isNotEmpty() && states.values.none { it == ShareSendState.Sending || it == ShareSendState.Ready }
    Column(Modifier.fillMaxSize().imePadding()) {
        Row(Modifier.fillMaxWidth().padding(start = 4.dp, end = 12.dp, top = 8.dp), verticalAlignment = Alignment.CenterVertically) {
            TextButton(enabled = !sending, onClick = if (finished) onDone else onBack) { Text(if (finished) "Done" else "Back") }
            Text("Share to ${rows.size} chats", style = MaterialTheme.typography.titleLarge, modifier = Modifier.weight(1f).padding(start = 4.dp))
            if (!finished) Button(enabled = !sending && (text.isNotBlank() || content.files.isNotEmpty()) && rows.any { routes[it.key]?.let { r -> r.reviewBlock == null && r.sendBlock == null } == true },
                onClick = {
                    sending = true
                    rows.forEach { states[it.key] = ShareSendState.Ready }
                    scope.launch {
                        for (row in rows) {
                            val route = routes[row.key] ?: ShareRoute(sendBlock = "Couldn’t check this chat")
                            states[row.key] = ShareSendState.Sending
                            val result = try { api.sendSharedCopy(row, route, text, content.files, profileId) } catch (e: Exception) {
                                e.rethrowCancellation(); ShareSendState.Failed(e.message ?: "Failed")
                            }
                            states[row.key] = result
                            if (result == ShareSendState.Sent) ShareHook.used(row.destination)
                        }
                        sending = false
                    }
                }) { Text("Send") }
        }
        OutlinedTextField(text, { text = it }, enabled = !sending && !finished, label = { Text("Message") },
            modifier = Modifier.fillMaxWidth().heightIn(min = 96.dp).padding(horizontal = 16.dp, vertical = 8.dp))
        if (content.files.isNotEmpty()) Text(shareSummary(content.copy(text = "")), style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(horizontal = 16.dp))
        LazyColumn(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            items(rows, key = { it.key }) { row ->
                val route = routes[row.key]
                val state = states[row.key]
                Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                    val t = row.thread
                    if (t != null) ThreadPicture(t, row.title, api, 40)
                    else Avatar(row.title, route?.network.orEmpty(), row.person?.avatar.orEmpty(), api, 40)
                    Spacer(Modifier.width(12.dp))
                    Column(Modifier.weight(1f)) {
                        Text(row.title, style = MaterialTheme.typography.bodyLarge, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        val routeLabel = route?.takeIf { it.network.isNotBlank() }?.let {
                            networkWithAccount(accounts, it.network, it.accountId) + if (it.newChat != null) " · new chat" else ""
                        }
                        val detail = when (state) {
                            ShareSendState.Sending -> "Sending…"
                            ShareSendState.Sent -> "Sent"
                            is ShareSendState.Failed -> "Failed: ${state.reason}"
                            else -> route?.sendBlock ?: route?.reviewBlock ?: route?.fileReason(content.files) ?: routeLabel
                        }
                        detail?.let {
                            Text(it, style = MaterialTheme.typography.bodySmall, maxLines = 2,
                                color = if (state is ShareSendState.Failed) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                    }
                    val blocked = route?.reviewBlock != null && state == null
                    if (state is ShareSendState.Failed || blocked) TextButton(enabled = !sending, onClick = {
                        scope.launch {
                            // Opening hands over what was shared, as a single choice would, for the user to send there.
                            val leftover = if (state is ShareSendState.Failed && route?.reviewBlock == null) content.copy(text = "", files = emptyList())
                                else content.copy(text = text)
                            api.openShared(leftover, row.destination)
                            onDone()
                        }
                    }) { Text(if (blocked) "Open" else "Open chat") }
                }
            }
        }
    }
}

/**
 * Keeps the Direct Share targets current for the active profile (apps.md "Sharing to mux"): at once
 * on start and on a profile switch, then as chats change, at most once a minute.
 */
@Composable
fun ShareShortcutsSync(api: Api, profileId: String?) {
    val publish = ShareHook.publish ?: return
    LaunchedEffect(api, profileId) {
        val refresh = kotlinx.coroutines.channels.Channel<Unit>(kotlinx.coroutines.channels.Channel.CONFLATED)
        refresh.trySend(Unit)
        launch { api.client.events.collect { evt -> if (evt.type() in HubEvents) refresh.trySend(Unit) } }
        var last = 0L
        for (signal in refresh) {
            val wait = ShareShortcutRefreshMs - (nowMillis() - last)
            if (last > 0 && wait > 0) delay(wait)
            last = nowMillis()
            val threads = try { api.threads(HubFilter(profileId = profileId), 80) } catch (e: Exception) {
                e.rethrowCancellation(); continue
            }
            publish(rankShareTargets(threads, ShareHook.usage?.invoke().orEmpty(), nowMillis(), profileId))
        }
    }
}

private const val ShareShortcutRefreshMs = 60_000L

/** The thread key an opened screen counts towards, for ranking Direct Share targets. */
internal fun shareUsageKey(screen: Screen): String? = when (screen) {
    is Screen.Channel -> ShareDestination.Chat(screen.conversationId).key
    is Screen.Person -> ShareDestination.Person(screen.personId).key
    else -> null
}
