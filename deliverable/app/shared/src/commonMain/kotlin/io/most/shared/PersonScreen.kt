package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.foundation.layout.size
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SegmentedButton
import androidx.compose.material3.SegmentedButtonDefaults
import androidx.compose.material3.SingleChoiceSegmentedButtonRow
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.Channel.Factory.CONFLATED
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.builtins.MapSerializer
import kotlinx.serialization.builtins.nullable
import kotlinx.serialization.builtins.serializer
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

/**
 * The person view (views.md): the person's 1:1s on every network merged into one chat, with source
 * badges, and a composer whose Send button picks the reply channel. Tapping the header opens the
 * contact profile.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PersonScreen(
    api: Api,
    personId: Long,
    onBack: () -> Unit,
    onOpenConversation: (Long, String) -> Unit,
    onOpenProfile: (Long) -> Unit,
    initialNetworks: List<String> = emptyList(),
    initialAccountIds: List<String> = emptyList(),
    preferredSteamAccount: String = "",
    preferredSteamIdentity: Long = 0,
    preferredEmail: String = "",
    typedEmail: String = "",
) {
    val typed = typedEmail.isNotBlank()
    // The networks shown: a filtered hub passes the networks of the row it opened (views.md).
    val nets = initialNetworks
    val network = nets.singleOrNull()
    val netsNow by rememberUpdatedState(nets)
    val profileId = LocalProfiles.current?.scopeId ?: EverythingProfileId
    val profileNow by rememberUpdatedState(profileId)
    val accounts = LocalAccounts.current
    val accountsNow by rememberUpdatedState(accounts)
    val chatSearch = rememberChatSearch(personId)
    var highlight by remember { mutableStateOf<String?>(null) }
    var person by remember(typedEmail) { mutableStateOf<PersonDetail?>(null) }
    var entries by remember { mutableStateOf<List<TimelineEntry>>(emptyList()) }
    var hasOlder by remember { mutableStateOf(true) }
    var loadingOlder by remember { mutableStateOf(false) }
    var reply by remember(personId, profileId, preferredEmail) { mutableStateOf<ReplyTarget?>(null) }
    var honorSteamSelection by remember(personId, preferredSteamAccount, preferredSteamIdentity) {
        mutableStateOf(preferredSteamAccount.isNotBlank())
    }
    var honorEmailSelection by remember(personId, preferredEmail) { mutableStateOf(preferredEmail.isNotBlank()) }
    var sending by remember { mutableStateOf(false) }
    var multiOffered by remember(personId, profileId, nets, initialAccountIds) { mutableStateOf(emptyList<PersonMultiSendOption>()) }
    var multiMode by rememberSaveable(personId, profileId) { mutableStateOf(false) }
    var multiChecked by rememberSaveable(personId, profileId, stateSaver = jsonSaver(MapSerializer(String.serializer(), String.serializer()))) {
        mutableStateOf(emptyMap<String, String>())
    }
    var multiAttachment by rememberSaveable(personId, profileId, stateSaver = jsonSaver(PersonMultiAttachment.serializer().nullable)) {
        mutableStateOf<PersonMultiAttachment?>(null)
    }
    var multiOperation by rememberSaveable(personId, profileId, stateSaver = jsonSaver(PersonMultiOperation.serializer().nullable)) {
        mutableStateOf<PersonMultiOperation?>(null)
    }
    var multiSending by remember(personId, profileId) { mutableStateOf(false) }
    var multiError by remember(personId, profileId) { mutableStateOf<String?>(null) }
    var retryRoute by remember(personId, profileId) { mutableStateOf<Pair<PersonMultiSend, PersonMultiSendRoute>?>(null) }
    var multiRetrying by remember { mutableStateOf(false) }
    var discardRoute by remember(personId, profileId) { mutableStateOf<Pair<Long, PersonMultiSendRoute>?>(null) }
    var multiDiscarding by remember(personId, profileId) { mutableStateOf(false) }
    // The draft keeps an email's subject too (views.md "Composer").
    val storedDraft = if (typed) remember(api, typedEmail, profileId) { DraftState {} } else rememberDraft(api, threadId = "p:$personId")
    val draftParts = SubjectDraft(storedDraft)
    var emails by remember { mutableStateOf<List<EmailAddressOption>>(emptyList()) }
    var typedMailAccounts by remember { mutableStateOf(emptySet<String>()) }
    var emailReply by remember { mutableStateOf<EmailReplyTarget?>(null) }
    var emailReport by remember { mutableStateOf<EmailReportTarget?>(null) }
    // A Reply or Reply all writes into the email thread's own draft, which syncs with Gmail (email.md).
    val replyDraft = emailReply?.let { r -> key(r.conversationId) { rememberDraft(api, conversationId = r.conversationId) } }
    val composerText = ComposerText(draftParts, replyDraft)
    var draft by composerText::body
    var subject by draftParts::subject
    // While the target is "Email · <address>", the new email is also a standalone Gmail draft
    // (email.md, Drafts): continued on return, sent with its ID so Gmail drops it.
    val newEmailTo = (reply as? ReplyTarget.Email)?.option?.takeIf { emailReply == null && !multiMode }
    var standaloneId by remember { mutableStateOf("") }
    var standaloneReady by remember { mutableStateOf(false) }
    var typedDraftOwner by remember { mutableStateOf("") }
    var typedDraftLoaded by remember { mutableStateOf(false) }
    val typedDraftWrite = remember { Mutex() }
    val typedOption = emails.singleOrNull().takeIf { typed }
    LaunchedEffect(typedOption?.accounts) {
        val option = typedOption?.takeIf { it.canCompose } ?: return@LaunchedEffect
        if (typedDraftLoaded) return@LaunchedEffect
        val existing = try {
            typedEmailDraft(api.emailDrafts(profileId), option)
        } catch (e: Exception) { e.rethrowCancellation(); null }
        if (existing != null) {
            standaloneId = existing.id
            typedDraftOwner = existing.accountId
            if (!storedDraft.touched) {
                draftParts.subject = existing.subject
                draftParts.body = existing.body
                storedDraft.touched = false
            }
        }
        typedDraftLoaded = true
    }
    LaunchedEffect(newEmailTo?.address, newEmailTo?.defaultAccountId) {
        if (typed) return@LaunchedEffect
        standaloneReady = false
        standaloneId = ""
        val addr = newEmailTo?.address ?: return@LaunchedEffect
        val existing = try { api.emailDrafts() } catch (e: Exception) { e.rethrowCancellation(); emptyList() }
            .filter { it.accountId == newEmailTo.defaultAccountId && it.to.size == 1 && it.to[0].equals(addr, ignoreCase = true) && it.cc.isEmpty() }
            .maxByOrNull { it.updatedTs }
        if (existing != null) {
            standaloneId = existing.id
            if (draftParts.body.isBlank() && draftParts.subject.isBlank()) {
                draftParts.subject = existing.subject
                draftParts.body = existing.body
            }
        }
        standaloneReady = true
    }
    LaunchedEffect(newEmailTo?.address, newEmailTo?.defaultAccountId, standaloneReady, draftParts.subject, draftParts.body) {
        val to = newEmailTo ?: return@LaunchedEffect
        if (typed || !standaloneReady) return@LaunchedEffect
        delay(800)
        val subj = draftParts.subject
        val body = draftParts.body
        if (subj.isBlank() && body.isBlank()) {
            val id = standaloneId
            if (id.isNotBlank()) {
                standaloneId = ""
                try { api.emailDraftDelete(id) } catch (e: Exception) { e.rethrowCancellation() }
            }
            return@LaunchedEffect
        }
        try {
            standaloneId = api.emailDraftSet(EmailDraft(id = standaloneId, accountId = to.defaultAccountId,
                to = listOf(to.address), subject = subj, body = body), profileId).id
        } catch (e: Exception) { e.rethrowCancellation() }
    }
    LaunchedEffect(typedDraftLoaded, newEmailTo, sending, draftParts.subject, draftParts.body) {
        val to = newEmailTo ?: return@LaunchedEffect
        if (!typed || !typedDraftLoaded || sending || !storedDraft.touched) return@LaunchedEffect
        val subj = draftParts.subject
        val body = draftParts.body
        delay(800)
        typedDraftWrite.withLock {
            val owner = typedDraftOwner.ifBlank { to.defaultAccountId }
            if (to.accounts.none { it.id == owner }) return@withLock
            try {
                // Once a save starts, keep its returned ID available to a concurrent Send.
                withContext(NonCancellable) {
                    if (subj.isBlank() && body.isBlank()) {
                        if (standaloneId.isNotBlank()) api.emailDraftDelete(standaloneId, profileId)
                        standaloneId = ""
                        typedDraftOwner = ""
                    } else {
                        val saved = api.emailDraftSet(EmailDraft(id = standaloneId, accountId = owner,
                            to = listOf(to.address), subject = subj, body = body), profileId)
                        standaloneId = saved.id
                        typedDraftOwner = saved.accountId
                    }
                }
            } catch (e: Exception) { e.rethrowCancellation() }
        }
    }
    var error by remember { mutableStateOf<String?>(null) }
    var gone by remember { mutableStateOf(false) }
    var loadFailed by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val blocking = remember(api, scope, personId, profileId) { ChatBlockingActions(api, scope) }
    blocking.Dialog()
    val listState = rememberLazyListState()
    // The rows' keys, so jumps find a row by key, never by counting positions.
    val rowKeys = remember { RowKeys() }
    // Message bubbles, actions and media (views.md "Message bubbles"), shared with the channel view.
    val timeline = rememberTimelineActions(api) { error = it }
    val reveal = rememberTimeReveal()
    val refresh = remember { Channel<Unit>(CONFLATED) }
    val changedSources = remember(personId, profileId) { mutableSetOf<Long>() }
    val refreshAllDispatches = remember(personId, profileId) { mutableStateOf(false) }
    val opener = rememberUnreadOpener(personId, scope)
    val reading = rememberReadOpening()
    val active = LocalScreenActive.current
    val activeNow by rememberUpdatedState(active)
    LaunchedEffect(active) {
        if (active) {
            refreshAllDispatches.value = true
            refresh.trySend(Unit)
        }
    }

    suspend fun fetchTimeline(q: TimelineQuery): List<TimelineEntry> =
        if (typed) api.emailAddressTimeline(typedEmail, profileId, q) else api.timeline(personId, q, profileId)

    suspend fun fetchOlder(first: TimelineEntry, networks: List<String>): List<TimelineEntry> =
        fetchTimeline(TimelineQuery(accountIds = initialAccountIds, networks = networks, beforeTs = first.ts,
            beforeId = first.personCursor(), limit = 60))

    suspend fun reload() {
        if (typed) {
            val details = api.emailAddressDetails(typedEmail, profileId) ?: kotlin.error("Enter one valid email address.")
            val latest = fetchTimeline(TimelineQuery(limit = 60))
            val contact = details.person()
            person = contact
            emails = listOf(details.compose)
            typedMailAccounts = details.mailAccountIds.toSet()
            reply = resolveReply(contact, reply, details.replyOptions)
            val oldest = latest.firstOrNull()
            val latestKeys = latest.mapTo(HashSet(), ::personTimelineKey)
            val older = entries.filter {
                it.item?.accountId?.let(typedMailAccounts::contains) == true && personTimelineKey(it) !in latestKeys && oldest != null &&
                    (it.ts < oldest.ts || it.ts == oldest.ts && it.personCursor() < oldest.personCursor())
            }
            entries = older + latest
            return
        }
        val changed = changedSources.toSet()
        changedSources.clear()
        val refreshAll = refreshAllDispatches.value
        refreshAllDispatches.value = false
        // Only a person merged away or deleted closes the view; any other failure keeps it with Retry.
        val p = try { api.person(personId, profileId) } catch (e: CoreError) {
            if (e.isNoSuchPerson()) { gone = true; return }
            throw e
        }
        person = p
        emails = try { api.emailAddresses(personId, profileId) } catch (e: CoreError) { emptyList() }
        if (honorEmailSelection) {
            val exact = try { api.contactFieldEmailOption(personId, profileId, preferredEmail) }
                catch (e: Exception) { e.rethrowCancellation(); null }
            if (profileId != profileNow) return
            val option = exact?.takeIf { it.address == preferredEmail && it.canCompose }
            if (option != null) emails = emails.filterNot { it.address == option.address } + option
            reply = option?.let { ReplyTarget.Email(it) }
            if (option == null) error = "This address has no available email route."
        }
        // Opening: a network filter wins, then the contact's default, then the last used (views.md).
        val composerPerson = p.forPersonComposer(accountsNow)
        reply = when {
            honorEmailSelection -> reply
            honorSteamSelection -> steamReplyTarget(composerPerson, preferredSteamAccount, preferredSteamIdentity)
            reply == null -> network?.let { filterTarget(composerPerson, emails, it) } ?: resolveReply(composerPerson, null, emails)
            else -> resolveReply(composerPerson, reply, emails)
        }
        val latest = fetchTimeline(TimelineQuery(accountIds = initialAccountIds, networks = nets, limit = 60))
        val oldest = latest.firstOrNull()
        val latestKeys = latest.mapTo(HashSet(), ::personTimelineKey)
        val older = entries.filter {
            (it.item != null || it.multiSend != null) && personTimelineKey(it) !in latestKeys &&
                (oldest == null || it.ts < oldest.ts || it.ts == oldest.ts && it.personCursor() < oldest.personCursor())
        }.mapNotNull { entry ->
            val dispatch = entry.multiSend ?: return@mapNotNull entry
            val activeRoute = dispatch.routes.any { route ->
                route.conversationId in changed || personMultiRouteLabel(route) in
                    setOf(DeliveryLabel.Waiting, DeliveryLabel.Sending, DeliveryLabel.Retrying)
            }
            if (!refreshAll && !activeRoute) return@mapNotNull entry
            try {
                refreshPersonDispatchRow(entry, TimelineQuery(accountIds = initialAccountIds, networks = nets), ::fetchTimeline)
            } catch (e: Exception) { e.rethrowCancellation(); entry }
        }
        entries = older + latest
        try {
            multiOffered = visiblePersonMultiRoutes(api.personMultiSendOptions(personId, profileId))
        } catch (e: Exception) { e.rethrowCancellation() }
        // Open at the unread divider before marking read (views.md "Message bubbles").
        val counts = p.channels.associate { it.id to it.unreadCount }
        opener.onLoaded(listState, counts, { entries.mapNotNull { it.item } },
            loadAnchors = { api.loadUnreadAnchors(counts) },
            loadOlder = {
                val first = entries.firstOrNull() ?: return@onLoaded false
                val asked = netsNow
                val older = fetchOlder(first, asked)
                if (older.isEmpty()) hasOlder = false
                // A page asked under another network filter never mixes in; paging stops then.
                val merged = if (older.isEmpty()) null else prependOlder(entries, older, asked, netsNow)
                merged?.let { entries = it }
                merged != null
            },
            rowOf = { m -> rowKeys.indexOf(personRowKey(m.firstUnreadId)) })
        if (activeNow) for (c in p.channels) if (c.unreadCount > 0) reading.read(api, c.id) { activeNow }
    }

    LaunchedEffect(personId, nets, initialAccountIds, profileId) {
        entries = emptyList(); hasOlder = true
        launch {
            api.client.events.collect { evt ->
                val t = evt.type()
                if (typed) {
                    val item = evt["item"] as? JsonObject
                    val conversation = evt["conversation"] as? JsonObject
                    val account = ((item?.get("account_id") ?: conversation?.get("account_id")) as? JsonPrimitive)?.contentOrNull
                    val mailAccountChanged = account != null && account in typedMailAccounts
                    val changed = evt.long("conversation_id")
                    if (t in AccountListEvents || t == "people.changed" || t == "profiles.changed" || t == "person.avatars_changed" ||
                        (t == "item.added" && (item?.get("kind") as? JsonPrimitive)?.contentOrNull == "email" && mailAccountChanged) ||
                        (t == "conversation.changed" && mailAccountChanged) ||
                        (t == "item.changed" && entries.any { it.item?.conversationId == changed })) {
                        refresh.trySend(Unit)
                    }
                    return@collect
                }
                if (t == "hub.changed" || t == "people.changed") refreshAllDispatches.value = true
                if (t == "hub.changed" || t == "people.changed" || t == "broadcasts.changed" || t == "account.changed" ||
                    (honorSteamSelection && t == "steam.presence.changed")) refresh.trySend(Unit)
                if (t == "item.added" || t == "item.changed" || t == "conversation.changed") {
                    val conv = evt.long("conversation_id") ?: (evt["conversation"] as? JsonObject)?.long("id")
                    val p = person
                    if (conv == null || p == null || p.channels.any { it.id == conv }) {
                        if (conv != null) changedSources.add(conv)
                        refresh.trySend(Unit)
                    }
                }
            }
        }
        refresh.trySend(Unit)
        refresh.receiveAsFlow().collect {
            try { reload(); error = null; loadFailed = false } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message
                loadFailed = true
            }
            delay(400)
        }
    }

    LaunchedEffect(listState, personId, profileId, initialAccountIds) {
        snapshotFlow { listState.layoutInfo.visibleItemsInfo.lastOrNull()?.index ?: 0 }.collect { last ->
            if (hasOlder && !loadingOlder && entries.isNotEmpty() && last >= entries.size - 5) {
                loadingOlder = true
                try {
                    val asked = netsNow
                    val older = fetchOlder(entries.first(), asked)
                    if (older.isEmpty()) hasOlder = false
                    // A page asked under another network filter never mixes into this one.
                    else prependOlder(entries, older, asked, netsNow)?.let { entries = it }
                } catch (e: Exception) { e.rethrowCancellation();
                    error = e.message
                } finally {
                    loadingOlder = false
                }
            }
        }
    }

    // Choosing a network makes its 1:1 the default reply channel.
    val messagesAccounts = accounts.filter { it.network == "gmessages" }.map { it.id }.toSet()
    LaunchedEffect(network, person, emails, messagesAccounts) {
        if (typed || honorEmailSelection) return@LaunchedEffect
        val p = person?.forPersonComposer(accountsNow) ?: return@LaunchedEffect
        val preferred = network?.takeIf { it != reply?.network }?.let { filterTarget(p, emails, it) }
        reply = if (honorSteamSelection) steamReplyTarget(p, preferredSteamAccount, preferredSteamIdentity)
            else preferred ?: resolveReply(p, reply, emails)
    }

    fun act(block: suspend () -> Unit) {
        scope.launch {
            try { block(); error = null; refresh.trySend(Unit) } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
        }
    }

    if (gone) {
        // The person was merged into another one or no longer exists.
        LaunchedEffect(Unit) { onBack() }
        return
    }

    val p = person
    // Pending scheduled messages of the shown channels (views.md "Pending scheduled messages").
    val shownChannels = p?.channels?.filter { nets.isEmpty() || it.network in nets }.orEmpty()
    val seenPositions = rememberChatReadPositions(api, directSources = shownChannels.asSequence()
        .filter { it.kind == "dm" && (initialAccountIds.isEmpty() || it.accountId in initialAccountIds) }
        .map { it.id }.toSet())
    val pendingSends = rememberPendingSends(api, shownChannels.map { it.id }.toSet())
    // Hide, Block in mux and Forget in the chat header's menu (views.md "Person actions").
    val personActions = remember(api, scope, personId) {
        PersonActions(api, scope, notify = { message, undo ->
            scope.launch {
                val result = pendingSends.snackbar.showSnackbar(message, actionLabel = if (undo != null) "Undo" else null)
                if (result == androidx.compose.material3.SnackbarResult.ActionPerformed) undo?.invoke()
            }
        }, onForgotten = { onBack() })
    }
    personActions.Dialog()
    fun pickReply(next: ReplyTarget) {
        honorSteamSelection = false
        honorEmailSelection = false
        val nextEmail = (next as? ReplyTarget.Email)?.option
        if (!typed && (newEmailTo?.address != nextEmail?.address || newEmailTo?.defaultAccountId != nextEmail?.defaultAccountId)) {
            standaloneReady = false
            standaloneId = ""
        }
        reply = next
    }

    fun canSelectSource() =
        profileNow == profileId && !sending && !multiSending && timeline.editing == null && pendingSends.editing == null

    fun sourceSelection(resolve: () -> ReplyTarget?): (() -> Unit)? {
        if (!canSelectSource() || resolve() == null) return null
        return select@{
            if (!canSelectSource()) return@select
            val target = resolve() ?: return@select
            val conversation = (target as? ReplyTarget.Existing)?.channel?.id
            if (timeline.replyingTo?.conversationId != conversation) timeline.replyingTo = null
            multiMode = false
            if (emailReply?.conversationId != conversation) emailReply = null
            pickReply(target)
        }
    }

    Scaffold(topBar = {
        TopAppBar(
            title = {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    if (p != null && p.id > 0) ChatStoryAvatar(api, p.id, p.displayName, p.avatar, onOpenProfile = onOpenProfile,
                        networks = personHeaderNetworks(p.forPersonComposer(accounts)))
                    else if (typed) Avatar(typedEmail, "", api = api, size = 34)
                    Spacer(Modifier.width(8.dp))
                    Column(if (p != null && p.id > 0) Modifier.clickable { onOpenProfile(p.id) } else Modifier) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Text(if (p?.isSelf == true) "Me" else p?.displayName?.ifBlank { null } ?: typedEmail.ifBlank { "Person" }, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
                            TimelineFilterMark(nets)
                        }
                        if (p != null && !typed) ProfileAboutLine(api, personId = p.id)
                        if (p != null && !typed) ChatStoryLine(api, p.id, p.displayName, onOpenProfile)
                    }
                }
            },
            navigationIcon = { if (LocalConversationBackVisible.current) BackIconButton(onBack) },
            actions = {
                if (typed && p != null) ChatSearchButton(chatSearch)
                if (!typed && p != null) {
                    // Open in <Network>, one per network the person is on (views.md "Open in app"); the
                    // Discord and X ones also open the chat to call from.
                    val openInApp = rememberOpenInApp(api, p.channels)
                    CallButton(p.displayName, remember(p.identities, openInApp) { callOptions(p.identities, chatLinks = openInApp) })
                    val openUrl = rememberUrlOpener { error = it }
                    ChatSearchButton(chatSearch)
                    ThreadMenuButton(api, threadId = p.threadId, extra = { dismiss ->
                        DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Pin), text = { Text(if (p.pinned) "Unpin" else "Pin") }, onClick = {
                            dismiss(); act { if (p.pinned) api.unpin(p.threadId) else api.pin(p.threadId) }
                        })
                        blocking.PersonItem(p, p.channels.filter {
                            (nets.isEmpty() || it.network in nets) && (initialAccountIds.isEmpty() || it.accountId in initialAccountIds)
                        }, dismiss)
                        OpenInAppMenuItems(openInApp, dismiss, openUrl)
                        if (!p.isSelf && p.id > 0) {
                            androidx.compose.material3.HorizontalDivider()
                            personActions.MenuItems(p.id, p.displayName, p.networks, dismiss)
                        }
                    })
                }
            },
        )
    }, snackbarHost = { androidx.compose.material3.SnackbarHost(pendingSends.snackbar) }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize().imePadding()) {
            if (chatSearch.open && ChatSearchPanel(
                    api, chatSearch, "Search this conversation", p?.channels.orEmpty().filter { initialAccountIds.isEmpty() || it.accountId in initialAccountIds }
                        .map { it.network }, nets, accountIds = initialAccountIds,
                    modifier = Modifier.weight(1f).fillMaxWidth(), fetch = { q -> fetchTimeline(q) },
                ) { result ->
                    val hit = result.item ?: return@ChatSearchPanel
                    val isCurrent = chatSearch.claimPick()
                    scope.launch {
                        try {
                            val since = rowKeys.version
                            val page = entries.takeIf { rows -> rows.any { it.matchesPersonItem(hit.id) } }
                                ?: run {
                                    val parent = if (typed) null else api.locatePersonMultiSend(personId, profileId, hit.id, nets, initialAccountIds)
                                    personPageAround(parent?.ts ?: hit.ts, parent?.cursorId ?: hit.id, nets, initialAccountIds, ::fetchTimeline)
                                }
                            val match = page.firstOrNull { it.matchesPersonItem(hit.id) } ?: return@launch
                            if (!isCurrent() || profileNow != profileId) return@launch
                            entries = page
                            hasOlder = true
                            val target = if (match.multiSend != null) personTimelineKey(match)
                                else personRowKey(groupAlbums(page.mapNotNull { it.item }).visibleRowId(hit))
                            highlight = target
                            chatSearch.close()
                            rowKeys.awaitIndex(target, since)?.let { listState.scrollToItem(it) }
                        } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
                    }
                }) return@Column
            val emailImages = rememberRemoteImages(if (typed) "email:$typedEmail" else "person:$personId")
            val moments = if (typed) emptyList() else rememberPersonMoments(api, personId)
            EmailImagesBanner(api, emailImages)
            // What a call row's tap and menu open (views.md "Bubbles"): the person's call options and
            // chats' Open in app links; Message points the composer at the call's chat.
            val rowLinks = rememberOpenInApp(api, p?.channels.orEmpty())
            val callRowContext = remember(p?.identities, rowLinks, shownChannels) {
                CallRowContext(callOptions(p?.identities.orEmpty(), chatLinks = rowLinks), rowLinks,
                    onMessage = { call ->
                        shownChannels.firstOrNull { it.id == call.conversationId }?.let { pickReply(ReplyTarget.Existing(it)) }
                    },
                    saved = phoneContactKeys(p?.identities.orEmpty()).isNotEmpty())
            }
            LazyColumn(
                state = listState, reverseLayout = true,
                // Space between the last message and the composer (views.md "Composer").
                contentPadding = androidx.compose.foundation.layout.PaddingValues(bottom = 10.dp),
                modifier = Modifier.weight(1f).fillMaxWidth().padding(horizontal = 8.dp).swipeToRevealTimes(reveal),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) { keyedRows(rowKeys) {
                val reversed = entries.asReversed()
                val items = entries.mapNotNull { it.item }
                val albums = groupAlbums(items) // views.md "Albums"
                val runs = timelineMessageRuns(entries, albums, opener.mark?.firstUnreadId,
                    hasSeparator = { older, newer -> moments.any { it.ts > older && it.ts <= newer } })
                val deliveryTail = chatMessageTail(entries)
                val readers = visibleChatReadPositions(seenPositions, items, albums)
                val showSources = showTimelineSources(shownChannels.map { it.id }, entries)
                // Graph's moments newer than the last message sit just above the composer (graph.md "Moments in threads").
                val newestTs = reversed.firstOrNull()?.ts ?: 0L
                // The person typing in any of their shown 1:1 chats (views.md "Person view").
                item(key = "typing") {
                    val typing by rememberTypingLabel(api.typingStore, shownChannels.map { it.id }, isGroup = false)
                    TypingBubble(typing)
                }
                if (pendingSends.list.isNotEmpty()) item(key = "pending-sends") {
                    PendingSendBubbles(pendingSends, shownChannels.associate { it.id to it.network }) { m ->
                        // Edit: back in the composer, on its conversation, in send-later mode at its time.
                        multiMode = false
                        shownChannels.firstOrNull { it.id == m.conversationId }?.let { pickReply(ReplyTarget.Existing(it)) }
                        draft = m.text
                        pendingSends.startEdit(m)
                    }
                }
                if (moments.any { it.ts > newestTs }) item(key = "moments-now") { MomentLines(api, momentsBetween(moments, newestTs, null)) }
                items(reversed.size, key = { i -> personTimelineKey(reversed[i]) }) { i ->
                    val e = reversed[i]
                    val rowKey = personTimelineKey(e)
                    val highlightModifier = if (rowKey == highlight) Modifier.clip(RoundedCornerShape(16.dp))
                        .background(MaterialTheme.colorScheme.tertiaryContainer.copy(alpha = 0.5f)).padding(4.dp) else Modifier
                    e.multiSend?.let { dispatch ->
                        Column {
                            Box(highlightModifier) {
                                PersonMultiSendBubble(api, dispatch, reveal,
                                    selectRoute = { route -> sourceSelection { person?.multiSendReplyTarget(route, emails, accountsNow) } },
                                    onRetry = { route -> retryRoute = dispatch to route },
                                    onDiscard = { route -> discardRoute = dispatch.id to route },
                                    showDelivery = deliveryTail?.multiSend?.id == dispatch.id,
                                    readers = multiSendReadPositions(dispatch, seenPositions),
                                    onAttention = { route, recheck ->
                                        if (profileNow == profileId) scope.launch {
                                            try {
                                                val updated = api.leavePersonMultiSendAttention(personId, profileId, dispatch.id, route.id, recheck)
                                                val projection = updated.filtered(nets, initialAccountIds)
                                                entries = entries.map { if (it.multiSend?.id == updated.id) it.copy(multiSend = projection) else it }
                                                error = null
                                                refresh.trySend(Unit)
                                            } catch (e: Exception) {
                                                e.rethrowCancellation()
                                                error = e.message
                                            }
                                        }
                                    })
                            }
                            if (i > 0) MomentLines(api, momentsBetween(moments, e.ts, reversed[i - 1].ts))
                        }
                        return@items
                    }
                    val item = e.item ?: return@items
                    if (albums.hides(item)) return@items
                    val channel = p?.channels?.firstOrNull { it.id == item.conversationId }
                    val sourceNetwork = e.network.ifBlank { item.accountId.substringBefore(':') }
                    val sourceAccount = accountLabel(LocalAccounts.current, item.accountId)
                    val selectSource = sourceSelection {
                        val current = person
                        current?.channels?.firstOrNull {
                            it.id == item.conversationId && it.accountId == item.accountId &&
                                it.canUseComposer(accountsNow)
                        }?.let { ReplyTarget.Existing(it) }
                    }
                    // The unread divider sits above the first unread message (views.md).
                    Column {
                    if (opener.mark?.firstUnreadId == item.id) UnreadDivider(opener.mark?.count ?: 0)
                    Box(highlightModifier) {
                        val system = item.systemLine()
                        if (system != null) {
                            SystemLine(system)
                        } else if (item.kind == "message") {
                            MessageRow(api, item, isGroup = false, reveal = reveal, album = albums.albumOf(item),
                                actions = timeline.actionsFor(item,
                                    onReply = { multiMode = false; if (channel != null) pickReply(ReplyTarget.Existing(channel)) },
                                    onEdit = { multiMode = false; draft = it.editableText().orEmpty() },
                                    onMarkedUnread = { it, n -> opener.moveTo(it.id, n) },
                                    onSender = { onOpenProfile(personId) }),
                                network = sourceNetwork, account = sourceAccount, onSelectSource = selectSource,
                                directName = p?.displayName.orEmpty(), directAvatar = p?.avatar.orEmpty().ifBlank { channel?.avatar.orEmpty() },
                                canRevealDeleted = true, run = runs[item.id] ?: MessageRunPosition.Single,
                                deliveryItem = chatDeliveryItem(deliveryTail?.item, item, albums),
                                readers = readers[item.id].orEmpty())
                        } else if (item.kind == "email") {
                            // Reply and Reply all put the composer in email reply mode (views.md).
                            CompositionLocalProvider(LocalEmailReply provides { r -> multiMode = false; emailReply = r }) {
                                EmailBubble(api, item, reveal, channel?.title.orEmpty(), images = emailImages,
                                    onReport = { emailReport = item.reportTarget() }, onSelectSource = selectSource,
                                    onMarkedUnread = opener::apply,
                                    allowReply = !typed || typedOption?.accounts?.any { it.id == item.accountId } == true)
                            }
                        } else if (item.kind == "event") {
                            CalendarEventCard(item)
                        } else if (item.kind == "call") {
                            CompositionLocalProvider(LocalCallRowContext provides callRowContext) { CallRow(item, e.network) }
                        } else RevealRow(reveal, item.ts) {
                            PersonBubble(api, item, sourceNetwork.takeIf { showSources }.orEmpty(), sourceAccount, selectSource)
                        }
                    }
                    if (i > 0) MomentLines(api, momentsBetween(moments, item.ts, reversed[i - 1].ts))
                    }
                }
                if (entries.isEmpty() && p != null) {
                    if (typed || canMessage(p.forPersonComposer(accounts), emails)) {
                        item { Text("No messages with ${p.displayName.ifBlank { "this person" }} yet.", modifier = Modifier.padding(16.dp)) }
                    } else item(key = "no-chats") {
                        // No way to write (a person known only from Google Photos): no composer, the
                        // profile one tap away (views.md "Person view").
                        Row(Modifier.fillMaxWidth().padding(16.dp), verticalAlignment = Alignment.CenterVertically) {
                            Text(noChatsLine(p.displayName), modifier = Modifier.weight(1f, fill = false))
                            Text(" · ", color = MaterialTheme.colorScheme.onSurfaceVariant)
                            TextButton(onClick = { onOpenProfile(p.id) }) { Text("View profile") }
                        }
                    }
                }
            } }
            error?.let {
                Row(Modifier.padding(horizontal = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.weight(1f, fill = false))
                    if (loadFailed) TextButton(onClick = { refresh.trySend(Unit) }) { Text("Retry") }
                }
            }
            if (typed && person != null && typedOption?.canCompose != true) {
                Text(NoEmailAccount, modifier = Modifier.padding(horizontal = 12.dp, vertical = 8.dp))
            }
            if (honorSteamSelection && reply == null && person != null) {
                Text("The selected Steam account is unavailable for this friend.", modifier = Modifier.padding(horizontal = 12.dp))
            }
            val target = reply?.takeIf { route -> when (route) {
                is ReplyTarget.Existing -> route.channel.canUseComposer(accounts)
                is ReplyTarget.New -> route.option.canUseComposer(accounts)
                is ReplyTarget.Email -> true
            } }
            // After every send the newest message comes into view, also once it arrives (views.md "Composer").
            val toNewest = rememberScrollToNewest(listState, entries.lastOrNull()?.personCursor())
            // Sends on a reply channel; a "new chat" channel starts the 1:1 first. The tap is the explicit action.
            suspend fun sendOn(t: ReplyTarget, text: String, mentions: ChatMentionContext? = null, talk: Boolean = false): Item? {
                // Email: a reply to the chosen email, or a new email to the chosen address (views.md).
                emailReply?.let { r ->
                    val sent = api.emailReply(r.itemId, r.all, text, profileId)
                    emailReply = null
                    error = null
                    refresh.trySend(Unit)
                    toNewest()
                    return sent
                }
                if (t is ReplyTarget.Email) {
                    // The standalone draft goes with it, so Gmail drops it (email.md, Drafts).
                    if (typed) {
                        val sent = typedDraftWrite.withLock {
                            val draftId = standaloneId.takeIf { to ->
                                to.isNotBlank() && t.option.accounts.any { it.id == typedDraftOwner }
                            }.orEmpty()
                            api.emailCompose(t.option.defaultAccountId, listOf(t.option.address), emptyList(), subject, text,
                                draftId, profileId)
                        }
                        standaloneId = ""
                        typedDraftOwner = ""
                        subject = ""
                        error = null
                        refresh.trySend(Unit)
                        toNewest()
                        return sent
                    }
                    val draftId = standaloneId
                    standaloneId = ""
                    val sent = try {
                        api.emailCompose(t.option.defaultAccountId, listOf(t.option.address), emptyList(), subject, text, draftId, profileId)
                    } catch (e: Exception) { standaloneId = draftId; throw e }
                    subject = ""
                    error = null
                    refresh.trySend(Unit)
                    toNewest()
                    return sent
                }
                if (t is ReplyTarget.New && t.network == "steam") {
                    val sent = api.sendFirstSteamMessage(personId, profileId, t.option, text)
                    reply = ReplyTarget.Existing(PersonChannel(id = sent.conversationId, accountId = t.option.accountId, network = t.network, kind = "dm"))
                    error = null
                    refresh.trySend(Unit)
                    toNewest()
                    return sent
                }
                val conv = when (t) {
                    is ReplyTarget.Existing -> t.channel.id
                    is ReplyTarget.New -> api.startPersonChat(personId, profileId, t.option).id
                    is ReplyTarget.Email -> return null
                }
                if (talk && t is ReplyTarget.New) {
                    talkTextLimitError(text, api.features(conv).maxTextLength)?.let { error(it) }
                }
                // A reply or an edit in progress goes with it (views.md "Person view").
                val sent = timeline.send(conv, text, mentions)
                val account = when (t) {
                    is ReplyTarget.Existing -> t.channel.accountId
                    is ReplyTarget.New -> t.option.accountId
                    is ReplyTarget.Email -> ""
                }
                reply = ReplyTarget.Existing(PersonChannel(id = conv, accountId = account, network = t.network))
                error = null
                refresh.trySend(Unit)
                toNewest()
                return sent
            }
            val translateSend = rememberTranslateSend(api, (target as? ReplyTarget.Existing)?.channel?.id.takeUnless { multiMode },
                draft, { draft = it }) { text -> target?.let { sendOn(it, text) } }
            val availableRoutes = multiOffered.filter { it.network != "gmessages" || hasMessagesAccount(accounts, it.accountId) }
            val multiReady = availableRoutes.map { it.group }.distinct().size >= 2 && emailReply == null &&
                timeline.replyingTo == null && timeline.editing == null && pendingSends.editing == null
            val multi = if (multiMode || multiReady) PersonMultiMenu(multiMode, availableRoutes, multiChecked,
                onToggle = { checked -> multiMode = checked; multiError = null },
                onChecked = { checked -> multiChecked = checked; multiError = null }) else null
            val selectedRoutes = multi?.selected.orEmpty()
            val media = if (multiMode && multi?.canSend == true) personMultiMedia(selectedRoutes) else emptyMap()
            val attachment = multiAttachment
            val attachmentError = attachment?.let { personMultiAttachmentError(it, media, draft) }
            val canSendMulti = multi?.canSend == true && attachmentError == null && (draft.isNotBlank() || attachment != null)
            if (p != null && target != null) {
                val targetConv = (target as? ReplyTarget.Existing)?.channel?.id
                ReplyComposer(p.forPersonComposer(accounts), target, sending || multiSending || (typed && !typedDraftLoaded),
                    onPick = ::pickReply,
                    draft = draft, onDraft = { draft = it },
                    draftMentions = composerText.mentionContext, onMentionDraft = composerText::setComposerText,
                    allowMentions = timeline.editing == null,
                    multi = multi,
                    multiHasContent = canSendMulti,
                    contextBar = {
                        if (multiMode) {
                            multiError?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(horizontal = 8.dp)) }
                            if (multiChecked.size >= 2 && multi?.canSend != true) {
                                Text("Choose a route for each selected network.", style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(horizontal = 8.dp))
                            }
                            if (attachment != null) {
                                ComposeContextBar("Attachment", attachment.name, onClose = {
                                    if (!multiSending) { multiAttachment = null; multiError = null }
                                })
                            }
                            attachmentError?.let { Text(it, color = MaterialTheme.colorScheme.error,
                                style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(horizontal = 8.dp)) }
                        } else {
                            if (typed && typedDraftOwner.isNotBlank() && typedDraftOwner != newEmailTo?.defaultAccountId) {
                                typedOption?.accounts?.firstOrNull { it.id == typedDraftOwner }?.let {
                                    Text("Draft saved in ${it.address}", style = MaterialTheme.typography.bodySmall,
                                        modifier = Modifier.padding(horizontal = 8.dp))
                                }
                            }
                            if (!typed) PersonReplyChips(api, personId, profileId, target, p.channels, entries.mapNotNull { it.item }, draft,
                                timeline.replyingTo != null, timeline.editing != null,
                                idle = !sending && !multiSending && !multiMode && emailReply == null && pendingSends.editing == null && multiAttachment == null,
                                current = {
                                    val selected = (reply as? ReplyTarget.Existing)?.channel
                                    val captured = (target as? ReplyTarget.Existing)?.channel
                                    activeNow && profileNow == profileId && !sending && !multiSending && !multiMode &&
                                        draft.isBlank() && timeline.replyingTo == null && timeline.editing == null &&
                                        emailReply == null && pendingSends.editing == null && multiAttachment == null &&
                                        selected != null && captured != null && selected.id == captured.id &&
                                        selected.accountId == captured.accountId && selected.network == captured.network
                                }, onPick = { draft = it }, normalSend = { conv, text -> api.sendMessage(conv, text, profileId = profileId) },
                                accepted = { error = null; refresh.trySend(Unit); toNewest() }, onError = { error = it })
                            timeline.ContextBar(onCancelEdit = { draft = "" }, receiptChats = shownChannels
                                .filter { initialAccountIds.isEmpty() || it.accountId in initialAccountIds }.map { it.id })
                        }
                    },
                    emails = emails, subject = subject, onSubject = { subject = it },
                    emailReply = emailReply, onCancelEmailReply = { emailReply = null },
                    leading = {
                        if (multiMode) {
                            PersonMultiMediaButtons(api, media.filterValues { draft.isBlank() || it.caption }, multiSending,
                                onAttach = { multiAttachment = it; multiError = null }, onEmoji = { draft += it }, onError = { multiError = it })
                        } else {
                            val newChat = (target as? ReplyTarget.New)?.option
                            ComposerMediaButtons(api, targetConv, composerMedia(target, timeline::featuresFor), onInsertText = { draft += it },
                                replyTo = { timeline.replyingTo?.takeIf { it.conversationId == targetConv }?.nativeId },
                                onSent = { timeline.replyingTo = null; refresh.trySend(Unit) }, onError = { error = it },
                                startConversation = newChat?.takeUnless { it.network == "steam" }?.let { o -> { api.startPersonChat(personId, profileId, o).id } },
                                shareKey = ShareDestination.Person(personId).key,
                                mediaKnown = target !is ReplyTarget.Existing || timeline.featuresFor(target.channel.id).known)
                        }
                    },
                    // Send later… and Translate… are modes in the Send dropdown (views.md "Composer"); only an
                    // existing chat can be scheduled to.
                    onSchedule = if (!multiMode && targetConv != null && emailReply == null) { text, due, original -> pendingSends.schedule(targetConv, text, due, original) } else null,
                    pending = pendingSends.takeUnless { multiMode },
                    translate = translateSend.takeIf { !multiMode && targetConv != null && emailReply == null },
                    api = api, onSentInMode = { toNewest(); refresh.trySend(Unit) },
                    talkTextLimit = targetConv?.let { timeline.featuresFor(it).maxTextLength } ?: 0,
                    onTalkSend = { text, mentions ->
                        check(activeNow && profileNow == profileId && !sending) { "The selected chat is no longer ready to send" }
                        sendOn(target, text, mentions, talk = true)
                    },
                    onSend = send@{ mentions ->
                        if (multiMode) {
                            if (multiSending || !canSendMulti || !activeNow || profileNow != profileId) return@send
                            val payload = PersonMultiDraft(selectedRoutes.map { it.routeId }.sorted(), draft.trim(),
                                subject.trim().takeIf { selectedRoutes.any { it.email } }.orEmpty(), attachment)
                            val operation = personMultiOperation(multiOperation, payload)
                            multiOperation = operation
                            multiSending = true
                            multiError = null
                            // The submitted text leaves the composer and its saved draft at once, so the
                            // Inbox never shows an in-flight send as a draft (views.md "Hub list").
                            val cleared = clearSubmittedPersonMulti(draft, subject, payload)
                            draft = cleared.body
                            subject = cleared.subject
                            scope.launch {
                                try {
                                    api.sendPersonMultiSend(personId, profileId, operation)
                                    if (profileNow == profileId) {
                                        if (multiAttachment == payload.attachment) multiAttachment = null
                                        multiOperation = null
                                        refresh.trySend(Unit)
                                        toNewest()
                                    }
                                } catch (e: Exception) {
                                    e.rethrowCancellation()
                                    if (profileNow == profileId) {
                                        // Back into an untouched composer, so Send again checks the same submission.
                                        restoreUnsentPersonMulti(draft, subject, payload)?.let { draft = it.body; subject = it.subject }
                                        multiError = e.message ?: "Couldn’t confirm sending. Tap Send again to check the same submission."
                                        refresh.trySend(Unit)
                                    }
                                } finally { multiSending = false }
                            }
                            return@send
                        }
                        if (typed && (!activeNow || profileNow != profileId || sending)) return@send
                        if (mentions == null && emailReply == null && translateSend.interceptSend()) return@send
                        val original = draft
                        val originalMentions = composerText.mentionContext
                        val text = original.trim()
                        draft = ""
                        sending = true
                        scope.launch {
                            try {
                                sendOn(target, text, mentions)
                            } catch (e: Exception) { e.rethrowCancellation()
                                error = e.message
                                if (profileNow == profileId && draft.isEmpty()) composerText.setComposerText(original, originalMentions)
                            } finally {
                                sending = false
                            }
                        }
                    },
                )
            }
            translateSend.Sheet()
        }
    }
    retryRoute?.takeIf { active }?.let { (dispatch, route) ->
        AlertDialog(
            onDismissRequest = { if (!multiRetrying) retryRoute = null },
            title = { Text("Retry on ${networkLabel(route.network)}?") },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Text("Send this message again on the selected chat.")
                    if (route.error.isNotBlank()) Text(route.error)
                }
            },
            confirmButton = {
                TextButton(enabled = !multiRetrying && route.canRetry, onClick = {
                    if (multiRetrying || profileNow != profileId) return@TextButton
                    multiRetrying = true
                    scope.launch {
                        try {
                            val updated = api.retryPersonMultiSend(personId, profileId, dispatch.id, route.id)
                            if (profileNow == profileId) {
                                val projection = updated.filtered(nets, initialAccountIds)
                                entries = entries.map { if (it.multiSend?.id == updated.id) it.copy(multiSend = projection) else it }
                                error = null
                            }
                            refresh.trySend(Unit)
                        } catch (e: Exception) {
                            e.rethrowCancellation()
                            error = e.message ?: "Couldn’t retry the message."
                        } finally {
                            retryRoute = null
                            multiRetrying = false
                        }
                    }
                }) { Text(if (multiRetrying) "Retrying…" else "Retry") }
            },
            dismissButton = { TextButton(enabled = !multiRetrying, onClick = { retryRoute = null }) { Text("Cancel") } },
        )
    }
    discardRoute?.takeIf { active }?.let { (dispatchId, route) ->
        DiscardFailedSendDialog(
            networkLabel(route.network), busy = multiDiscarding, onDismiss = { discardRoute = null },
            onDiscard = {
                if (!multiDiscarding && profileNow == profileId) {
                    multiDiscarding = true
                    scope.launch {
                        try {
                            api.discardPersonMultiSend(personId, profileId, dispatchId, route.id)
                            if (profileNow == profileId) {
                                entries = entries.mapNotNull { entry ->
                                    val send = entry.multiSend?.takeIf { it.id == dispatchId } ?: return@mapNotNull entry
                                    val remaining = send.routes.filterNot { it.id == route.id }
                                    remaining.takeIf { it.isNotEmpty() }?.let { entry.copy(multiSend = send.copy(routes = it)) }
                                }
                                error = null
                            }
                            refresh.trySend(Unit)
                        } catch (e: Exception) {
                            e.rethrowCancellation()
                            error = e.message ?: "Couldn’t discard the message."
                        } finally {
                            discardRoute = null
                            multiDiscarding = false
                        }
                    }
                }
            },
        )
    }
    // A person view closes when the reported thread was its only conversation on any network.
    val viewIds = shownChannels.map { it.id }.toSet()
    emailReport?.let { target ->
        EmailReportDialog(api, target, onDismiss = { emailReport = null }, showSubject = true,
            viewConversationIds = viewIds.takeIf { it.isNotEmpty() }, onCloseView = onBack)
    }
    ScreenNotices(pendingSends.snackbar, viewIds)
}

@Composable
private fun PersonBubble(api: Api, item: Item, source: String, account: String?, onSelectSource: (() -> Unit)?) {
    val mine = item.fromMe
    Column(Modifier.fillMaxWidth(), horizontalAlignment = if (mine) Alignment.End else Alignment.Start) {
        MessageWithStatus(item, source, account, onSelectSource, reactions = {
            if (item.reactions.isNotEmpty()) {
                Text(item.reactions.joinToString("  ") { if (it.count > 1) "${reactionLabel(it)} ${it.count}" else reactionLabel(it) },
                    style = MaterialTheme.typography.labelMedium, modifier = Modifier.padding(horizontal = 8.dp))
            }
        }) {
            // Only emoji: large, with no bubble behind them (views.md "Jumbo emoji").
            val jumbo = remember(item.id, item.summary, item.payload) { item.jumboParts() }
            if (jumbo != null) JumboEmojiRow(api, jumbo) else Column(
                Modifier.sizeIn(maxWidth = 320.dp).clip(RoundedCornerShape(14.dp))
                    .background(if (mine) MaterialTheme.colorScheme.primaryContainer else MaterialTheme.colorScheme.surfaceVariant)
                    .padding(horizontal = 10.dp, vertical = 6.dp),
            ) {
                when {
                    item.redacted -> Text("Message deleted", fontStyle = FontStyle.Italic)
                    item.summary.isNotBlank() -> MessageText(api, item)
                    item.blobRef.isNotBlank() -> Text("(media)", fontStyle = FontStyle.Italic)
                    else -> Text("(unsupported message)", fontStyle = FontStyle.Italic)
                }
                if (item.isArrival() && !item.redacted) ArrivalActions(item)
            }
        }
    }
}

/**
 * The person view's composer text: the email thread's own draft while replying to an email, else
 * the person thread's draft body (its subject stays in [parts]).
 */
private class ComposerText(private val parts: SubjectDraft, private val reply: DraftState?) {
    val mentionContext get() = if (reply != null) reply.mentionContext else parts.mentionContext

    fun setComposerText(text: String, mentions: ChatMentionContext?) {
        if (reply != null) reply.setComposerText(text, mentions) else parts.setComposerText(text, mentions)
    }

    var body: String
        get() = reply?.value ?: parts.body
        set(v) { if (reply != null) reply.value = v else parts.body = v }
}

