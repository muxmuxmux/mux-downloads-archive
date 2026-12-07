package io.most.shared

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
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
import androidx.compose.material3.Button
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.Channel.Factory.CONFLATED
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.launch

/** The channel view: one conversation, like a normal chat app, with a text composer (views.md). */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ChannelScreen(api: Api, conversationId: Long, title: String, onBack: () -> Unit, onOpenProfile: (Long) -> Unit = {}, onOpenGroup: (Long) -> Unit = {},
    /** Opens another conversation, such as a tracking update's email or a trip's other booking. */
    onOpenConversation: (Long) -> Unit = {},
    blastReply: BlastReply? = null,
    onOpenThreadProfile: (Long, String) -> Unit = { _, _ -> },
    scheduledId: Long? = null,
    muxLink: String? = null,
    onOpenMuxLink: (String, MuxAILinkDestination) -> Unit = { _, _ -> },
    onVerifyLocalSend: (Long, String) -> Unit = { _, _ -> },
    /** Opens the mux profile, from the mux chat's header and its account prompts (mux-ai.md "Profile"). */
    onOpenMuxProfile: () -> Unit = {},
    onOpenMuxSettings: () -> Unit = onOpenMuxProfile,
) {
    var conv by remember { mutableStateOf<Conversation?>(null) }
    var items by remember { mutableStateOf<List<Item>>(emptyList()) }
    var hasOlder by remember { mutableStateOf(true) }
    var loadingOlder by remember { mutableStateOf(false) }
    val archived = conv?.takeIf { it.archiveReadOnly }
    if (archived != null) {
        ArchivedChannelContent(api, archived, onBack)
        return
    }
    val draftState = rememberDraft(api, conversationId = conversationId)
    var draft by draftState
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val listState = rememberLazyListState()
    // The rows' keys, so jumps find a row by key, never by counting positions.
    val rowKeys = remember { RowKeys() }
    val chatSearch = rememberChatSearch(conversationId)
    var searchHighlight by remember(conversationId) { mutableStateOf<Long?>(null) }
    // Message actions (views.md "Message actions"): the reply or edit in progress and what the network supports.
    var replyingTo by remember { mutableStateOf<Item?>(null) }
    var editing by remember { mutableStateOf<Item?>(null) }
    // An email bubble's Reply or Reply all puts the composer in reply mode (views.md "Reply channel").
    var emailReply by remember { mutableStateOf<EmailReplyTarget?>(null) }
    // Read again when an account connects or disconnects, so the menu follows the connection (views.md "Message actions").
    var accountRevision by remember { mutableStateOf(0) }
    var receiptRevision by remember { mutableStateOf(0) }
    var customizationRevision by remember { mutableStateOf(0) }
    val features by produceState(ChatFeatures.Unknown, conversationId, IncognitoState.revision, conv?.unreadCount, accountRevision, receiptRevision, customizationRevision) {
        value = try { api.features(conversationId) } catch (e: Exception) { e.rethrowCancellation(); ChatFeatures.Unknown }
    }
    var appliedBlastReply by rememberSaveable(conversationId, blastReply?.itemId) { mutableStateOf(false) }
    LaunchedEffect(blastReply, conv, features.reply) {
        val quote = blastReply ?: return@LaunchedEffect
        val channel = conv ?: return@LaunchedEffect
        if (appliedBlastReply || channel.id != conversationId) return@LaunchedEffect
        if (channel.kind == "email_thread" && quote.emailSubject != null) {
            emailReply = EmailReplyTarget(quote.itemId, conversationId, all = false, label = quote.sender, subject = quote.emailSubject)
            appliedBlastReply = true
        } else if (features.reply && quote.nativeId.isNotBlank()) {
            replyingTo = Item(quote.itemId, conversationId = conversationId, nativeId = quote.nativeId, senderName = quote.sender, summary = quote.summary)
            appliedBlastReply = true
        }
    }
    val reveal = rememberTimeReveal()
    val chatActions = rememberChatActions(api) { onBack() }
    val opener = rememberUnreadOpener(conversationId, scope)
    val reading = rememberReadOpening()
    val active = LocalScreenActive.current
    val profileId = LocalProfiles.current?.scopeId
    val localSendProfile = profileId ?: EverythingProfileId
    val localSend = if (conv?.isLocalSendThread() == true) {
        rememberLocalSendChatState(api, conversationId, localSendProfile, active)
    } else LocalSendChatState()
    // The mux assistant's streamed reply, running turn and provider accounts (mux-ai.md "The conversation").
    val muxAI = if (conv?.network == MuxAINetwork) rememberMuxAIChat(api, conversationId) else null
    val nearbyPerson by produceState<Long?>(null, api, conv?.takeIf { it.isNearbyDeviceThread() }?.id, profileId, active) {
        value = null
        if (!active || conv?.isNearbyDeviceThread() != true) return@produceState
        suspend fun load() {
            try { value = api.nearbyDevice(conversationId, localSendProfile)?.personId?.takeIf { it > 0 } }
            catch (e: Exception) { e.rethrowCancellation() }
        }
        load()
        api.client.events.collect { event -> if (event.isNearbyProfileEvent() || event.type() == "conversation.changed") load() }
    }
    val profileNow by rememberUpdatedState(profileId)
    val activeNow by rememberUpdatedState(active)
    val openMuxLinkNow by rememberUpdatedState(onOpenMuxLink)
    var linkJob by remember { mutableStateOf<Job?>(null) }
    fun openMuxLink(link: String) {
        linkJob?.cancel()
        linkJob = scope.launch {
            val dest = try { api.resolveMuxAILink(link, profileId) }
                catch (e: Exception) { e.rethrowCancellation(); null }
            if (!activeNow || profileNow != profileId) return@launch
            error = if (dest == null) MuxAILinkUnavailable else null
            if (dest != null) openMuxLinkNow(link, dest)
        }
    }
    val unread = opener.mark
    val dirty = remember(conversationId) { Channel<Unit>(CONFLATED) }
    LaunchedEffect(active) { if (active) dirty.trySend(Unit) }
    // A GitHub thread's state, CI and reason (github.md "Rendering").
    val githubThread = rememberGitHubThread(api, conv)
    // A tracking chat's status card (tracking.md "Status card").
    val trackingCard = rememberTrackingCard(api, conv)
    val trackingPill = remember(conversationId) { TrackingPillState() }
    PlatformBackHandler(enabled = trackingPill.expanded) { trackingPill.collapse() }

    DisposableEffect(conversationId) {
        UiState.visibleConversationId = conversationId
        onDispose { if (UiState.visibleConversationId == conversationId) UiState.visibleConversationId = null }
    }

    suspend fun reloadLatest() {
        // Refresh the newest page and keep older pages already loaded.
        val latest = api.items(conversationId, limit = 50)
        val oldestLatest = latest.firstOrNull()?.ts ?: Long.MAX_VALUE
        val latestIds = latest.mapTo(HashSet()) { it.id }
        val older = items.filter { it.ts < oldestLatest && it.id !in latestIds }
        items = older + latest
    }

    suspend fun jumpToMessage(hit: Item, isCurrent: () -> Boolean = { true }): Boolean {
        val since = rowKeys.version
        val page = items.takeIf { rows -> rows.any { it.id == hit.id } } ?: jumpPage(hit, { q ->
            api.channelTimeline(conversationId, q).map { TimelineEntry("item", it.ts, item = it) }
        }, emptyList()).mapNotNull { it.item }
        if (!isCurrent() || page.none { it.id == hit.id && !it.redacted }) return false
        items = page
        hasOlder = true
        val target = groupAlbums(page).visibleRowId(hit)
        searchHighlight = target
        chatSearch.close()
        val key = page.firstOrNull { it.id == target }?.channelRowKey() ?: target
        return rowKeys.awaitIndex(key, since)?.let { listState.scrollToItem(it); true } ?: false
    }

    // Opening a direct chat lets the core read its theme where the network offers that, at most once
    // a day and under the network's pacing (chat-networks.md "Telegram").
    LaunchedEffect(conversationId, conv?.kind) {
        if (muxLink == null && conv?.kind == "dm") try {
            api.openedChatLook(conversationId)
        } catch (e: Exception) { e.rethrowCancellation() }
    }
    LaunchedEffect(conversationId, profileId) {
        launch {
            api.client.events.collect { evt ->
                when (evt.type()) {
                    "item.added", "item.changed" -> if (evt.long("conversation_id") == conversationId) dirty.trySend(Unit)
                    "conversation.changed" ->
                        if ((evt["conversation"] as? kotlinx.serialization.json.JsonObject)?.long("id") == conversationId) {
                            receiptRevision++
                            dirty.trySend(Unit)
                        }
                    "person.avatars_changed", "people.changed" ->
                        if (conv?.let { it.kind == "email_thread" || it.isGitHubThread() } == true) dirty.trySend(Unit)
                    "account.changed", "core.ready" -> {
                        accountRevision++
                        if (muxLink != null) dirty.trySend(Unit)
                    }
                    "profiles.changed" -> if (muxLink != null) dirty.trySend(Unit)
                    // The chat's customizations or its Use network theme choice (chat-networks.md "Chat customizations").
                    "conversation.customization_changed", "prefs.changed" -> {
                        val changed = evt.long("conversation_id")
                        if (changed == conversationId || (changed == 0L && evt.type() == "conversation.customization_changed")) customizationRevision++
                    }
                }
            }
        }
        dirty.trySend(Unit)
        var markedRead = false
        var linkOpened = false
        if (muxLink != null) {
            items = emptyList()
            conv = null
        }
        dirty.receiveAsFlow().collect {
            try {
                val linked = muxLink?.let { api.resolveMuxAILink(it, profileId) }
                if (linked != null && (linked.conversationId != conversationId || profileNow != profileId)) {
                    throw CoreError(MuxAILinkUnavailable)
                }
                conv = api.conversation(conversationId, profileId)
                if (conv == null && muxLink != null) {
                    error = MuxAILinkUnavailable
                    items = emptyList()
                    return@collect
                }
                if (conv?.archiveReadOnly == true) return@collect
                reloadLatest()
                if (linked != null && !linkOpened) {
                    val anchor = linked.item
                    if (anchor != null && !jumpToMessage(anchor) { activeNow && profileNow == profileId }) {
                        items = emptyList()
                        conv = null
                        error = MuxAILinkUnavailable
                        return@collect
                    }
                    error = null
                    linkOpened = true
                }
                if (muxLink != null) return@collect
                if (!markedRead && scheduledId == null) {
                    // Open at the unread divider (views.md): rows are the typing line, then the
                    // messages newest first, with the divider right after the first unread one.
                    val counts = mapOf(conversationId to (conv?.unreadCount ?: 0))
                    opener.onLoaded(listState, counts, { items }, loadAnchors = { api.loadUnreadAnchors(counts) },
                        loadOlder = {
                            val older = if (items.isEmpty()) emptyList() else api.items(conversationId, beforeTs = items.first().ts, limit = 50)
                            if (older.isEmpty()) hasOlder = false else items = withOlderPage(older, items)
                            older.isNotEmpty()
                        },
                        rowOf = { rowKeys.indexOf("unread") })
                }
                if (activeNow && (!markedRead || (conv?.unreadCount ?: 0) > 0)) {
                    markedRead = true
                    // Opening, not the user's Mark as read: the receipt policy decides (Manual leaves it unread).
                    reading.read(api, conversationId) { activeNow }
                }
            } catch (e: Exception) { e.rethrowCancellation();
                if (muxLink != null) {
                    conv = null
                    items = emptyList()
                    error = MuxAILinkUnavailable
                    return@collect
                }
                error = e.message
            }
            delay(300)
        }
    }

    // Load older items when the user scrolls to the top (the end of the reversed list).
    LaunchedEffect(listState) {
        snapshotFlow { listState.layoutInfo.visibleItemsInfo.lastOrNull()?.index ?: 0 }.collect { last ->
            if (hasOlder && !loadingOlder && items.isNotEmpty() && last >= items.size - 5) {
                loadingOlder = true
                try {
                    val older = api.items(conversationId, beforeTs = items.first().ts, limit = 50)
                    if (older.isEmpty()) hasOlder = false else items = withOlderPage(older, items)
                } catch (e: Exception) { e.rethrowCancellation();
                    error = e.message
                }
                loadingOlder = false
            }
        }
    }

    // Pending scheduled messages of this chat (views.md "Pending scheduled messages").
    val pendingSends = rememberPendingSends(api, setOf(conversationId))
    // Hide, Block in mux and Forget for a 1:1 chat's person (views.md "Person actions").
    val personActions = remember(api, scope, conversationId) {
        PersonActions(api, scope, notify = { message, undo ->
            scope.launch {
                val result = pendingSends.snackbar.showSnackbar(message, actionLabel = if (undo != null) "Undo" else null)
                if (result == androidx.compose.material3.SnackbarResult.ActionPerformed) undo?.invoke()
            }
        }, onForgotten = { onBack() })
    }
    personActions.Dialog()
    ScreenNotices(pendingSends.snackbar, setOf(conversationId))
    var selectedScheduledId by rememberSaveable(conversationId, scheduledId) { mutableStateOf(scheduledId) }
    var scheduledPanel by remember { mutableStateOf<ScheduledSend?>(null) }
    LaunchedEffect(api, conversationId, selectedScheduledId) {
        val id = selectedScheduledId ?: return@LaunchedEffect
        val refresh = Channel<Unit>(CONFLATED)
        val conversations = setOf(conversationId)
        launch {
            api.client.events.collect {
                if (it.type() == "scheduled.changed" && pendingSendsChanged(it, conversations)) refresh.trySend(Unit)
            }
        }
        refresh.trySend(Unit)
        for (ignored in refresh) {
            try {
                val entry = api.scheduledEntry(conversationId, id)
                if (entry?.send?.opensPanel() == true) {
                    scheduledPanel = entry.send
                    continue
                }
                scheduledPanel = null
                val status = entry?.send?.status
                if ((status == "sent" || status == "sent_late") && entry?.item?.let { jumpToMessage(it) } != true) {
                    error = "The sent message is no longer available in this conversation."
                }
                selectedScheduledId = null
                break
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message
                selectedScheduledId = null
                scheduledPanel = null
                break
            }
        }
    }
    scheduledPanel?.let { message ->
        fun dismiss() {
            scheduledPanel = null
            selectedScheduledId = null
        }
        ScheduledMessagePanel(message, pendingSends, onDismiss = ::dismiss, onEdit = {
            dismiss()
            draft = it.text
            pendingSends.startEdit(it)
        })
    }
    // Unsubscribe for an email thread's sender (email.md "Unsubscribe").
    val unsubscribe = rememberUnsubscribe(api, conv)
    var emailReport by remember { mutableStateOf<EmailReportTarget?>(null) }
    val isGroup = conv?.kind == "group" && conv?.threadKind == "group"
    val senderAvatars = rememberGroupSenderAvatars(api, items)
    val seenPositions = rememberChatReadPositions(
        api, groupId = conversationId.takeIf { conv?.kind == "group" },
        directSources = if (conv?.kind == "dm") setOf(conversationId) else emptySet(),
    )
    val calendarItem = if (conv?.kind == "event") items.lastOrNull { it.kind == "event" && !it.redacted } else null
    val calendarEvent = remember(calendarItem) { calendarItem?.eventPayload() }
    val openCalendarEvent = LocalCalendarOpenEvent.current
    val group by produceState<GroupDetail?>(null, conversationId, isGroup, conv?.avatar, active, profileId) {
        if (isGroup) value = try {
            api.group(conversationId, profileId)
        } catch (e: Exception) { e.rethrowCancellation(); null }
    }
    val linkedInArchive = rememberLinkedInChatArchive(api, conversationId.takeIf { conv?.network == "linkedin" })
    var showLinkedInArchive by remember(conversationId) { mutableStateOf(false) }
    if (showLinkedInArchive && linkedInArchive != null) {
        ModalBottomSheet(onDismissRequest = { showLinkedInArchive = false }) {
            LinkedInArchivePanel(
                api, linkedInArchive.accountId, FileImportStatus(messages = linkedInArchive.messages),
                onBack = { showLinkedInArchive = false }, conversation = linkedInArchive.conversation,
            )
        }
    }

    Scaffold(topBar = {
        TopAppBar(
            title = {
                val channel = conv
                // The mux chat's header opens the mux profile, never a person's (mux-ai.md "Profile").
                val muxProfile = channel?.opensMuxProfile() == true
                val dmPerson = channel?.takeUnless { muxProfile }?.channelProfilePerson(nearbyPerson)
                val market = channel?.takeIf { it.threadKind == "marketplace" }?.let { marketplaceParts(it.title) }
                val groupName = group?.takeIf { g -> g.conversations.count { it.kind == "group" } == 1 }
                    ?.customName?.ifBlank { null }
                val chatTitle = market?.listing ?: groupName ?: channel?.title?.ifBlank { null } ?: title.ifBlank { "Chat" }
                val sourceOnAvatar = channel?.let {
                    it.hasThreadProfile() || calendarEvent != null || channelUsesChatHeader(it)
                } == true
                val openHeader = when {
                    muxProfile -> Modifier.clickable(onClickLabel = "Open mux profile", onClick = onOpenMuxProfile)
                    channel?.hasThreadProfile() == true -> Modifier.clickable(onClickLabel = "Open conversation profile") {
                        onOpenThreadProfile(conversationId, chatTitle)
                    }
                    calendarItem != null && calendarEvent != null && openCalendarEvent != null ->
                        Modifier.clickable(onClickLabel = "Open event details") { openCalendarEvent(calendarItem.eventReference()) }
                    else -> Modifier
                }
                Row(openHeader, verticalAlignment = Alignment.CenterVertically) {
                    if (channel != null && sourceOnAvatar) {
                        when {
                            channel.kind == "email_thread" -> {
                                EmailThreadPicture(chatTitle, channel.avatarMembers, api, size = 34, networks = listOf(channel.network))
                            }
                            channel.isGitHubThread() -> GitHubThreadPicture(chatTitle, channel.avatar, channel.avatarMembers, api,
                                size = 34, networks = listOf(channel.network))
                            calendarItem != null && calendarEvent != null -> CalendarEventPicture(
                                rememberCalendarEventAvatars(api, calendarItem, calendarEvent), api, size = 34, networks = listOf(channel.network),
                            )
                            channel.kind == "group" -> {
                                val members = remember(group?.members) { group?.members.orEmpty().map { it.avatarMember() } }
                                GroupPicture(chatTitle, group?.avatar ?: channel.avatar, members, api,
                                    size = 34, networks = listOf(channel.network))
                            }
                            muxProfile -> MuxAssistantAvatar(api, channel.avatar, size = 34)
                            dmPerson != null -> ChatStoryAvatar(api, dmPerson, chatTitle, channel.avatar, channel.network, onOpenProfile)
                            else -> Avatar(chatTitle, channel.network, channel.avatar, api, size = 34)
                        }
                        Spacer(Modifier.width(8.dp))
                    } else if (channel != null) {
                        // Tracking uses the same product picture as its hub row (shopping.md).
                        chatHeaderPicture(channel)?.let { uri ->
                            Avatar(chatTitle, channel.network, uri, api, size = 34)
                            Spacer(Modifier.width(8.dp))
                        }
                    }
                    ChannelProfileTitle(dmPerson, onOpenProfile, if (isGroup) ({ onOpenGroup(conversationId) }) else null) {
                        Text(chatTitle, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        val profileNetwork = channel?.takeIf { it.kind == "dm" }?.network
                        val profileRefresh = profileNetwork?.let { networkSpec(it)?.profileAboutRefreshLabel }
                        if (profileRefresh != null || profileNetwork in setOf("whatsapp", "telegram", "signal", "slack", "matrix") ||
                            profileNetwork?.let { networkSpec(it)?.gatewayFriendStatus } == true) {
                            ProfileAboutLine(api, conversationId = conversationId, refreshProvider = when (profileNetwork) {
                                "telegram" -> "Telegram bio"
                                "slack" -> "Slack status"
                                else -> profileRefresh
                            })
                        }
                        if (dmPerson != null) ChatStoryLine(api, dmPerson, chatTitle, onOpenProfile)
                        if (market != null) MarketplaceLabel(market.party)
                        githubThread?.let { GitHubStateChips(it) }
                        if (channel != null) ChannelSourceSubtitle(api, channel, sourceOnAvatar)
                        // The running mux assistant turn's live status (mux-ai.md "Replies").
                        if (muxAI != null) MuxAIHeaderStatus(muxAI.stream)
                        if (channel?.isLocalSendThread() == true) {
                            LocalSendHeaderChip(api, channel.id, channel.nativeId, localSendProfile, localSend.transfers, onError = { error = it })
                        }
                    }
                }
            },
            navigationIcon = { if (LocalConversationBackVisible.current) BackIconButton(onBack) },
            actions = {
                // A 1:1's Call button, next to the "…" menu (views.md "Call").
                val dmPerson = conv?.takeIf { it.kind == "dm" }?.threadPersonId
                val callee by produceState<PersonDetail?>(null, dmPerson) {
                    value = dmPerson?.let { id -> runCatching { api.person(id) }.getOrNull() }
                }
                // Open in <Network>: the chat or email thread in its own app (views.md "Open in app").
                val openInApp = conv?.let { c ->
                    openInAppEntries(listOf(OpenInAppSource(c.network, c.accountId, c.lastActivityTs, features.openUrl)))
                }.orEmpty()
                callee?.let { pd ->
                    CallButton(pd.displayName, remember(pd.identities, conv?.network, openInApp) {
                        callOptions(pd.identities, conv?.network.orEmpty(), chatLinks = openInApp)
                    })
                }
                val openUrl = rememberUrlOpener { error = it }
                if (conv != null && conv?.network != TrackingNetwork) ChatSearchButton(chatSearch)
                if (conv?.kind != "email_thread" && conv?.network != "github") ThreadMenuButton(api, conversationId = conversationId,
                    extra = { dismiss ->
                        ThreadPinMenuItem(api, scope, conversationId = conversationId, dismiss = dismiss)
                        if (conv?.isLocalSendThread() == true) {
                            DropdownMenuItem(text = { Text("Verify device") }, onClick = {
                                dismiss()
                                onVerifyLocalSend(conversationId, localSendProfile)
                            })
                            LocalSendTrustMenuItem(api, conversationId, onError = { error = it }, dismiss = dismiss)
                        }
                        chatActions.HeaderItems(conv, features, dismiss, opener::apply)
                        NetworkThemeMenuItem(features) { on ->
                            dismiss()
                            scope.launch { error = runAction { api.setPref(conversationId, NetworkThemePref, if (on) "" else "off") } }
                        }
                        OpenInAppMenuItems(openInApp, dismiss, openUrl)
                        TrackingMenuItems(trackingCard, conv, dismiss, onError = { error = it })
                        if (linkedInArchive != null) {
                            MenuItem("Archived messages", Glyphs.Archive, onClick = {
                                dismiss()
                                showLinkedInArchive = true
                            })
                        }
                        val person = callee
                        if (dmPerson != null && person != null && !person.isSelf) {
                            androidx.compose.material3.HorizontalDivider()
                            personActions.MenuItems(dmPerson, person.displayName, person.networks, dismiss)
                        }
                    })
                EmailThreadMenu(api, conv, onBack, onMarkedUnread = opener::apply, extra = { dismiss ->
                    ThreadPinMenuItem(api, scope, conversationId = conversationId, dismiss = dismiss)
                    UnsubscribeMenuItems(unsubscribe, dismiss)
                    OpenInAppMenuItems(openInApp, dismiss, openUrl)
                })
                GitHubThreadMenu(api, conv, githubThread, onLeave = onBack, onError = { error = it })
            },
        )
    }, snackbarHost = { androidx.compose.material3.SnackbarHost(pendingSends.snackbar) }) { padding ->
        CompositionLocalProvider(LocalAudioPlayer provides rememberAudioPlayer()) {
        Column(Modifier.padding(padding).fillMaxSize().imePadding()) {
            if (chatSearch.open && ChatSearchPanel(
                    api, chatSearch, "Search this conversation", listOfNotNull(conv?.network),
                    modifier = Modifier.weight(1f).fillMaxWidth(), fetch = { q ->
                        api.channelTimeline(conversationId, q).map {
                            TimelineEntry("item", it.ts, conv?.network.orEmpty(), it)
                        }
                    },
                ) { result ->
                    val hit = result.item ?: return@ChatSearchPanel
                    val isCurrent = chatSearch.claimPick()
                    scope.launch {
                        try {
                            jumpToMessage(hit, isCurrent)
                        } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
                    }
                }) return@Column
            if (active && conv?.isLocalSendThread() == true) {
                LocalSendChatControls(api, conversationId, localSendProfile, localSend, onError = { error = it })
            }
            val emailImages = rememberRemoteImages("conv:$conversationId")
            val emailParticipants = rememberEmailThreadParticipants(api, conv?.takeIf { it.kind == "email_thread" }?.id)
            EmailImagesBanner(api, emailImages)
            UnsubscribeBar(unsubscribe, onLeave = onBack)
            // A tracking chat's card floats over the timeline, collapsed to one line (tracking.md "Collapsed and expanded").
            val pinned = trackingCard.card?.takeIf { conv?.network == TrackingNetwork }
            // A Google Photos export email's import bar (google-photos.md "In the email's conversation").
            val gphotosStatus by GPhotosState.status.collectAsState()
            val exportHere = pinned == null && exportOf(gphotosStatus, listOf(conversationId)) != null
            // The standard chat status bar takes its own room above the timeline, so the email stays
            // readable below it (views.md "Chat status bar").
            if (exportHere) GPhotosExportBar(api, conversationId)
            val timelineNetwork = conv?.network.orEmpty()
            val firstUnreadId = unread?.firstUnreadId
            val timeline = remember(items, timelineNetwork, firstUnreadId, seenPositions) {
                chatTimelineRows(items, timelineNetwork, firstUnreadId, seenPositions)
            }
            val currentOnOpenProfile by rememberUpdatedState(onOpenProfile)
            // Remembered, so the message rows keep equal actions while typing or a streamed reply
            // reruns the list's content, and skip recomposing.
            val actions = remember(features, conversationId, profileId, api) { MessageActions(
                features = features,
                onReply = { editing = null; replyingTo = it },
                onEdit = { replyingTo = null; editing = it; draft = it.editableText().orEmpty() },
                onReact = { it, key -> scope.launch { error = toggleReaction(api, conversationId, it, key) } },
                onDelete = { it -> scope.launch { error = runAction { api.deleteForEveryone(conversationId, it.nativeId) } } },
                onQuoteTap = { nativeId ->
                    // The quoted message's row by its key, whatever rows sit below it.
                    val row = items.firstOrNull { it.nativeId == nativeId }?.let { rowKeys.indexOf(it.channelRowKey()) } ?: -1
                    if (row >= 0) scope.launch { listState.animateScrollToItem(row) }
                },
                onSender = { ident -> scope.launch { try { currentOnOpenProfile(api.personOfIdentity(ident)) } catch (e: Exception) { e.rethrowCancellation(); error = e.message } } },
                onForward = { it, to -> scope.launch { error = runAction { api.forward(it.nativeId, to, profileId) } } },
                onDeleteForMe = { it -> scope.launch { error = runAction {
                    api.deleteForMe(conversationId, it.nativeId, failedOnly = it.fromMe && it.sendStatus == "failed")
                } } },
                retry = { api.retryChatSend(it, profileId); reloadLatest() },
                onMarkUnread = { it ->
                    reading.markUnread(conversationId, scope, { error = it }, opener::apply) {
                        UnreadAction(it.id, api.markUnreadFrom(conversationId, it.nativeId))
                    }
                },
            ) }
            // The mux assistant's stored replies, read once per item list (mux-ai.md "Replies").
            val muxCache = remember(conversationId) { MuxAIReplyCache() }
            if (muxAI != null) {
                val stored = muxCache.of(items).stored
                // A streamed reply's text is let go once its stored item is in the list.
                LaunchedEffect(stored) { muxAI.stream = muxAI.stream.settled(stored) }
            }
            // What a call row's tap and menu open (views.md "Bubbles"): the 1:1 person's call options
            // and this chat's Open in app link.
            val rowPersonId = conv?.takeIf { it.kind == "dm" }?.threadPersonId
            val rowPerson by produceState<PersonDetail?>(null, rowPersonId) {
                value = rowPersonId?.let { id -> runCatching { api.person(id) }.getOrNull() }
            }
            val callRowContext = remember(rowPerson, conv?.network, conv?.accountId, features.openUrl) {
                val links = conv?.let { c -> openInAppEntries(listOf(OpenInAppSource(c.network, c.accountId, c.lastActivityTs, features.openUrl))) }.orEmpty()
                CallRowContext(rowPerson?.let { callOptions(it.identities, conv?.network.orEmpty(), chatLinks = links) }.orEmpty(), links,
                    saved = phoneContactKeys(rowPerson?.identities.orEmpty()).isNotEmpty())
            }
            Box(Modifier.weight(1f).fillMaxWidth().chatThemeBackground(features)) {
            LazyColumn(
                state = listState, reverseLayout = true,
                // Space between the last message and the composer (views.md "Composer"), and under the pinned card.
                contentPadding = androidx.compose.foundation.layout.PaddingValues(bottom = 10.dp, top = if (pinned != null) TrackingPillClearance else 0.dp),
                modifier = Modifier.fillMaxSize().padding(horizontal = 8.dp).swipeToRevealTimes(reveal),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) { keyedRows(rowKeys) {
                val isGroup = conv?.kind != "dm"
                // The label is read inside the row, so a typing change recomposes only this row.
                item(key = "typing") {
                    val typing by rememberTypingLabel(api.typingStore, listOf(conversationId), isGroup)
                    TypingBubble(typing)
                }
                // The mux assistant's replies not stored yet, newest at the bottom. Each is keyed as its
                // stored item will be, so the stored item takes the same row (mux-ai.md "Replies").
                val muxStatus = muxAI?.stream?.status
                // The same item list as the rows below, so a reply is never both live and stored.
                val muxReplies = if (muxAI != null) muxCache.of(items) else MuxAIReplyCache.None
                muxAI?.stream?.liveRows(muxReplies.stored)?.asReversed()?.forEach { view ->
                    item(key = view.key, contentType = MuxAIReplyContentType) { MuxAIReplyRow(view, null, actions, ::openMuxLink) }
                }
                // Pending scheduled messages, after the newest message (views.md "Pending scheduled messages").
                if (pendingSends.list.isNotEmpty()) item(key = "pending-sends") {
                    PendingSendBubbles(pendingSends, mapOf(conversationId to conv?.network.orEmpty())) { m ->
                        draft = m.text
                        pendingSends.startEdit(m)
                    }
                }
                val albums = timeline.albums
                val runs = timeline.runs
                val deliveryTail = timeline.deliveryTail
                val readers = timeline.readers
                items.asReversed().forEach { item ->
                    val muxReply = muxReplies.byItem[item.id]
                    item(key = muxReply?.key ?: item.id, contentType = if (muxReply != null) MuxAIReplyContentType else item.kind) { Column(searchHighlightModifier(item.id == searchHighlight)) {
                        // A tracking chat or trip gathers the emails and texts themselves (tracking.md "What is in a chat").
                        item.via?.let { TrackingViaLabel(it, onOpenConversation) }
                        val system = item.systemLine()
                        if (system != null) SystemLine(system)
                        else if (item.kind == "email") CompositionLocalProvider(LocalEmailReply provides { r -> emailReply = r },
                            LocalEmailThreadParticipants provides emailParticipants) {
                            val emailThread = conv?.takeIf { it.id == item.conversationId && it.kind == "email_thread" }
                            EmailBubble(api, item, reveal, emailThread?.title.orEmpty(),
                                onLeave = onBack, images = emailImages, onReport = { emailReport = item.reportTarget() },
                                onMarkedUnread = opener::apply)
                        }
                        else if (item.kind == "event") CalendarEventCard(item)
                        else if (item.kind == "call") CompositionLocalProvider(LocalCallRowContext provides callRowContext) { CallRow(item, conv?.network.orEmpty()) }
                        else if (item.kind == MuxAICardKind) MuxAICard(api, item, items, muxAI, onSettings = onOpenMuxSettings)
                        // A tracking update, with Open email or Open text (tracking.md "What is in a chat").
                        else if (item.kind == "tracking") TrackingUpdateRow(item, onOpenConversation)
                        // A GitHub comment (github.md "Rendering"); Reply quotes it in the posted comment.
                        else if (item.kind == "github") GitHubBubble(api, item,
                            onReply = { editing = null; replyingTo = it }, onError = { error = it },
                            sender = item.senderIdentityId?.let(senderAvatars::get), onOpenProfile = onOpenProfile)
                        // A mux assistant reply: the same bubble it streamed in (mux-ai.md "Replies").
                        else if (muxReply != null) MuxAIReplyRow(muxReply.withStatus(muxStatus), item, actions, ::openMuxLink)
                        else if (!albums.hides(item)) MessageRow(api, item, isGroup = isGroup, reveal = reveal,
                            network = conv?.network, account = accountLabel(LocalAccounts.current, item.accountId),
                            actions = actions, album = albums.albumOf(item),
                            senderAvatar = item.senderIdentityId?.let(senderAvatars::get),
                            directName = conv?.title.orEmpty().takeIf { !isGroup }.orEmpty(),
                            directAvatar = conv?.avatar.orEmpty().takeIf { !isGroup }.orEmpty(),
                            canRevealDeleted = item.conversationId == conversationId,
                            run = runs[item.id] ?: MessageRunPosition.Single,
                            deliveryItem = chatDeliveryItem(deliveryTail, item, albums),
                            readers = readers[item.id].orEmpty())
                    } }
                    if (unread?.firstUnreadId == item.id) item(key = "unread") { UnreadDivider(unread?.count ?: 0) }
                }
            } }
            pinned?.let { card ->
                TrackingPinnedCard(card, trackingPill, Modifier.align(Alignment.TopCenter)) {
                    if (card.kind == "trip") TripCard(api, card, onOpenConversation, onChanged = {}, onError = { error = it }, embedded = true)
                    else TrackingStatusCard(card, onOpenConversation, embedded = true, onSplit = {
                        scope.launch { error = runAction { api.trackingSplitAuto(card.conversationId) } }
                    })
                }
            }
            }
            (error ?: chatActions.error)?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(horizontal = 12.dp)) }
            ReceiptBanner(api, listOf(conversationId), { features })
            chatActions.Dialogs()
            TypingSender(api, conversationId, if (editing == null) draft else "", enabled = features.typing && features.sendTyping)
            // After every send the newest message comes into view, also once it arrives (views.md "Composer").
            val toNewest = rememberScrollToNewest(listState, items.lastOrNull()?.id)
            // The conversation's "always translate and send" setting applies here too (views.md).
            val translateSend = rememberTranslateSend(api, conversationId, draft, { draft = it }) { text ->
                val replyTo = replyingTo
                api.sendMessage(conversationId, text, replyTo?.nativeId, profileId = profileId).also {
                    replyingTo = null
                    reloadLatest()
                    toNewest()
                }
            }
            translateSend.Sheet()
            val composeConversation = conv ?: return@Column
            if (composeConversation.network == "imessage") {
                SystemSourcesHook.openMessages?.let { open ->
                    TextButton(onClick = open) { Text("Open Messages") }
                }
                return@Column
            }
            if (composeConversation.network == PhoneSmsNetwork || composeConversation.network == PhoneNetwork ||
                composeConversation.network == "gmessages" && !hasMessagesAccount(LocalAccounts.current, composeConversation.accountId)
            ) return@Column
            // The shared composer (views.md "Composer"): toolbar above, rounded field, Send on the right.
            // A calendar event has nothing to send to (calendar-meetings.md).
            if (conv?.kind == "event") return@Column
            // Nor does a Quick Share device: most only watches arrivals (nearby-share.md).
            if (conv?.network == ArrivalsNetwork) return@Column
            // Nor does a tracking chat: most only reads what it finds (tracking.md "What the user sees").
            if (conv?.network == TrackingNetwork) return@Column
            if (conv?.network in ReceiveOnlyEmailNetworks &&
                LocalAccounts.current.none { it.id == conv?.accountId && it.outgoingSmtp }
            ) return@Column
            // With no mux assistant account left, the composer offers to add one (mux-ai.md "Accounts and providers").
            if (muxAI != null && muxAI.providers?.providers?.isEmpty() == true) {
                MuxAINoAccount(onAdd = onOpenMuxSettings)
                return@Column
            }
            val channel = PersonChannel(id = conversationId, accountId = conv?.accountId.orEmpty(), network = conv?.network.orEmpty(),
                kind = conv?.kind.orEmpty(), title = conv?.title.orEmpty())
            // Suggested replies above the composer while the last message is theirs (views.md "Composer").
            val replySettings = rememberReplySettings(api)
            // Only where the composer's Send works now (the core's send flag), so a tap never fails on routing.
            val chipsShown = replyChipsShown(replySettings, conv, items, draft, replyingTo != null, editing != null) && pendingSends.editing == null &&
                emailReply == null && features.replySendBlock() == null
            val replyChips = rememberReplySuggestions(api, conversationId, items.lastOrNull()?.id, chipsShown, items.lastOrNull()?.replyTurnHash())
            ReplyComposer(listOf(channel), emptyList(), ReplyTarget.Existing(channel), sending = false, onPick = {},
                draft = draft, onDraft = { draft = it },
                draftMentions = draftState.mentionContext, onMentionDraft = draftState::setComposerText,
                allowMentions = editing == null,
                emailReply = emailReply, onCancelEmailReply = { emailReply = null },
                // Send later… and Translate… sit in the Send dropdown as modes (views.md "Composer").
                onSchedule = if (editing == null && emailReply == null && conv?.kind != "email_thread" && conv?.network != "steam" && muxAI == null) { text, due, original -> pendingSends.schedule(conversationId, text, due, original) } else null,
                pending = pendingSends,
                translate = translateSend.takeIf { editing == null && emailReply == null && conv?.kind != "email_thread" && muxAI == null },
                api = api, onSentInMode = { toNewest(); scope.launch { reloadLatest() } },
                contextBar = {
                    if (muxAI != null) MuxAIComposerBar(api, muxAI)
                    val turn = latestPersonReplyItem(items)
                    val activation = if (chipsShown && turn != null) ReplyChipActivation(channel, profileId, turn.id, turn.replyTurnHash()) else null
                    SendableReplyChips(api, replyChips, activation,
                        current = {
                            activeNow && profileNow == profileId && conv?.id == conversationId &&
                                conv?.accountId == channel.accountId && conv?.network == channel.network &&
                                draft.isBlank() && replyingTo == null && editing == null && emailReply == null && pendingSends.editing == null
                        }, onEdit = { draft = it }, normalSend = { convId, text -> api.sendMessage(convId, text, profileId = profileId) },
                        // Like typed text: in the mux assistant chat the reply starts the assistant's next turn.
                        accepted = { error = null; muxAI?.started(); reloadLatest(); toNewest() }, onError = { error = it },
                        ownerKey = listOf("channel", conversationId, profileId))
                    replyingTo?.let { r -> ComposeContextBar("Replying to ${if (r.fromMe) "yourself" else r.senderName.ifBlank { conv?.title.orEmpty() }}", r.summary) { replyingTo = null } }
                    editing?.let { e -> ComposeContextBar("Editing", e.summary) { editing = null; draft = "" } }
                },
                leading = {
                    if (editing == null) {
                        val threadWithoutFiles = conv?.kind == "email_thread" || conv?.network == "github"
                        ComposerMediaButtons(api, conversationId, composerMedia(features).takeUnless { threadWithoutFiles },
                            onInsertText = { draft += it }, replyTo = { replyingTo?.nativeId },
                            onSent = { replyingTo = null; scope.launch { reloadLatest(); toNewest() } },
                            onError = { error = it }, captionLast = muxAI != null,
                            talkGroup = conv?.kind == "group", talkMux = muxAI != null,
                            shareKey = ShareDestination.Chat(conversationId).key, mediaKnown = features.known || threadWithoutFiles)
                    }
                },
                talkTextLimit = features.maxTextLength,
                onTalkSend = { text, mentions ->
                    check(activeNow && profileNow == profileId && editing == null) { "The selected chat is no longer ready to send" }
                    val mail = emailReply
                    val item = if (mail != null) api.emailReply(mail.itemId, mail.all, text, profileId)
                        else api.sendMessage(conversationId, text, replyingTo?.nativeId, mentions, profileId)
                    replyingTo = null
                    emailReply = null
                    error = null
                    if (mail == null) muxAI?.started()
                    if (item != null && item.conversationId == conversationId && items.none { it.id == item.id }) {
                        items = (items + item).sortedBy { it.ts }
                    }
                    dirty.trySend(Unit)
                    toNewest()
                },
                onSend = { mentions ->
                    if (mentions == null && editing == null && emailReply == null && translateSend.interceptSend()) return@ReplyComposer
                    val original = draft
                    val originalMentions = draftState.mentionContext
                    val text = original.trim()
                    draft = ""
                    val replyTo = replyingTo
                    val edit = editing
                    val mail = emailReply
                    replyingTo = null
                    editing = null
                    emailReply = null
                    scope.launch {
                        submitChannelComposer(
                            submit = {
                                when {
                                    mail != null -> api.emailReply(mail.itemId, mail.all, text, profileId)
                                    edit != null -> {
                                        api.editMessage(conversationId, edit.nativeId, text)
                                        null
                                    }
                                    else -> api.sendMessage(conversationId, text, replyTo?.nativeId, mentions, profileId)
                                }
                            },
                            onAccepted = { item ->
                                error = null
                                if (edit == null && mail == null) muxAI?.started()
                                if (item != null && item.conversationId == conversationId && items.none { it.id == item.id }) {
                                    items = (items + item).sortedBy { it.ts }
                                }
                                dirty.trySend(Unit)
                                toNewest()
                            },
                            onRejected = { message ->
                                error = message
                                if (draft.isEmpty()) draftState.setComposerText(original, originalMentions)
                                replyingTo = replyTo
                                editing = edit
                                emailReply = mail
                            },
                        )
                    }
                })
        }
        }
    }
    emailReport?.let { target ->
        EmailReportDialog(api, target, onDismiss = { emailReport = null }, onApplied = { unsubscribe?.reload() },
            // The thread was this view's only content: return to the previous screen (email.md "Report an email").
            viewConversationIds = setOf(conversationId), onCloseView = onBack)
    }
}

