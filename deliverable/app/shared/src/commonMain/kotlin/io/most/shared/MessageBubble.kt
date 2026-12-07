package io.most.shared

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.Spring
import androidx.compose.animation.core.spring
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.CoroutineScope
import androidx.compose.foundation.gestures.scrollBy
import androidx.compose.foundation.lazy.LazyListState
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull
import kotlin.math.roundToInt
import kotlin.time.Clock
import kotlin.time.ExperimentalTime
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.LayoutDirection

// Message bubbles and message actions of the channel view (views.md "Message bubbles", "Message
// actions", "Typing and read receipts").

/**
 * How far the message list is swiped left to reveal timestamps (views.md "Message
 * bubbles"); it follows the finger and springs back on release, or snaps back with reduced motion.
 */
class TimeReveal(private val scope: CoroutineScope) {
    val offset = Animatable(0f)

    /** Set from the system's reduced-motion setting. */
    var reducedMotion = false

    fun drag(dx: Float, maxPx: Float) {
        scope.launch { offset.snapTo(revealOffset(offset.value, dx, maxPx)) }
    }

    fun release() {
        scope.launch {
            if (reducedMotion) offset.snapTo(0f)
            else offset.animateTo(0f, spring(dampingRatio = Spring.DampingRatioMediumBouncy))
        }
    }
}

val TimeRevealWidth = 84.dp

@Composable
fun rememberTimeReveal(): TimeReveal {
    val scope = rememberCoroutineScope()
    val reveal = remember { TimeReveal(scope) }
    reveal.reducedMotion = rememberReducedMotion()
    return reveal
}

/** Swiping left on the list reveals timestamps (views.md); a horizontal drag only, so vertical scrolling keeps working. */
@Composable
fun Modifier.swipeToRevealTimes(reveal: TimeReveal): Modifier {
    val maxPx = with(LocalDensity.current) { TimeRevealWidth.toPx() }
    return pointerInput(reveal) {
        detectHorizontalDragGestures(
            onDragEnd = { reveal.release() },
            onDragCancel = { reveal.release() },
            onHorizontalDrag = { change, dx -> change.consume(); reveal.drag(dx, maxPx) },
        )
    }
}

/** What the long-press menu and chips can do with one message. */
class MessageActions(
    val features: ChatFeatures,
    val onReply: (Item) -> Unit,
    val onEdit: (Item) -> Unit,
    val onReact: (Item, String) -> Unit,
    val onDelete: (Item) -> Unit,
    val onQuoteTap: (String) -> Unit,
    val onSender: ((Long) -> Unit)?,
    /** Forwards a message to the picked conversation; null hides Forward. */
    val onForward: ((Item, Long) -> Unit)? = null,
    /** Removes a message from this device; null hides Delete for me. */
    val onDeleteForMe: ((Item) -> Unit)? = null,
    /** Marks the conversation unread from a message; null hides Mark unread. */
    val onMarkUnread: ((Item) -> Unit)? = null,
    val retry: (suspend (Item) -> Unit)? = null,
)

