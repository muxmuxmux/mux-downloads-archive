package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

@Serializable
data class EmailAddress(val name: String = "", val addr: String = "") {
    val label: String get() = name.ifBlank { addr }
}

@Serializable
data class EmailAttachment(val name: String = "", val type: String = "", val size: Long = 0)

@Serializable
data class EmailPayload(
    val messageId: String = "",
    val subject: String = "",
    val from: EmailAddress = EmailAddress(),
    val to: List<EmailAddress> = emptyList(),
    val cc: List<EmailAddress> = emptyList(),
    val text: String = "",
    val quoted: String = "",
    val hasHtml: Boolean = false,
    val remoteImages: Boolean = false,
    val attachments: List<EmailAttachment> = emptyList(),
    val calendar: Boolean = false,
    val seen: Boolean = true,
    val starred: Boolean = false,
    val viewHeights: Map<String, ViewHeight> = emptyMap(),
    val labels: List<String> = emptyList(),
    val truncated: Boolean = false,
    /** An automatic reply such as an out-of-office notice (email.md "Auto-replies and out of office"). */
    val autoReply: Boolean = false,
)

/** A rendered height the app measured earlier, in dp at a width in dp. */
@Serializable
data class ViewHeight(val w: Int = 0, val h: Int = 0, val z: Int = 0)

suspend fun Api.emailViewHeight(itemId: Long, key: String, width: Int, height: Int, zoomPercent: Int = 0) {
    client.call("email.view_height", buildJsonObject {
        put("item_id", itemId); put("key", key); put("width", width); put("height", height); put("zoom", zoomPercent)
    })
}

fun Item.emailPayload(): EmailPayload? =
    payload?.let { runCatching { MostJson.decodeFromJsonElement<EmailPayload>(it) }.getOrNull() }

