package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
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
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private const val BlastPageSize = 50

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun BlastScreen(
    api: Api,
    blastId: Long,
    firstItemId: Long,
    onBack: () -> Unit,
    onEdit: () -> Unit,
    onOpenSource: (Long, String, BlastReply?) -> Unit,
) {
    var group by remember(blastId) { mutableStateOf<BlastGroup?>(null) }
    var entries by remember(blastId) { mutableStateOf(emptyList<BlastEntry>()) }
    var older by remember(blastId) { mutableStateOf(emptyList<BlastEntry>()) }
    var hasOlder by remember(blastId) { mutableStateOf(true) }
    var loadingOlder by remember { mutableStateOf(false) }
    var draft by rememberSaveable(blastId, stateSaver = TextFieldValue.Saver) { mutableStateOf(TextFieldValue()) }
    var review by remember(blastId) { mutableStateOf<BlastPreview?>(null) }
    var availableTokens by remember(blastId, group?.members) { mutableStateOf(emptyList<String>()) }
    var example by remember(blastId, group?.members, draft.text) { mutableStateOf<BlastExample?>(null) }
    var previewing by remember { mutableStateOf(false) }
    var confirming by remember { mutableStateOf(false) }
    var reviewError by remember { mutableStateOf<String?>(null) }
    var emailReport by remember { mutableStateOf<EmailReportTarget?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var retry by remember { mutableStateOf<Broadcast?>(null) }
    var retrying by remember { mutableStateOf(false) }
    var discard by remember(blastId) { mutableStateOf<Pair<Long, BroadcastRecipient>?>(null) }
    var discarding by remember(blastId) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val focus = LocalFocusManager.current
    val listState = rememberLazyListState()
    val chatSearch = rememberChatSearch(blastId)
    var searchTarget by remember(blastId) { mutableStateOf<String?>(null) }
    var jumpTarget by remember(blastId) { mutableStateOf<String?>(null) }
    val reveal = rememberTimeReveal()
    val refresh = remember(blastId) { Channel<Unit>(Channel.CONFLATED) }

    DisposableEffect(blastId) {
        UiState.visibleBlastId = blastId
        onDispose { if (UiState.visibleBlastId == blastId) UiState.visibleBlastId = null }
    }

    LaunchedEffect(api, blastId) {
        launch { UiState.resumed.collect { resumed -> if (resumed) refresh.trySend(Unit) } }
        launch {
            api.client.events.collect { event ->
                val id = event.long("id")
                val people = event.changedAvatarPeople()
                if (event.type() in setOf("core.ready", "account.changed") ||
                    (event.type() == "blast.changed" && (id == null || id == blastId)) ||
                    (people.isNotEmpty() && group?.hasChangedMemberAvatar(people) == true)
                ) refresh.trySend(Unit)
            }
        }
        refresh.trySend(Unit)
        for (ignored in refresh) {
            try {
                val detail = api.blast(blastId)
                group = detail
                val latest = api.blastTimeline(blastId, limit = BlastPageSize)
                val first = latest.firstOrNull()?.ts
                if (first != null && older.isNotEmpty()) {
                    // Keep the rows between the part already loaded and the new latest page.
                    older = (older + entries).filter { it.ts < first }.distinctBy { it.key }
                }
                entries = latest
                if (UiState.resumed.value && UiState.visibleBlastId == blastId && detail.unseen > 0) api.readBlast(blastId)
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message
            }
            delay(250)
        }
    }
    LaunchedEffect(api, blastId, group?.members, draft.text) {
        if (group == null) return@LaunchedEffect
        val body = draft.text
        if (body.isNotBlank()) delay(250)
        try {
            val personalization = api.blastPersonalization(blastId, body)
            availableTokens = personalization.availableTokens
            example = personalization.example
        } catch (e: Exception) {
            e.rethrowCancellation()
            availableTokens = emptyList()
        }
    }

    val timeline = remember(entries, older) {
        (entries.asReversed() + older.asReversed()).distinctBy { it.key }.sortedByDescending { it.ts }
    }
    LaunchedEffect(jumpTarget, timeline, chatSearch.open) {
        val key = jumpTarget ?: return@LaunchedEffect
        if (!chatSearch.open) {
            val row = timeline.indexOfFirst { it.key == key }
            if (row >= 0) {
                listState.scrollToItem(row)
                jumpTarget = null
            }
        }
    }
    val senderAvatars = rememberGroupSenderAvatars(api, remember(timeline) { timeline.mapNotNull { it.item } })
    var jumped by rememberSaveable(blastId, firstItemId) { mutableStateOf(false) }
    LaunchedEffect(firstItemId, timeline) {
        if (firstItemId == 0L || jumped) return@LaunchedEffect
        val row = timeline.indexOfFirst { it.item?.id == firstItemId }
        if (row >= 0) {
            listState.scrollToItem(row)
            jumped = true
        }
    }

    fun preview() {
        if (previewing || draft.text.isBlank() || group == null) return
        val text = draft.text
        focus.clearFocus()
        previewing = true
        scope.launch {
            try {
                review = api.previewBlast(blastId, text)
                reviewError = null
                error = null
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message
            } finally {
                previewing = false
            }
        }
    }

    fun retryFailures(broadcast: Broadcast) {
        if (retrying) return
        retrying = true
        scope.launch {
            try {
                api.retryBlast(blastId, broadcast.id)
                retry = null
                refresh.trySend(Unit)
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message
                retry = null
            } finally {
                retrying = false
            }
        }
    }

    Scaffold(topBar = {
        TopAppBar(
            title = {
                val blast = group
                Row(
                    Modifier.clickable(enabled = blast != null && !previewing, onClickLabel = "Edit audience", onClick = onEdit),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    BlastAvatar(blast, api, 34)
                    Spacer(Modifier.width(8.dp))
                    Column {
                        Text(blast?.name ?: "Blast", maxLines = 1, overflow = TextOverflow.Ellipsis)
                        if (blast != null) Text("Blast · ${blast.members.size} recipients", style = MaterialTheme.typography.labelSmall)
                    }
                }
            },
            navigationIcon = { BackIconButton(onBack) },
            actions = { if (group != null) ChatSearchButton(chatSearch) },
        )
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize().imePadding()) {
            error?.let { message ->
                Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(message, color = MaterialTheme.colorScheme.error, modifier = Modifier.weight(1f))
                    TextButton(onClick = { error = null; refresh.trySend(Unit) }) { Text("Reload") }
                }
            }
            if (chatSearch.open && ChatSearchPanel(
                    api, chatSearch, "Search this Blast",
                    group?.searchNetworks.orEmpty(),
                    modifier = Modifier.weight(1f).fillMaxWidth(),
                    fetch = { q -> api.searchBlast(blastId, q).map {
                        TimelineEntry(it.kind, it.ts, it.conversation?.network.orEmpty(), it.item, broadcast = it.broadcast)
                    } },
                ) { hit ->
                    val target = hit.item?.let { "item:${it.id}" } ?: "send:${hit.broadcast?.id}"
                    val isCurrent = chatSearch.claimPick()
                    scope.launch {
                        try {
                            val loaded = timeline.toMutableList()
                            while (isCurrent() && loaded.none { it.key == target }) {
                                val before = loaded.minOfOrNull { it.ts } ?: 0
                                val page = api.blastTimeline(blastId, beforeTs = before, limit = 200)
                                if (page.isEmpty()) return@launch
                                loaded += page
                            }
                            if (!isCurrent()) return@launch
                            older = (loaded + older).distinctBy { it.key }.filter { candidate -> entries.none { it.key == candidate.key } }
                            searchTarget = target
                            jumpTarget = target
                            chatSearch.close()
                        } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
                    }
                }) return@Column
            LazyColumn(
                state = listState,
                reverseLayout = true,
                modifier = Modifier.weight(1f).fillMaxWidth().padding(horizontal = 8.dp).swipeToRevealTimes(reveal),
                contentPadding = PaddingValues(vertical = 8.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                items(timeline, key = { it.key }) { entry ->
                    entry.broadcast?.let { broadcast ->
                        Box(searchHighlightModifier(entry.key == searchTarget)) {
                            BlastSendBubble(broadcast, reveal, onRetry = { retry = broadcast },
                                onDiscard = { discard = broadcast.id to it }, onOpenSource = onOpenSource,
                                onAttention = { route, recheck ->
                                    scope.launch {
                                        try {
                                            api.leaveBlastRouteAttention(blastId, broadcast.id, route.id, recheck)
                                            error = null
                                            refresh.trySend(Unit)
                                        } catch (e: Exception) {
                                            e.rethrowCancellation()
                                            error = e.message
                                        }
                                    }
                                })
                        }
                    }
                    entry.item?.let { item ->
                        BlastIncomingBubble(
                            api, entry, item, reveal,
                            senderAvatar = item.senderIdentityId?.let(senderAvatars::get),
                            highlighted = item.id == firstItemId || entry.key == searchTarget, onOpenSource = onOpenSource,
                            onReport = { emailReport = item.reportTarget() },
                            onQuote = {
                                val target = entry.quotedBroadcastId?.let { id -> timeline.indexOfFirst { it.broadcast?.id == id } } ?: -1
                                if (target >= 0) scope.launch { listState.animateScrollToItem(target) }
                            },
                        )
                    }
                }
                val oldest = timeline.lastOrNull()
                if (oldest != null && hasOlder && (entries.size >= BlastPageSize || older.isNotEmpty())) {
                    item(key = "older") {
                        TextButton(
                            enabled = !loadingOlder,
                            onClick = {
                                loadingOlder = true
                                scope.launch {
                                    try {
                                        val page = api.blastTimeline(blastId, beforeTs = oldest.ts, limit = BlastPageSize)
                                        older = (older + page).distinctBy { it.key }
                                        hasOlder = page.size >= BlastPageSize
                                    } catch (e: Exception) {
                                        e.rethrowCancellation()
                                        error = e.message
                                    } finally {
                                        loadingOlder = false
                                    }
                                }
                            },
                        ) { Text(if (loadingOlder) "Loading…" else "Older messages") }
                    }
                }
                if (timeline.isEmpty() && group != null && error == null) {
                    item { Text("No messages yet.", modifier = Modifier.padding(12.dp), color = MaterialTheme.colorScheme.onSurfaceVariant) }
                }
            }
            if (group != null) {
                BlastComposer(
                    draft, { draft = it }, availableTokens, example,
                    previewing, onPreview = ::preview,
                )
            }
        }
    }

    review?.let { shown ->
        BlastReviewDialog(
            api, shown, confirming, reviewError,
            onBack = { if (!confirming) review = null },
            onSend = {
                if (!confirming && blastReviewCanSend(shown)) {
                    confirming = true
                    scope.launch {
                        try {
                            val sent = api.sendReviewedBlast(blastId, shown.reviewId)
                            entries = entries.filter { it.broadcast?.id != sent.id } + BlastEntry("send", sent.createdTs, broadcast = sent)
                            review = null
                            draft = TextFieldValue()
                            refresh.trySend(Unit)
                            listState.scrollToItem(0)
                        } catch (e: Exception) {
                            e.rethrowCancellation()
                            reviewError = e.message
                        } finally {
                            confirming = false
                        }
                    }
                }
            },
        )
    }

    emailReport?.let { target ->
        EmailReportDialog(api, target, onDismiss = { emailReport = null }, onApplied = { refresh.trySend(Unit) }, showSubject = true)
    }
    discard?.let { (broadcastId, route) ->
        DiscardFailedSendDialog(
            networkLabel(route.network), busy = discarding, onDismiss = { discard = null },
            onDiscard = {
                if (!discarding) {
                    discarding = true
                    scope.launch {
                        try {
                            api.discardBlastFailure(blastId, broadcastId, route.id)
                            error = null
                            refresh.trySend(Unit)
                        } catch (e: Exception) {
                            e.rethrowCancellation()
                            error = e.message ?: "Couldn’t discard the message."
                        } finally {
                            discard = null
                            discarding = false
                        }
                    }
                }
            },
        )
    }
    retry?.let { broadcast ->
        AlertDialog(
            onDismissRequest = { if (!retrying) retry = null },
            title = { Text("Retry failed messages?") },
            text = { Text("Retry the confirmed failures using their reviewed chats and messages.") },
            confirmButton = { TextButton(onClick = { retryFailures(broadcast) }, enabled = !retrying) { Text("Retry") } },
            dismissButton = { TextButton(onClick = { retry = null }, enabled = !retrying) { Text("Back") } },
        )
    }
}

@Composable
internal fun BlastAvatar(group: BlastGroup?, api: Api, size: Int = 40) {
    val members = group?.avatarMembers.orEmpty()
    if (members.isNotEmpty()) {
        MemberAvatarCollage(group?.name.orEmpty(), members, api, size)
        return
    }
    Box(
        Modifier.size(size.dp).clip(CircleShape).background(MaterialTheme.colorScheme.secondaryContainer),
        contentAlignment = Alignment.Center,
    ) {
        Icon(Glyphs.Group, contentDescription = null, tint = MaterialTheme.colorScheme.onSecondaryContainer, modifier = Modifier.size((size / 2 + 2).dp))
    }
}

@Composable
internal fun BlastHubRow(group: BlastGroup, api: Api, enabled: Boolean = true, onOpen: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().clickable(enabled = enabled, onClick = onOpen).padding(horizontal = 12.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        BlastAvatar(group, api)
        Spacer(Modifier.width(12.dp))
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(group.name, fontWeight = if (group.unseen > 0) FontWeight.Bold else FontWeight.Medium,
                    maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                if (group.lastTs > 0) FriendlyTime(group.lastTs, style = MaterialTheme.typography.labelSmall)
            }
            Row(verticalAlignment = Alignment.CenterVertically) {
                Icon(Glyphs.Megaphone, contentDescription = "Blast", tint = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.size(15.dp))
                Spacer(Modifier.width(6.dp))
                val detail = group.preview.ifBlank { if (group.memberCount > 0) "${group.memberCount} recipients" else "Blast" }
                Text(detail, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                if (group.unseen > 0) {
                    Text(group.unseen.toString(), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onPrimary,
                        modifier = Modifier.clip(CircleShape).background(MaterialTheme.colorScheme.primary).padding(horizontal = 7.dp, vertical = 2.dp))
                }
            }
        }
    }
}

@Composable
private fun BlastIncomingBubble(
    api: Api,
    entry: BlastEntry,
    item: Item,
    reveal: TimeReveal,
    senderAvatar: SenderAvatar?,
    highlighted: Boolean,
    onOpenSource: (Long, String, BlastReply?) -> Unit,
    onQuote: () -> Unit,
    onReport: () -> Unit,
) {
    val source = entry.conversation
    val network = groupSenderNetwork(item, source?.network)
    val account = accountLabel(LocalAccounts.current, item.accountId)
    val quote = item.blastReply()
    val interaction = MessageActions(
        features = ChatFeatures.Unknown,
        onReply = {}, onEdit = {}, onReact = { _, _ -> }, onDelete = {},
        onQuoteTap = { onQuote() }, onSender = null,
    )
    Column(
        if (highlighted) Modifier.clip(RoundedCornerShape(16.dp)).background(MaterialTheme.colorScheme.tertiaryContainer.copy(alpha = 0.5f))
        else Modifier,
    ) {
        Row(Modifier.fillMaxWidth().padding(horizontal = 10.dp, vertical = 2.dp), verticalAlignment = Alignment.CenterVertically) {
            Text(
                source?.title ?: "Source unavailable",
                style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 1, overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            if (source != null) TextButton(onClick = { onOpenSource(source.id, source.title, quote) }) { Text("Reply directly") }
        }
        if (item.kind == "email") {
            val email = remember(item.id, item.payload) { item.emailPayload() } ?: EmailPayload()
            val display = rememberEmailDisplay(api, item)
            RevealRow(reveal, item.ts) {
                EmailSenderRow(api, item, email, display, onOpenContact = { AppNavigation.request(NavRequest.Profile(it)) }) {
                    MessageWithStatus(item, network, account) {
                        Column(Modifier.clip(RoundedCornerShape(16.dp)).background(MaterialTheme.colorScheme.surfaceVariant).padding(10.dp)) {
                            EmailMetadataHeader(api, item, email, display, subject = email.subject.trim(), onReport = onReport)
                            val text = email.text.ifBlank { item.summary }
                            LinkText(remember(text) { linkify(text) }, itemId = item.id)
                        }
                    }
                }
            }
        } else {
            MessageRow(api, item, isGroup = true, reveal, interaction, network = network, account = account,
                senderAvatar = senderAvatar)
        }
    }
}

@Composable
private fun BlastSendBubble(
    broadcast: Broadcast,
    reveal: TimeReveal,
    onRetry: () -> Unit,
    onDiscard: (BroadcastRecipient) -> Unit,
    onOpenSource: (Long, String, BlastReply?) -> Unit,
    onAttention: (BroadcastRecipient, Boolean) -> Unit = { _, _ -> },
) {
    var expanded by rememberSaveable(broadcast.id) { mutableStateOf(false) }
    RevealRow(reveal, broadcast.createdTs) {
        Column(Modifier.fillMaxWidth(), horizontalAlignment = Alignment.End) {
            Column(Modifier.fillMaxWidth(0.92f), horizontalAlignment = Alignment.End) {
                Text(
                    broadcast.bodyTemplate,
                    modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(16.dp))
                        .background(MaterialTheme.colorScheme.primaryContainer).padding(horizontal = 10.dp, vertical = 6.dp),
                )
                val status = blastSendStatus(broadcast)
                val tone = when {
                    broadcast.failed > 0 || broadcast.attention > 0 -> DeliveryTone.Error
                    blastSending(broadcast) || broadcast.recipients.any { it.status == "uncertain" } -> DeliveryTone.Active
                    else -> DeliveryTone.Quiet
                }
                Row(
                    Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 2.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End), verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(status, style = MaterialTheme.typography.labelSmall, modifier = Modifier.weight(1f, fill = false),
                        color = tone.color(), fontWeight = tone.weight)
                    if (broadcast.recipients.isNotEmpty()) {
                        Text(
                            if (expanded) "Hide details" else "Details",
                            style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.primary,
                            modifier = Modifier.clickable(role = Role.Button) { expanded = !expanded }.padding(vertical = 4.dp),
                        )
                    }
                }
                if (expanded) {
                    Column(Modifier.fillMaxWidth().padding(horizontal = 10.dp)) {
                        for (route in broadcast.recipients) {
                            HorizontalDivider()
                            Text(route.name, style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 4.dp))
                            val label = blastRouteLabel(route)
                            Text(blastRouteStatus(route), style = MaterialTheme.typography.labelMedium,
                                color = label.tone.color(), fontWeight = label.tone.weight)
                            if (route.text.isNotEmpty() && route.text != broadcast.bodyTemplate) Text(route.text)
                            if (route.status == "uncertain" && route.conversationId > 0L) {
                                TextButton(onClick = { onOpenSource(route.conversationId, route.name, null) }) { Text("Check source chat") }
                            }
                            if (route.status == "failed") TextButton(onClick = { onDiscard(route) }) { Text("Discard") }
                            if (route.status == "attention") Row {
                                TextButton(onClick = { onAttention(route, true) }) { Text("Retry") }
                                TextButton(onClick = { onAttention(route, false) }) { Text("Cancel") }
                            }
                        }
                        if (broadcast.recipients.any { it.status == "failed" }) {
                            TextButton(onClick = onRetry) { Text("Retry failed") }
                        }
                    }
                }
            }
        }
    }
}