/** One chat message, with its source and receipt positioned around the bubble itself. */
@Composable
internal fun MessageRow(
    api: Api, item: Item, isGroup: Boolean, reveal: TimeReveal, actions: MessageActions,
    /** The album this message starts (views.md "Albums"): drawn as a stack, with all its reactions. */
    album: Album? = null,
    network: String? = null,
    account: String? = null,
    onSelectSource: (() -> Unit)? = null,
    senderAvatar: SenderAvatar? = null,
    directName: String = "",
    directAvatar: String = "",
    canRevealDeleted: Boolean = false,
    run: MessageRunPosition = MessageRunPosition.Single,
    deliveryItem: Item? = null,
    readers: List<GroupReadPosition> = emptyList(),
) {
    val mine = item.fromMe
    val source = groupSenderNetwork(item, network)
    // A nickname set in this chat names the member here (chat-networks.md "Chat customizations").
    val name = actions.features.nicknameOf(item.senderIdentityId) ?: item.perMessageName()
        ?: item.senderName.ifBlank { senderAvatar?.name.orEmpty().ifBlank { directName } }.ifBlank { "Unknown sender" }
    val onSender = actions.onSender
    val sender = item.senderIdentityId
    val openProfile = if (sender != null && senderAvatar?.personId?.let { it > 0 } == true && onSender != null) {
        { onSender(sender) }
    } else null
    // An album shows the reactions of all its items; toggling one acts on its first item.
    val shown = if (album == null) item else item.copy(reactions = album.items.flatMap { it.reactions }.groupBy { it.key }
        .map { (key, rs) -> Reaction(key, rs.sumOf { it.count }, rs.any { it.fromMe }, rs.firstOrNull { it.fromMe }?.myEventId.orEmpty(),
            rs.firstOrNull { it.shortcode.isNotBlank() }?.shortcode.orEmpty()) })
    val hasSourceBadge = if (mine) run.startsRun else run.endsRun
    val ownFailure = item.requiresOwnDeliveryStatus()
    val retry = actions.retry
    val profileId = LocalProfiles.current?.scopeId ?: EverythingProfileId
    RevealRow(reveal, item.ts) {
        Column(Modifier.fillMaxWidth(), horizontalAlignment = if (mine) Alignment.End else Alignment.Start) {
            if (!mine && isGroup && run.startsRun && item.kind == "message") {
                val click = if (openProfile != null) Modifier.clickable(onClickLabel = "Open sender profile", onClick = openProfile) else Modifier
                Text(name, style = MaterialTheme.typography.labelMedium, fontWeight = FontWeight.SemiBold,
                    color = MaterialTheme.colorScheme.primary, maxLines = 1, overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.padding(start = 48.dp, top = 4.dp, bottom = 2.dp).then(click))
            }
            MessageWithStatus(
                item, source.takeIf { mine && hasSourceBadge }.orEmpty(), account, onSelectSource,
                reactions = { if (shown.reactions.isNotEmpty() && !item.redacted) ReactionChips(api, shown, actions) },
                reactionOverlap = 8.dp,
                showDelivery = ownFailure || deliveryItem != null && messageDeliveryLabel(deliveryItem) != DeliveryLabel.Seen,
                deliveryItem = if (ownFailure) item else deliveryItem ?: item,
                sourceAtTop = mine,
                readReceipts = { SeenAvatarRow(api, readers) },
                senderAvatar = {
                    if (!mine) Box(Modifier.width(40.dp)) {
                        if (run.endsRun) {
                            val avatar = item.perMessageAvatar() ?: senderAvatar?.avatar.orEmpty().ifBlank { directAvatar }
                            SenderBadgeAvatar(api, name, avatar, source, account, openProfile, onSelectSource)
                        }
                    }
                },
            ) {
                if (shown.isHistoricalLocalSendVerification()) HistoricalLocalSendVerification()
                else MessageBubble(api, shown, actions, album, canRevealDeleted)
            }
            if (ownFailure && item.canRetrySend && item.chatSendProfileId == profileId && retry != null) {
                RetryChatSendButton(item, retry)
            }
        }
    }
}

@Composable
internal fun NativeSendRetry(api: Api, item: Item) {
    val profileId = LocalProfiles.current?.scopeId ?: EverythingProfileId
    if (item.fromMe && item.sendStatus == "failed" && item.canRetrySend && item.chatSendProfileId == profileId) {
        RetryChatSendButton(item) { api.retryChatSend(it, profileId) }
    }
}

@Composable
private fun RetryChatSendButton(item: Item, retry: suspend (Item) -> Unit) {
    val scope = rememberCoroutineScope()
    var busy by remember(item.id) { mutableStateOf(false) }
    var error by remember(item.id) { mutableStateOf<String?>(null) }
    TextButton(enabled = !busy, onClick = {
        if (!busy) {
            busy = true
            scope.launch {
                try {
                    error = runAction { retry(item) }
                } finally {
                    busy = false
                }
            }
        }
    }) { Text("Retry") }
    error?.let { Text(it, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.error) }
}

@Composable
private fun SenderBadgeAvatar(
    api: Api, name: String, avatar: String, network: String, account: String?,
    onOpenProfile: (() -> Unit)?, onSelectSource: (() -> Unit)?,
) {
    Box(Modifier.size(32.dp)) {
        val click = if (onOpenProfile != null) Modifier.clickable(onClickLabel = "Open sender profile", onClick = onOpenProfile) else Modifier
        Box(click) { Avatar(name, "", avatar, api, size = 32) }
        Box(Modifier.align(Alignment.BottomEnd).offset(x = 3.dp, y = 1.dp)) {
            MessageSourceIcon(network, account, onSelectSource, badge = true)
        }
    }
}