@Composable
fun EmailBubble(
    api: Api,
    item: Item,
    reveal: TimeReveal,
    threadSubject: String = "",
    onLeave: () -> Unit = {},
    images: RemoteImagesScope? = null,
    onReport: () -> Unit,
    onSelectSource: (() -> Unit)? = null,
    onMarkedUnread: (UnreadAction) -> Unit = {},
    allowReply: Boolean = true,
) {
    val email = remember(item.id, item.payload) { item.emailPayload() } ?: EmailPayload(text = item.summary)
    val hasHtml = email.hasHtml && item.blobRef.isNotBlank()
    val subject = email.subject.trim()
    val headerSubject = subject.ifBlank { threadSubject.trim() }
    val replyHook = LocalEmailReply.current
    var replyDialog by remember(item.id) { mutableStateOf<EmailReplyTarget?>(null) }
    val menuOpen = remember(item.id) { mutableStateOf(false) }
    var info by remember(item.id) { mutableStateOf(false) }
    var readerOpen by remember(item.id) { mutableStateOf(false) }
    var showQuoted by rememberSaveable(item.id) { mutableStateOf(false) }
    val allowRemote = images?.loadsOnce(item.id) == true
    val approvals = images?.version ?: 0
    val preparation = if (hasHtml) key(item.id, allowRemote, approvals) {
        val result by produceState(EmailRenderCache.get("${item.id}/$allowRemote")?.let { Result.success(it) }) {
            value = try {
                Result.success(prepareEmail(api, item.id, allowRemote))
            } catch (e: Exception) {
                e.rethrowCancellation()
                Result.failure(e)
            }
        }
        result
    } else null
    val prepared = preparation?.getOrNull()
    val rendered = prepared?.response?.rendered
    val remoteOn = prepared?.response?.remoteAllowed == true
    val blocked = rendered?.remoteImages == true && !remoteOn
    if (hasHtml) {
        val senderId = prepared?.response?.remoteImageSenderId
        LaunchedEffect(images, item.id, blocked, senderId, approvals) { images?.setBlocked(item.id, blocked, senderId) }
        DisposableEffect(images, item.id) { onDispose { images?.setBlocked(item.id, false) } }
    }

    val readerReady = hasHtml && preparation != null
    val sender = email.from.displayAddress().ifBlank { item.senderName }
    val account = accountLabel(LocalAccounts.current, item.accountId)
    val display = rememberEmailDisplay(api, item)
    val network = item.accountId.substringBefore(':')
    val previewCovered = menuOpen.value || info || readerOpen || replyDialog != null
    fun openMenu() { menuOpen.value = true }

    RevealRow(reveal, item.ts) {
        EmailSenderRow(api, item, email, display, onOpenContact = { AppNavigation.request(NavRequest.Profile(it)) }) {
            Column(Modifier.fillMaxWidth(), horizontalAlignment = if (item.fromMe) Alignment.End else Alignment.Start) {
                MessageWithStatus(item, network, account, onSelectSource) {
                    Box {
                        Column(
                            (if (hasHtml) Modifier.fillMaxWidth() else Modifier.sizeIn(maxWidth = 300.dp))
                                .clip(RoundedCornerShape(16.dp))
                                .background(if (item.fromMe) MaterialTheme.colorScheme.primaryContainer else MaterialTheme.colorScheme.surfaceVariant)
                                .combinedClickable(onClick = {}, onLongClickLabel = "Email actions", onLongClick = ::openMenu)
                                .semantics {
                                    customActions = buildList {
                                        add(CustomAccessibilityAction("Report email") { onReport(); true })
                                        if (readerReady) add(CustomAccessibilityAction("Open email") { readerOpen = true; true })
                                    }
                                },
                        ) {
                            EmailMetadataHeader(api, item, email, display, headerSubject, onReport)
                            if (email.autoReply && !item.fromMe) GitHubChip("Auto-reply")
                            if (!item.fromMe && !item.redacted && (email.calendar || email.attachments.any {
                                it.name.endsWith(".ics", ignoreCase = true) || it.type.equals("application/ics", ignoreCase = true) ||
                                    it.type.startsWith("text/calendar", ignoreCase = true)
                            })) EmailCalendarInvitations(api, item)
                            if (hasHtml) {
                                val cap = inlineEmailHeight()
                                if (preparation != null && (rendered == null || rendered.plain)) {
                                    // Raw MIME can be evicted independently of its stored plain text.
                                    Box(Modifier.fillMaxWidth().height(cap).clipToBounds()) {
                                        Column(Modifier.padding(horizontal = 10.dp, vertical = 6.dp)) {
                                            PlainEmailBody(rendered?.text ?: email.text, "", item.id)
                                        }
                                        TextButton(onClick = { readerOpen = true }, modifier = Modifier.align(Alignment.BottomEnd)
                                            .background(if (item.fromMe) MaterialTheme.colorScheme.primaryContainer else MaterialTheme.colorScheme.surfaceVariant)) {
                                            Text("Open email")
                                        }
                                    }
                                } else {
                                    InlineEmailView(api, item.id, "main", prepared?.body, remoteOn, email.viewHeights, cap,
                                        onOpen = { readerOpen = true }, onLongPress = ::openMenu,
                                        covered = previewCovered)
                                    prepared?.quoted?.takeIf { showQuoted }?.let { quoted ->
                                        InlineEmailView(api, item.id, "quoted", quoted, remoteOn, email.viewHeights, cap,
                                            onOpen = { readerOpen = true }, onLongPress = ::openMenu,
                                            covered = previewCovered)
                                    }
                                }
                            } else {
                                Column(Modifier.padding(horizontal = 10.dp, vertical = 6.dp)) {
                                    PlainEmailBody(email.text, email.quoted, item.id)
                                }
                            }
                            if (email.attachments.isNotEmpty()) {
                                Column(Modifier.padding(horizontal = 10.dp, vertical = 6.dp)) {
                                    EmailAttachmentCards(api, item.id)
                                }
                            }
                        }
                        EmailActionsMenu(
                            api, item.conversationId, item.id, starred = email.starred,
                            archived = "\\Inbox" !in email.labels, labelsOfTarget = email.labels, onLeave = onLeave,
                            onReply = { all ->
                                val target = EmailReplyTarget(item.id, item.conversationId, all,
                                    label = if (all) (listOf(email.from) + email.to + email.cc).joinToString(", ") { it.label } else email.from.label,
                                    subject = subject)
                                if (replyHook != null) replyHook(target) else replyDialog = target
                            },
                            openState = menuOpen,
                            onMarkedUnread = onMarkedUnread,
                            receiveOnly = network in ReceiveOnlyEmailNetworks,
                            canReply = allowReply && (network !in ReceiveOnlyEmailNetworks ||
                                LocalAccounts.current.any { it.id == item.accountId && it.outgoingSmtp }),
                            modifier = Modifier.align(Alignment.TopEnd),
                        ) { dismiss ->
                            if (readerReady) {
                                DropdownMenuItem(text = { Text("Open email") }, onClick = { dismiss(); readerOpen = true })
                            }
                            if (prepared?.quoted != null) {
                                DropdownMenuItem(text = { Text(if (showQuoted) "Hide quoted text" else "Show quoted text") },
                                    onClick = { dismiss(); showQuoted = !showQuoted })
                            }
                            DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Flag), text = { Text("Report…") },
                                onClick = { dismiss(); onReport() })
                            DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Info), text = { Text("Info") },
                                onClick = { dismiss(); info = true })
                        }
                    }
                }
                NativeSendRetry(api, item)
            }
        }
    }

    replyDialog?.let { EmailComposeDialog(api, it, onDismiss = { replyDialog = null }) }
    if (info) {
        MessageInfoDialog(item.copy(senderName = sender), onDismiss = { info = false }) {
            if (subject.isNotEmpty()) Text("Subject: $subject")
            if (email.to.isNotEmpty()) Text("To: ${email.to.joinToString(", ") { it.label }}")
            if (email.cc.isNotEmpty()) Text("CC: ${email.cc.joinToString(", ") { it.displayAddress() }}")
            if (item.fromMe && display.bcc.isNotEmpty()) Text("BCC: ${display.bcc.joinToString(", ") { it.displayAddress() }}")
        }
    }
    if (readerOpen && readerReady) {
        EmailReader(api, item, headerSubject, prepared, email, display, showQuoted, onClose = { readerOpen = false }, onReport = onReport)
    }
}