internal suspend fun submitChannelComposer(
    submit: suspend () -> Item?,
    onAccepted: (Item?) -> Unit,
    onRejected: (String) -> Unit,
) {
    val item = try {
        submit()
    } catch (e: Exception) {
        e.rethrowCancellation()
        onRejected(e.message ?: "Failed")
        return
    }
    onAccepted(item)
}

internal fun Conversation.isGitHubThread(): Boolean = kind == "thread" && network == "github"

internal fun Conversation.isLocalSendThread(): Boolean = kind == "dm" && network == "localsend"

internal fun Conversation.isKdeConnectThread(): Boolean = kind == "dm" && network == "kdeconnect"

internal fun Conversation.isNearbyDeviceThread(): Boolean = isKdeConnectThread() || isLocalSendThread()

internal fun Conversation.hasThreadProfile(): Boolean = kind == "email_thread" || isGitHubThread()

internal fun Conversation.channelProfilePerson(nearbyPerson: Long?): Long? =
    if (isNearbyDeviceThread()) nearbyPerson else threadPersonId.takeIf { kind == "dm" }

@Composable
internal fun ChannelProfileTitle(
    personId: Long?,
    onOpenProfile: (Long) -> Unit,
    onOpenGroup: (() -> Unit)? = null,
    content: @Composable () -> Unit,
) {
    Column(when {
        personId != null -> Modifier.clickable(onClickLabel = "Open contact profile") { onOpenProfile(personId) }
        onOpenGroup != null -> Modifier.clickable(onClickLabel = "Open group profile", onClick = onOpenGroup)
        else -> Modifier
    }) { content() }
}

internal fun channelUsesChatHeader(c: Conversation): Boolean =
    (c.kind == "dm" || c.kind == "group") && c.threadKind != "marketplace" && c.network != TrackingNetwork

internal fun channelHeaderSourceLabel(c: Conversation, accounts: List<Account>): String? =
    if (channelUsesChatHeader(c)) accountLabel(accounts, c.accountId)
    else networkWithAccount(accounts, c.network, c.accountId)

@Composable
private fun ChannelSourceSubtitle(api: Api, c: Conversation, sourceOnAvatar: Boolean) {
    val label = channelHeaderSourceLabel(c, LocalAccounts.current)
    val nearby = c.network == "bitchat"
    if (label != null || nearby) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            if (!sourceOnAvatar) NetworkIcon(c.network, 12)
            if (label != null) Text(label, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            if (nearby) BitchatNearbyChip(api)
        }
    }
}

/** Tracking uses its hub picture or the same fallback avatar. */
fun chatHeaderPicture(c: Conversation): String? = if (c.network == TrackingNetwork) c.avatar else null