@Composable
internal fun DiscardFailedSendDialog(network: String, busy: Boolean, onDismiss: () -> Unit, onDiscard: () -> Unit) {
    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        title = { Text("Discard failed $network message?") },
        text = { Text("Remove this failed destination from the send and its local chat.") },
        confirmButton = { TextButton(enabled = !busy, onClick = onDiscard) { Text("Discard") } },
        dismissButton = { TextButton(enabled = !busy, onClick = onDismiss) { Text("Cancel") } },
    )
}

internal fun messageBubbleHasBody(hasMedia: Boolean, caption: String, hasCardLink: Boolean, showDeleted: Boolean): Boolean =
    !hasMedia || caption.isNotBlank() || hasCardLink || showDeleted

internal fun regularTextBubbleMinWidth(item: Item): Dp {
    if (item.kind != "message" || item.redacted || item.isPicture() || item.isCard() || item.systemLine() != null) return 0.dp
    return when (item.msgType()) {
        "", "m.text", "m.emote", "m.notice" -> 80.dp
        else -> 0.dp
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun MessageBubble(api: Api, item: Item, actions: MessageActions, album: Album?, canRevealDeleted: Boolean) {
    item.kdePairRequest()?.let { request ->
        KdePairRequestCard(api, item, request)
        return
    }
    val mine = item.fromMe
    var menu by remember { mutableStateOf(false) }
    var confirmDelete by remember { mutableStateOf(false) }
    var confirmDeleteForMe by remember { mutableStateOf(false) }
    var forwarding by remember { mutableStateOf(false) }
    var info by remember { mutableStateOf(false) }
    var raw by remember { mutableStateOf(false) }
    var reactionPicker by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val save = rememberGallerySaver()
    var savingAlbum by remember(item.id) { mutableStateOf(false) }
    var galleryResult by remember(item.id) { mutableStateOf<String?>(null) }
    val hasMedia = album != null || (item.isPicture() || item.isVideo()) && item.blobRef.isNotBlank() && !item.redacted
    val photoHandlesPress = album != null || hasMedia && item.isPicture()
    val showMenu = { menu = true }
    val contextPress = Modifier.messageContextClick(showMenu)
    val messagePress = contextPress.combinedClickable(onClick = {}, onLongClickLabel = "Message actions", onLongClick = showMenu)
    val captionItem = album?.captionItem ?: item
    val cardUrl = actions.features.openUrl.takeIf { item.isCard() && !item.redacted && it.isNotBlank() }
    val showDeleted = canRevealDeleted && item.redacted && item.hasDeletedContent && IncognitoState.privacy.keepDeletedMessages
    val shape = RoundedCornerShape(16.dp)
    val ownTheme = if (mine) themedOwnBubble(actions.features.networkTheme()) else null
    // Only emoji: large, with no bubble behind them (views.md "Jumbo emoji").
    val jumbo = remember(item.id, item.summary, item.payload, item.reply, hasMedia, cardUrl) {
        if (album == null && !hasMedia && cardUrl == null) item.jumboParts() else null
    }
    Box {
        // Own bubbles take the chat's network theme, with readable text (chat-networks.md "Chat customizations").
        CompositionLocalProvider(LocalContentColor provides (ownTheme?.second ?: LocalContentColor.current)) {
            Column(
                if (jumbo != null) Modifier.sizeIn(maxWidth = 300.dp).then(messagePress)
                else (if (hasMedia) Modifier.width(260.dp)
                    else Modifier.sizeIn(minWidth = regularTextBubbleMinWidth(item), maxWidth = 300.dp)).clip(shape)
                    .background(ownTheme?.first ?: if (mine) MaterialTheme.colorScheme.primaryContainer else MaterialTheme.colorScheme.surfaceVariant)
                    .then(if (item.mentionsMe && !mine && !item.redacted) mentionBar(MaterialTheme.colorScheme.primary) else Modifier)
                    .then(if (photoHandlesPress) contextPress else messagePress),
            ) {
                if (jumbo != null) JumboEmojiRow(api, jumbo) else {
                item.reply?.takeIf { !item.redacted }?.let { ReplyQuote(it, mine) { actions.onQuoteTap(it.nativeId) } }
                if (album != null) AlbumStack(api, album, onLongClick = showMenu)
                else if (hasMedia) BubbleMedia(api, item, onLongClick = showMenu.takeIf { photoHandlesPress })
                if (item.geoPoint() != null && !item.redacted) item.live?.let { LiveLocationBubble(api, item, it) } ?: LocationPreview(item)
                if (item.isEventFile()) EventFileCard(api, item)
                if (isVoiceNote(item) && !item.redacted && item.blobRef.isNotBlank()) VoiceNotePlayer(api, item)
                // An arrival's file stays in its folder, so it keeps the plain file chip (nearby-share.md).
                if (item.hasFileChip()) { if (item.isArrival()) FileChip(api, item) else DocumentCard(api, item) }
                if (item.isArrival() && !item.redacted) ArrivalActions(item)
                val poll = item.poll?.takeIf { !item.redacted && album == null }
                if (poll != null) PollCard(poll)
                else if (messageBubbleHasBody(hasMedia, captionItem.caption(), cardUrl != null, showDeleted)) {
                    val footerPress = if (photoHandlesPress) Modifier.fillMaxWidth().combinedClickable(onClick = {},
                        onLongClickLabel = "Message actions", onLongClick = showMenu) else Modifier
                    Column(footerPress.padding(horizontal = 10.dp, vertical = 6.dp)) {
                        BubbleText(captionItem, hasMedia || item.hasFileChip() || item.isEventFile() || item.geoPoint() != null, api)
                        if (showDeleted) DeletedMessageAction(api, item)
                        if (!item.redacted && !hasMedia) LinkPreviewCard(api, item, actions.features)
                        if (cardUrl != null) CardLink(item, cardUrl)
                    }
                }
                }
                val galleryStatus = if (savingAlbum) "Saving to gallery…" else galleryResult
                galleryStatus?.let {
                    Text(it, style = MaterialTheme.typography.labelMedium,
                        modifier = Modifier.padding(8.dp).semantics { liveRegion = LiveRegionMode.Polite })
                }
            }
        }
        MessageMenu(item, menu, actions, speechItem = captionItem, onDismiss = { menu = false }, onDelete = { menu = false; confirmDelete = true },
            extra = { close ->
                if (album != null) DropdownMenuItem(
                    text = { Text("Save all to gallery") },
                    leadingIcon = menuIcon(MenuGlyphs.Download),
                    enabled = !savingAlbum,
                    onClick = {
                        close()
                        savingAlbum = true
                        galleryResult = null
                        scope.launch {
                            try {
                                galleryResult = saveGalleryBatch(
                                    album.items.map { it.toViewerMedia() },
                                    resolve = { api.mediaPath("mxc://most.local/$it") },
                                    save = save,
                                )
                            } finally {
                                savingAlbum = false
                            }
                        }
                    },
                )
                LanguageMenuItems(api, item, close)
            },
            onForward = { menu = false; forwarding = true }, onDeleteForMe = { menu = false; confirmDeleteForMe = true },
            onInfo = { menu = false; info = true }, onRaw = { menu = false; raw = true }, onMoreReactions = { menu = false; reactionPicker = true })
    }
    if (confirmDelete) {
        AlertDialog(
            onDismissRequest = { confirmDelete = false },
            title = { Text("Delete for everyone?") },
            text = { Text("The message is deleted on ${networkLabel(networkOfAccount(item.accountId))} for everyone in the chat.") },
            confirmButton = { TextButton(onClick = { confirmDelete = false; actions.onDelete(item) }) { Text("Delete") } },
            dismissButton = { TextButton(onClick = { confirmDelete = false }) { Text("Cancel") } },
        )
    }
    if (confirmDeleteForMe) {
        val discard = item.fromMe && item.sendStatus == "failed"
        AlertDialog(
            onDismissRequest = { confirmDeleteForMe = false },
            title = { Text(if (discard) "Discard failed message?" else "Delete for me?") },
            text = { Text(if (discard) "Remove the failed message from this device."
                else "The message is removed from this device only. Others in the chat still see it.") },
            confirmButton = {
                TextButton(onClick = { confirmDeleteForMe = false; actions.onDeleteForMe?.invoke(item) }) {
                    Text(if (discard) "Discard" else "Delete")
                }
            },
            dismissButton = { TextButton(onClick = { confirmDeleteForMe = false }) { Text("Cancel") } },
        )
    }
    if (forwarding) {
        ForwardDialog(api, onPick = { t -> forwarding = false; actions.onForward?.invoke(item, t.conversationId) }, onDismiss = { forwarding = false })
    }
    if (info) MessageInfoDialog(item, onDismiss = { info = false }, extra = {
        LanguageInfoLines(api, item)
        // A mux assistant reply's account, model and usage (mux-ai.md "Choosing a model").
        MuxAIInfoLines(item)
    })
    if (raw) RawDataDialog(item) { raw = false }
    if (reactionPicker) {
        EmojiPickerDialog(api = api, allowed = actions.features.allowedReactions, keepOpen = false,
            onPick = { actions.onReact(item, it) }, onDismiss = { reactionPicker = false })
    }
}

private fun networkOfAccount(accountId: String): String = accountId.substringBefore(':')

/**
 * The text of a bubble. Kept as its own function so text transformations (translation) can wrap or
 * replace it without touching the bubble's layout.
 */
@Composable
fun BubbleText(item: Item, hasMedia: Boolean = false, api: Api? = null) {
    when {
        item.redacted -> Text("Message deleted", fontStyle = FontStyle.Italic, color = MaterialTheme.colorScheme.onSurfaceVariant)
        hasMedia -> item.caption().takeIf { it.isNotBlank() }?.let { LinkText(remember(it) { linkify(it) }, itemId = item.id) }
        item.summary.isNotBlank() -> if (api != null) MessageText(api, item, ownMenu = false) else Text(item.summary)
        else -> Text("Unsupported message (${item.msgType().ifBlank { item.eventType.ifBlank { item.kind } }})", fontStyle = FontStyle.Italic,
            color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

@Composable
private fun ReplyQuote(reply: ReplyPreview, mine: Boolean, onTap: () -> Unit) {
    val bar = MaterialTheme.colorScheme.primary
    Row(
        Modifier.padding(start = 6.dp, end = 6.dp, top = 6.dp).fillMaxWidth().clip(RoundedCornerShape(10.dp))
            .background(MaterialTheme.colorScheme.surface.copy(alpha = if (mine) 0.45f else 0.6f))
            .clickable(enabled = reply.found, onClick = onTap),
    ) {
        Box(Modifier.width(3.dp).height(40.dp).background(bar))
        Column(Modifier.padding(horizontal = 8.dp, vertical = 4.dp)) {
            if (reply.found) {
                Text(if (reply.fromMe) "You" else reply.senderName.ifBlank { "Them" }, style = MaterialTheme.typography.labelMedium,
                    fontWeight = FontWeight.SemiBold, color = bar, maxLines = 1)
                Text(if (reply.redacted) "Message deleted" else reply.summary.ifBlank { "Message" },
                    style = MaterialTheme.typography.bodySmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
                    fontStyle = if (reply.redacted) FontStyle.Italic else FontStyle.Normal)
            } else {
                Text("Original message not loaded", style = MaterialTheme.typography.bodySmall, fontStyle = FontStyle.Italic,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
    }
}

/** Reaction chips overlapping the bubble's bottom edge; tapping one toggles that reaction. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ReactionChips(api: Api, item: Item, actions: MessageActions) {
    FlowRow(Modifier.padding(horizontal = 10.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
        for (r in item.reactions) {
            val own = r.fromMe
            Row(
                Modifier.padding(end = 4.dp).clip(RoundedCornerShape(14.dp))
                    .background(if (own) MaterialTheme.colorScheme.secondaryContainer else MaterialTheme.colorScheme.surface)
                    .border(1.dp, if (own) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.outlineVariant, RoundedCornerShape(14.dp))
                    .clickable(enabled = actions.features.react) { actions.onReact(item, r.key) }
                    .padding(horizontal = 7.dp, vertical = 2.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                ReactionGlyph(api, r.key, r.shortcode)
                if (r.count > 1) Text(" ${r.count}", fontSize = 13.sp, fontWeight = FontWeight.Medium)
            }
        }
    }
}

/** The long-press menu: quick reactions, then the actions the network supports (views.md). */
@Composable
private fun MessageMenu(
    item: Item, expanded: Boolean, actions: MessageActions, speechItem: Item, onDismiss: () -> Unit, onDelete: () -> Unit,
    /** More entries, such as transcription and translation (views.md "Voice notes and translation"). */
    extra: @Composable (close: () -> Unit) -> Unit = {},
    onForward: () -> Unit = {},
    onDeleteForMe: () -> Unit = {},
    onInfo: () -> Unit = {},
    onRaw: () -> Unit = {},
    onMoreReactions: () -> Unit = {},
) {
    val f = actions.features
    val clipboard = LocalClipboardManager.current
    val now = nowMillis()
    val sent = item.sendStatus != "pending" && item.sendStatus != "failed" && item.kind == "message"
    DropdownMenu(expanded = expanded, onDismissRequest = onDismiss) {
        if (f.react && sent && !item.redacted) {
            val offered = quickReactionsFor(f)
            Row(Modifier.padding(horizontal = 8.dp, vertical = 4.dp)) {
                for (key in offered) {
                    val own = item.reactions.any { it.key == key && it.fromMe }
                    Text(key, fontSize = 24.sp, modifier = Modifier.clip(RoundedCornerShape(18.dp))
                        .background(if (own) MaterialTheme.colorScheme.secondaryContainer else MaterialTheme.colorScheme.surface)
                        .clickable { onDismiss(); actions.onReact(item, key) }.padding(6.dp))
                }
                Text("+", fontSize = 22.sp, modifier = Modifier.clip(RoundedCornerShape(18.dp))
                    .clickable { onDismiss(); onMoreReactions() }.padding(horizontal = 10.dp, vertical = 6.dp))
            }
            HorizontalDivider()
        }
        if (f.reply && sent && !item.redacted) DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Reply), text = { Text("Reply") }, onClick = { onDismiss(); actions.onReply(item) })
        editOption(item, f, now)?.let { edit ->
            if (edit.enabled) {
                DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Edit), text = { Text("Edit") }, onClick = { onDismiss(); actions.onEdit(item) })
            } else {
                // Greyed out with the network's reason (views.md "Message actions").
                DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Edit), enabled = false, onClick = {}, text = {
                    Column {
                        Text("Edit")
                        Text(edit.reason, style = MaterialTheme.typography.bodySmall)
                    }
                })
            }
        }
        if (!item.redacted && item.summary.isNotBlank()) {
            DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Copy), text = { Text("Copy") }, onClick = { onDismiss(); clipboard.setText(AnnotatedString(item.caption().ifBlank { item.summary })) })
        }
        SpeakMessageMenuItem(remember(speechItem) { messageSpeech(speechItem) }, onDismiss)
        if (item.fromMe && f.delete && sent && !item.redacted && withinAge(item.ts, f.deleteMaxAgeMs, now)) {
            DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Delete), colors = destructiveMenuColors(), text = { Text("Delete for everyone", color = MaterialTheme.colorScheme.error) }, onClick = onDelete)
        }
        if (actions.onForward != null && sent && !item.redacted) {
            DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Forward), text = { Text("Forward…") }, onClick = onForward)
        }
        extra(onDismiss)
        if (actions.onDeleteForMe != null && item.kind == "message" && item.sendStatus !in setOf("pending", "retrying")) {
            DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Delete), colors = destructiveMenuColors(),
                text = { Text(if (item.fromMe && item.sendStatus == "failed") "Discard" else "Delete for me") }, onClick = onDeleteForMe)
        }
        if (actions.onMarkUnread != null && item.sendStatus != "pending") {
            DropdownMenuItem(leadingIcon = menuIcon(Glyphs.MarkUnread), text = { Text("Mark unread" + if (actions.features.networkMarkUnread) "" else " (this device)") },
                onClick = { onDismiss(); actions.onMarkUnread.invoke(item) })
        }
        DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Info), text = { Text("Info") }, onClick = onInfo)
        DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Code), text = { Text("View raw data") }, onClick = onRaw)
        if (!sent && item.sendStatus == "failed") {
            DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Warning), text = { Text("Not sent: ${item.sendError.ifBlank { "unknown error" }}") }, onClick = onDismiss, enabled = false)
        }
    }
}