/** Plain text with clickable links and the quoted history behind a control. */
@Composable
private fun PlainEmailBody(text: String, quoted: String, itemId: Long) {
    var showQuoted by rememberSaveable(itemId) { mutableStateOf(false) }
    if (text.isNotBlank()) LinkText(remember(text) { linkify(text) }, itemId = itemId) else Text("(no text)", fontStyle = FontStyle.Italic)
    if (quoted.isNotBlank()) {
        TextButton(onClick = { showQuoted = !showQuoted }) {
            Text(if (showQuoted) "Hide quoted text" else "Show quoted text", style = MaterialTheme.typography.labelMedium)
        }
        if (showQuoted) {
            LinkText(remember(quoted) { linkify(quoted) }, style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant, itemId = itemId)
        }
    }
}

@Composable
private fun EmailReader(
    api: Api, item: Item, subject: String, prepared: PreparedEmail?, email: EmailPayload,
    display: EmailDisplay, showQuoted: Boolean, onClose: () -> Unit, onReport: () -> Unit,
) {
    val itemId = item.id
    ViewerDialog(edgeToEdge = false, hideSystemBars = false, onDismiss = onClose) {
        Surface(Modifier.fillMaxSize()) {
            Column(Modifier.fillMaxSize()) {
                Row(Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                    CloseIconButton(onClose)
                    Text("Email", style = MaterialTheme.typography.titleSmall)
                }
                Column(Modifier.fillMaxWidth().heightIn(max = inlineEmailHeight() / 2).verticalScroll(rememberScrollState())) {
                    val openContact: (Long) -> Unit = { personId ->
                        onClose()
                        AppNavigation.request(NavRequest.Profile(personId))
                    }
                    // The reader shows the message's full participant list, not the thread's changes.
                    CompositionLocalProvider(LocalEmailThreadParticipants provides null) {
                        EmailSenderRow(api, item, email, display, openContact) {
                            EmailMetadataHeader(api, item, email, display, subject, onReport, openContact,
                                onOpenExportImport = { id ->
                                    onClose()
                                    AppNavigation.request(NavRequest.EmailExportImport(id))
                                })
                        }
                    }
                }
                val rendered = prepared?.response?.rendered
                if (prepared != null && rendered?.plain == false) {
                    val whole = if (prepared.quoted != null && showQuoted) {
                        prepared.body.replace("</body></html>", "") + prepared.quoted.substringAfter("<body>")
                    } else {
                        prepared.body
                    }
                    EmailWebView(whole, prepared.response.remoteAllowed, inline = false, heightPx = 0, onHeight = {},
                        onLink = { Links.tap(it, itemId = itemId) }, modifier = Modifier.fillMaxSize(),
                        onLinkLongPress = { Links.longPress(it, itemId = itemId) })
                } else {
                    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp)) {
                        PlainEmailBody(rendered?.text ?: email.text, rendered?.quotedText ?: email.quoted, itemId)
                    }
                }
            }
        }
    }
}