private fun blastRouteLabel(route: BroadcastRecipient): DeliveryLabel = when (route.status) {
    "sent" -> when {
        route.network in EmailNetworks -> DeliveryLabel.Sent
        route.itemStatus == "read" -> DeliveryLabel.Seen
        route.itemStatus == "delivered" -> DeliveryLabel.Delivered
        else -> DeliveryLabel.Sent
    }
    "accepted", "sending" -> DeliveryLabel.Sending
    "failed" -> DeliveryLabel.Failed
    "uncertain" -> DeliveryLabel.CheckSource
    "cancelled" -> DeliveryLabel.Stopped
    "attention" -> DeliveryLabel.NeedsAttention
    else -> DeliveryLabel.Waiting
}

internal fun blastRouteStatus(route: BroadcastRecipient): String {
    val status = blastRouteLabel(route)
    val reminder = route.error.ifBlank { route.itemError }.takeIf { status.tone != DeliveryTone.Quiet }.orEmpty()
    return deliveryLabelWithReason(status, reminder)
}

private fun blastSending(broadcast: Broadcast): Boolean =
    broadcast.queued > 0 || broadcast.recipients.any { it.status in setOf("queued", "waiting", "sending", "accepted") }

internal fun blastSendStatus(broadcast: Broadcast): String = buildString {
    if (blastSending(broadcast)) append("Sending · ")
    append("${broadcast.sent} of ${broadcast.total} sent")
    if (broadcast.failed > 0) append(" · ${broadcast.failed} failed")
    val uncertain = broadcast.recipients.count { it.status == "uncertain" }
    if (uncertain > 0) append(" · ${uncertain} to check")
    if (broadcast.cancelled > 0) append(" · ${broadcast.cancelled} stopped")
    if (broadcast.attention > 0) append(" · ${broadcast.attention} need attention")
}