/** The line where unread messages start when the chat opened (views.md). */
@Composable
fun UnreadDivider(count: Int) {
    Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
        HorizontalDivider(Modifier.weight(1f), color = MaterialTheme.colorScheme.primary)
        Text(if (count > 1) "$count unread" else "New messages", style = MaterialTheme.typography.labelMedium,
            color = MaterialTheme.colorScheme.primary, modifier = Modifier.padding(horizontal = 8.dp))
        HorizontalDivider(Modifier.weight(1f), color = MaterialTheme.colorScheme.primary)
    }
}

/** A network system line: small centred muted text, without a bubble, sender or actions (views.md). */
@Composable
fun SystemLine(text: String) {
    Text(text, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
        textAlign = androidx.compose.ui.text.style.TextAlign.Center,
        modifier = Modifier.fillMaxWidth().padding(horizontal = 24.dp, vertical = 6.dp))
}

/** "Replying to Nadja" or "Editing" above the composer, with a close button. */
@Composable
fun ComposeContextBar(title: String, text: String, onClose: () -> Unit) {
    Row(Modifier.fillMaxWidth().padding(horizontal = 10.dp, vertical = 4.dp).clip(RoundedCornerShape(10.dp))
        .background(MaterialTheme.colorScheme.surfaceVariant), verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.width(3.dp).height(40.dp).background(MaterialTheme.colorScheme.primary))
        Column(Modifier.weight(1f).padding(horizontal = 8.dp, vertical = 4.dp)) {
            Text(title, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.primary, maxLines = 1)
            Text(text, style = MaterialTheme.typography.bodySmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        CloseIconButton(onClose, description = "Cancel")
    }
}

/**
 * Sends "typing" while the user types in the composer, at most every 4 seconds, and "stopped" 5
 * seconds after the last keystroke or when the draft empties (views.md). Nothing goes out when the
 * chat has no typing support or Incognito is on (the core also drops it then).
 */
@Composable
fun TypingSender(api: Api, conversationId: Long, draft: String, enabled: Boolean) {
    // Start from the current draft when typing becomes available again.
    if (!enabled) return
    val lastSent = remember(conversationId) { mutableLongStateOf(0L) }
    var active by remember(conversationId) { mutableStateOf(false) }
    var previousDraft by remember(conversationId) { mutableStateOf(draft) }
    LaunchedEffect(conversationId, draft) {
        val draftChanged = previousDraft != draft
        previousDraft = draft
        if (!draftChanged) return@LaunchedEffect
        if (draft.isBlank()) {
            if (active) {
                active = false
                lastSent.longValue = 0L
                try { api.typing(conversationId, false) } catch (_: Exception) {}
            }
            return@LaunchedEffect
        }
        val now = nowMillis()
        if (now - lastSent.longValue > 4_000) {
            lastSent.longValue = now
            active = true
            try { api.typing(conversationId, true) } catch (_: Exception) {}
        }
        delay(5_000)
        active = false
        lastSent.longValue = 0L
        try { api.typing(conversationId, false) } catch (_: Exception) {}
    }
}

/** Where the unread messages started when the chat opened; fixed while the chat stays open. */
data class UnreadMark(val firstUnreadId: Long, val count: Int)

/** Adds the reaction, or removes it when it is already the user's; returns an error message or null. */
suspend fun toggleReaction(api: Api, conversationId: Long, item: Item, key: String): String? = runAction {
    val mine = item.reactions.firstOrNull { it.key == key && it.fromMe && it.myEventId.isNotBlank() }
    if (mine != null) api.unreact(conversationId, mine.myEventId) else api.react(conversationId, item.nativeId, key)
}

/** Runs one message action and turns its failure into the message shown above the composer. */
suspend fun runAction(block: suspend () -> Unit): String? = try {
    block()
    null
} catch (e: Exception) {
    e.rethrowCancellation()
    e.message ?: "Failed"
}

/** A thin accent bar along the leading edge of a message that mentions the user (views.md "Bubbles"). */
private fun mentionBar(color: Color): Modifier = Modifier.drawBehind {
    val width = 3.dp.toPx()
    val x = if (layoutDirection == LayoutDirection.Rtl) size.width - width else 0f
    drawRect(color, topLeft = Offset(x, 0f), size = Size(width, size.height))
}