@Composable
private fun inlineEmailHeight(): Dp {
    val screenDp = with(LocalDensity.current) { LocalWindowInfo.current.containerSize.height.toDp() }.value
    return inlineEmailCapDp(screenDp).dp
}

/** Keep the preview's viewport fixed while the web engine reports overflow and a fitted scale. */
@Composable
private fun InlineEmailView(
    api: Api,
    itemId: Long,
    part: String,
    document: String?,
    allowRemote: Boolean,
    stored: Map<String, ViewHeight>,
    height: Dp,
    onOpen: () -> Unit,
    onLongPress: () -> Unit,
    covered: Boolean,
) {
    BoxWithConstraints(Modifier.fillMaxWidth().height(height).clipToBounds().background(Color.White)) {
        val widthDp = maxWidth.value.toInt()
        val heightPx = with(LocalDensity.current) { height.roundToPx() }
        val reportKey = viewHeightKey(part, allowRemote)
        val stateKey = "$itemId/$reportKey"
        val storedFit = stored[reportKey]?.takeIf { kotlin.math.abs(it.w - widthDp) <= 8 && it.z in 1..99 }
        var zoom by remember(stateKey, widthDp) {
            mutableStateOf(EmailRenderCache.zoom(stateKey, widthDp) ?: storedFit?.let { it.z / 100f } ?: 1f)
        }
        var measuredPx by remember(stateKey, widthDp, document) { mutableIntStateOf(0) }
        val measuredDp = with(LocalDensity.current) { measuredPx.toDp() }.value.toInt()
        val fitted = measuredPx > 0
        val zoomPercent = (zoom * 100).toInt().coerceIn(1, 99)
        LaunchedEffect(stateKey, widthDp, fitted, zoom) {
            if (!fitted || widthDp <= 0 || measuredDp <= 0 || zoom >= 0.999f || storedFit?.z == zoomPercent) return@LaunchedEffect
            try {
                api.emailViewHeight(itemId, reportKey, widthDp, measuredDp, zoomPercent)
            } catch (e: Exception) {
                e.rethrowCancellation()
            }
        }

        val overflows = document != null && measuredPx > heightPx + 2
        if (document != null) {
            CompositionLocalProvider(LocalEmailWebViewCovered provides (covered || overflows)) {
                EmailWebView(
                    document, allowRemote, inline = true, heightPx = heightPx,
                    onHeight = { measuredPx = it },
                    onLink = { Links.tap(it, itemId = itemId) },
                    onLinkLongPress = { Links.longPress(it, itemId = itemId) },
                    modifier = Modifier.fillMaxSize(),
                    zoom = zoom,
                    onZoom = { z ->
                        zoom = z
                        measuredPx = 0
                        EmailRenderCache.setZoom(stateKey, widthDp, z)
                    },
                    onPinch = onOpen,
                    onBodyLongPress = onLongPress,
                )
            }
        }
        if (overflows) {
            Box(Modifier.align(Alignment.BottomCenter).fillMaxWidth().height(72.dp)
                .background(Brush.verticalGradient(listOf(Color.White.copy(alpha = 0f), Color.White))))
            TextButton(onClick = onOpen, modifier = Modifier.align(Alignment.BottomCenter)) { Text("Show more") }
        }
    }
}
