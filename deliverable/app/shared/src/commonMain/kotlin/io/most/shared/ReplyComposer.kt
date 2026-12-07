package io.most.shared

import androidx.compose.animation.animateContentSize
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Checkbox
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TextField
import androidx.compose.material3.TextFieldDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.debounce
import kotlinx.coroutines.flow.mapLatest
import kotlinx.coroutines.launch
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp

/** Where the next message goes: an existing 1:1, a network to start one on, or an email address. */
sealed interface ReplyTarget {
    val network: String

    data class Existing(val channel: PersonChannel) : ReplyTarget {
        override val network get() = channel.network
    }

    data class New(val option: NewChatOption) : ReplyTarget {
        override val network get() = option.network
    }

    /** A new email to one of the person's addresses (views.md "Reply channel"). */
    data class Email(val option: EmailAddressOption) : ReplyTarget {
        override val network get() = emailNetworkOf(option.defaultAccountId)
    }
}

internal fun isPersonComposeNetwork(network: String): Boolean =
    network !in ReceiveOnlyEmailNetworks && network != PhoneSmsNetwork && network != "imessage" && when (networkSpec(network)?.kind) {
        NetworkKind.Chat, NetworkKind.Email, NetworkKind.Code -> true
        NetworkKind.Nearby -> network != ArrivalsNetwork
        else -> false
    }

internal fun hasMessagesAccount(accounts: List<Account>, accountId: String): Boolean =
    accountId.isNotBlank() && accounts.any { it.id == accountId && it.network == "gmessages" }

private fun PersonChannel.inAppReplyChannel(): Boolean = canSend() && kind != "event" && isPersonComposeNetwork(network)

private fun NewChatOption.inAppReplyOption(): Boolean = available && openUrl.isBlank() && isPersonComposeNetwork(network)

internal fun PersonChannel.canUseComposer(accounts: List<Account>): Boolean =
    inAppReplyChannel() && (network != "gmessages" || hasMessagesAccount(accounts, accountId))

internal fun NewChatOption.canUseComposer(accounts: List<Account>): Boolean =
    inAppReplyOption() && (network != "gmessages" || hasMessagesAccount(accounts, accountId))

internal fun PersonDetail.forPersonComposer(accounts: List<Account>): PersonDetail = copy(
    channels = channels.filter { it.canUseComposer(accounts) },
    newChats = newChats.filter { it.canUseComposer(accounts) },
)

internal fun steamReplyTarget(person: PersonDetail, accountId: String, identityId: Long = 0): ReplyTarget? {
    val peer = person.identities.firstOrNull { it.network == "steam" && it.id == identityId }?.nativeId
    person.channels.firstOrNull {
        it.network == "steam" && it.accountId == accountId && (identityId == 0L || peer != null && it.nativeId == "$accountId/$peer")
    }?.let { return ReplyTarget.Existing(it) }
    return person.newChats.firstOrNull {
        it.network == "steam" && it.accountId == accountId && it.available && (identityId == 0L || it.identityId == identityId)
    }?.let { ReplyTarget.New(it) }
}

/**
 * Keeps the user's current reply choice while it is still offered; otherwise the default (views.md
 * "Reply channel"): the contact's default channel, then the 1:1 last sent on, else the most recently
 * active one, else the first network a 1:1 can be started on.
 */
fun resolveReply(p: PersonDetail, current: ReplyTarget?, emails: List<EmailAddressOption> = emptyList()): ReplyTarget? {
    when (current) {
        is ReplyTarget.Existing -> p.channels.firstOrNull { it.id == current.channel.id && it.inAppReplyChannel() }?.let { return ReplyTarget.Existing(it) }
        is ReplyTarget.New -> {
            p.newChats.firstOrNull { it.inAppReplyOption() && it.sameRoute(current.option) }?.let { return ReplyTarget.New(it) }
            if (current.option.address.isBlank()) {
                p.channels.firstOrNull {
                    it.network == current.network && it.accountId == current.option.accountId && it.inAppReplyChannel()
                }?.let { return ReplyTarget.Existing(it) }
            }
        }
        is ReplyTarget.Email -> emails.firstOrNull { it.address == current.option.address }
            ?.forAccount(current.option.defaultAccountId)?.let { return ReplyTarget.Email(it) }
        null -> {}
    }
    defaultTarget(p, emails)?.let { return it }
    p.channels.firstOrNull { it.id == p.replyConversationId && it.inAppReplyChannel() }?.let { return ReplyTarget.Existing(it) }
    p.channels.firstOrNull { it.inAppReplyChannel() }?.let { return ReplyTarget.Existing(it) }
    emails.firstOrNull()?.let { return ReplyTarget.Email(it) }
    return p.newChats.firstOrNull { it.inAppReplyOption() }?.let { ReplyTarget.New(it) }
}

/** The contact's default send channel, if it still exists; otherwise null (a silent fallback). */
fun defaultTarget(p: PersonDetail, emails: List<EmailAddressOption>): ReplyTarget? {
    val d = p.defaultChannel ?: return null
    if (d.address.isNotBlank()) return emails.firstOrNull { it.address.equals(d.address, ignoreCase = true) }
        ?.let { it.forAccount(d.accountId) }?.let { ReplyTarget.Email(it) }
    return p.channels.firstOrNull { it.inAppReplyChannel() && isDefault(d, ReplyTarget.Existing(it)) }?.let { ReplyTarget.Existing(it) }
}

private fun NewChatOption.sameRoute(other: NewChatOption): Boolean =
    network == other.network && accountId == other.accountId && address == other.address && identityId == other.identityId

private fun EmailAddressOption.forAccount(accountId: String): EmailAddressOption? =
    accounts.firstOrNull { it.id == accountId }?.let { copy(defaultAccountId = it.id, defaultAccount = it.address) }
        ?: takeIf { accountId == defaultAccountId && accounts.isEmpty() }

internal fun PersonDetail.multiSendReplyTarget(
    route: PersonMultiSendRoute, emails: List<EmailAddressOption>, accounts: List<Account>,
): ReplyTarget? {
    if (route.accountId.isBlank()) return null
    if (route.isEmail && route.address.isNotBlank()) {
        return emails.firstOrNull { it.address.equals(route.address, ignoreCase = true) }
            ?.forAccount(route.accountId)?.let { ReplyTarget.Email(it) }
    }
    if (route.conversationId > 0) {
        return channels.firstOrNull {
            it.id == route.conversationId && it.accountId == route.accountId && it.network == route.network &&
                it.canUseComposer(accounts)
        }?.let { ReplyTarget.Existing(it) }
    }
    if (route.address.isBlank()) return null
    return newChats.firstOrNull {
        it.network == route.network && it.accountId == route.accountId &&
            it.address.equals(route.address, ignoreCase = true) && it.canUseComposer(accounts)
    }?.let { ReplyTarget.New(it) }
}

/** The channel a network filter picks (views.md): that network's 1:1, or for email the first address. */
fun filterTarget(p: PersonDetail, emails: List<EmailAddressOption>, network: String): ReplyTarget? {
    p.channels.firstOrNull { it.network == network && it.kind == "dm" && it.inAppReplyChannel() }?.let { return ReplyTarget.Existing(it) }
    if (network in EmailNetworks || network in setOf("imap", "email")) {
        // An Outlook filter picks an address whose default account is Outlook, if there is one.
        (emails.firstOrNull { emailNetworkOf(it.defaultAccountId) == network } ?: emails.firstOrNull())?.let { return ReplyTarget.Email(it) }
    }
    return p.channels.firstOrNull { it.network == network && it.inAppReplyChannel() }?.let { ReplyTarget.Existing(it) }
}

/**
 * A draft that also keeps an email's subject (views.md "Composer"): the subject is stored as a first
 * line behind an invisible marker, so the thread's one draft slot holds both.
 */
class SubjectDraft(private val stored: DraftState) {
    private fun split(): Pair<String, String> {
        val s = stored.value
        if (!s.startsWith(MARK)) return "" to s
        val nl = s.indexOf('\n')
        return if (nl < 0) s.removePrefix(MARK) to "" else s.substring(MARK.length, nl) to s.substring(nl + 1)
    }

    private fun join(subject: String, body: String) = if (subject.isEmpty()) body else MARK + subject.replace('\n', ' ') + "\n" + body

    internal val mentionContext: ChatMentionContext?
        get() = stored.mentionContext?.shifted(body.length - stored.value.length)

    var body: String
        get() = split().second
        set(v) { setComposerText(v, mentionContext?.updated(body, v)) }

    internal fun setComposerText(body: String, mentions: ChatMentionContext?) {
        val text = join(subject, body)
        stored.setComposerText(text, mentions?.shifted(text.length - body.length))
    }

    var subject: String
        get() = split().first
        set(v) {
            val body = body
            val text = join(v, body)
            stored.setComposerText(text, mentionContext?.shifted(text.length - body.length))
        }

    companion object {
        private const val MARK = "⁣Subject: "
    }
}

/** Whether a target is the contact's default send channel. */
fun isDefault(default: DefaultChannel?, t: ReplyTarget): Boolean = when {
    default == null -> false
    t is ReplyTarget.Existing -> default.conversationId != 0L && default.conversationId == t.channel.id &&
        (default.accountId.isBlank() || default.accountId == t.channel.accountId)
    t is ReplyTarget.Email -> default.address.isNotBlank() && default.address.equals(t.option.address, ignoreCase = true) && default.accountId == t.option.defaultAccountId
    else -> false
}

/**
 * An extra action in the composer, shown in its toolbar above the text field: the extension point for
 * features such as send later or translation, so they need not change the composer itself.
 */
data class ComposerEntry(
    val label: String,
    val icon: ImageVector? = null,
    val enabled: Boolean = true,
    val onClick: () -> Unit,
)

/** The person view's composer: [ReplyComposer] over the person's channels and email addresses. */
@Composable
internal fun ReplyComposer(
    p: PersonDetail,
    selected: ReplyTarget,
    sending: Boolean,
    onPick: (ReplyTarget) -> Unit,
    draft: String,
    onDraft: (String) -> Unit,
    onSend: (ChatMentionContext?) -> Unit,
    draftMentions: ChatMentionContext? = null,
    onMentionDraft: ((String, ChatMentionContext?) -> Unit)? = null,
    allowMentions: Boolean = true,
    extraEntries: List<ComposerEntry> = emptyList(),
    leading: @Composable () -> Unit = {},
    emails: List<EmailAddressOption> = emptyList(),
    subject: String = "",
    onSubject: (String) -> Unit = {},
    emailReply: EmailReplyTarget? = null,
    onCancelEmailReply: () -> Unit = {},
    contextBar: @Composable () -> Unit = {},
    onSchedule: (suspend (text: String, dueTs: Long, original: String) -> Unit)? = null,
    translate: TranslateSend? = null,
    onSentInMode: () -> Unit = {},
    api: Api? = null,
    pending: PendingSends? = null,
    multi: PersonMultiMenu? = null,
    multiHasContent: Boolean = false,
    onTalkSend: (suspend (String, ChatMentionContext?) -> Unit)? = null,
    talkTextLimit: Int = 0,
) = ReplyComposer(p.channels, p.newChats, selected, sending, onPick, draft, onDraft, onSend, draftMentions,
    onMentionDraft, allowMentions, extraEntries, leading,
    emails, subject, onSubject, emailReply, onCancelEmailReply, p.defaultChannel, contextBar,
    onSchedule, translate, onSentInMode, api, pending, multi, multiHasContent, onTalkSend, talkTextLimit, p.defaultRoutes)

/**
 * The composer (views.md "Composer"): a context bar, a slim toolbar of extra buttons, an optional
 * Subject field for email, and a rounded text field that grows smoothly, with the Send button and its
 * channel dropdown to the right. Used by the channel, person and merged group views.
 */
@Composable
internal fun ReplyComposer(
    channels: List<PersonChannel>,
    newChats: List<NewChatOption>,
    selected: ReplyTarget,
    sending: Boolean,
    onPick: (ReplyTarget) -> Unit,
    draft: String,
    onDraft: (String) -> Unit,
    onSend: (ChatMentionContext?) -> Unit,
    draftMentions: ChatMentionContext? = null,
    onMentionDraft: ((String, ChatMentionContext?) -> Unit)? = null,
    allowMentions: Boolean = true,
    extraEntries: List<ComposerEntry> = emptyList(),
    /** The toolbar's own buttons: attachments, emoji and voice (views.md "Attachments and emoji"). */
    leading: @Composable () -> Unit = {},
    emails: List<EmailAddressOption> = emptyList(),
    subject: String = "",
    onSubject: (String) -> Unit = {},
    emailReply: EmailReplyTarget? = null,
    onCancelEmailReply: () -> Unit = {},
    /** The contact's default send channel; it only preselects (set on the contact profile). */
    defaultChannel: DefaultChannel? = null,
    /** Bars above the toolbar, such as "Replying to …" or "Editing". */
    contextBar: @Composable () -> Unit = {},
    /**
     * Schedules [text] for a time (send-later mode); [original] is the draft a translation came from,
     * blank otherwise. Null when the target can't be scheduled.
     */
    onSchedule: (suspend (text: String, dueTs: Long, original: String) -> Unit)? = null,
    /** The conversation's translate-and-send (translate mode); null when not offered. */
    translate: TranslateSend? = null,
    /** After translate mode sent: the caller scrolls to the newest message. */
    onSentInMode: () -> Unit = {},
    /** For translate mode's live preview (the item-text state). */
    api: Api? = null,
    /** The chat's pending scheduled messages; Edit on one puts it here in send-later mode. */
    pending: PendingSends? = null,
    multi: PersonMultiMenu? = null,
    multiHasContent: Boolean = false,
    onTalkSend: (suspend (String, ChatMentionContext?) -> Unit)? = null,
    talkTextLimit: Int = 0,
    defaultRoutes: List<PersonDefaultRoute> = emptyList(),
) {
    val p = PersonDetail(id = 0, channels = channels, newChats = newChats, defaultChannel = defaultChannel, defaultRoutes = defaultRoutes)
    val scope = rememberCoroutineScope()
    var modeError by remember { mutableStateOf<String?>(null) }
    var modeBusy by remember { mutableStateOf(false) }
    // Send later combines with translate mode. An already queued message keeps its stored due time.
    var later by remember { mutableStateOf<SendLaterTiming?>(null) }
    if (onSchedule == null && later != null) later = null
    LaunchedEffect(pending?.editRequest) { pending?.editing?.let { later = SendLaterTiming(it.dueTs) } }
    // Translate mode: the target language and a live preview of the draft's translation, from G's
    // engine. Only a Ready preview may be sent (views.md "Composer").
    val tr = LanguageTools.translation
    val st = api?.itemTextState
    var translateTo by remember { mutableStateOf<String?>(null) }
    // The source language: an explicit choice is never overridden by detection; null = detect.
    var translateFrom by remember { mutableStateOf<String?>(null) }
    var preview by remember { mutableStateOf<TranslatePreview?>(null) }
    var previewAttempt by remember { mutableStateOf(0) }
    val draftNow = androidx.compose.runtime.rememberUpdatedState(draft)
    LaunchedEffect(translateTo, translateFrom, previewAttempt) {
        val to = translateTo ?: return@LaunchedEffect
        val texts = st ?: return@LaunchedEffect
        preview = null
        @OptIn(kotlinx.coroutines.FlowPreview::class, kotlinx.coroutines.ExperimentalCoroutinesApi::class)
        androidx.compose.runtime.snapshotFlow { draftNow.value.trim() }
            .debounce(300)
            .mapLatest { text -> if (text.isEmpty()) null else texts.translatePreview(text, to, translateFrom) }
            .collect { preview = it }
    }

    val profileId = LocalProfiles.current?.scopeId ?: EverythingProfileId
    val mentionScope = (selected as? ReplyTarget.Existing)?.channel?.takeIf {
        it.kind in listOf("dm", "group") && emailReply == null && onMentionDraft != null && allowMentions &&
            later == null && translateTo == null && multi?.active != true
    }?.let { ChatMentionScope(it.id, profileId) }
    val mentionsBlocked = draftMentions != null && mentionScope?.contains(draftMentions) != true
    val bypassAutoTranslation = draftMentions != null && translate?.alwaysLang != null && tr.available

    // Send, in whichever modes are on.
    fun sendNow() {
        if (mentionsBlocked || modeBusy) return
        val timing = later
        val to = translateTo
        when {
            timing != null && onSchedule != null -> {
                // With translate mode on too, the translation is scheduled, never the original.
                val translating = to != null && translate != null
                val text = textToSchedule(draft, translating, preview) ?: return
                val original = if (translating) draft.trim() else ""
                sendTimeError(timing.dueTs, nowMillis())?.let { modeError = it; return }
                val confirmed = timing.confirm()
                later = confirmed
                modeBusy = true
                scope.launch {
                    try {
                        onSchedule(text, confirmed.dueTs, original)
                        onDraft("")
                        later = null
                        preview = null
                        modeError = null
                    }
                    catch (e: Exception) { e.rethrowCancellation(); modeError = e.message ?: "Could not schedule it" }
                    finally { modeBusy = false }
                }
            }
            to != null && translate != null -> {
                val original = draft.trim()
                // Only a Ready preview of exactly this draft is sent; never the original by mistake.
                val ready = preview as? TranslatePreview.Ready ?: return
                modeBusy = true
                scope.launch {
                    try {
                        translate.confirm(ready.text, original, ready.from, ready.to, always = false)
                        onDraft(""); preview = null; modeError = null
                        onSentInMode()
                    } catch (e: Exception) { e.rethrowCancellation(); modeError = e.message ?: "Could not send it" }
                    finally { modeBusy = false }
                }
            }
            else -> onSend(draftMentions?.forSending(draft))
        }
    }

    suspend fun submitTalk(body: String, base: String): String? {
        val submit = onTalkSend ?: return "Talk cannot send to this composer"
        if (modeBusy || sending || draft != base) return "The composer changed. Review the draft and try again."
        val text = body.trim()
        val mentions = draftMentions?.updated(base, body)?.forSending(body)
        if (mentionsBlocked || (draftMentions != null && mentions == null)) return "Review the mentions in the draft"
        modeBusy = true
        try {
            val timing = later
            val to = translateTo
            if (to == null && translate?.alwaysLang != null && tr.available && mentions == null) {
                return "Use the transcript as a draft to preview the automatic translation"
            }
            val translated = if (to != null) {
                when (val result = st?.translatePreview(text, to, translateFrom)) {
                    is TranslatePreview.Ready -> result
                    is TranslatePreview.Failed -> return result.reason
                    is TranslatePreview.NeedsModels -> return "Download the translation models to send this message"
                    null -> return "Translation is unavailable"
                }
            } else null
            talkTextLimitError(translated?.text ?: text, talkTextLimit)?.let { return it }
            when {
                timing != null && onSchedule != null -> {
                    sendTimeError(timing.dueTs, nowMillis())?.let { return it }
                    val confirmed = timing.confirm()
                    onSchedule(translated?.text ?: text, confirmed.dueTs, if (translated != null) text else "")
                    later = null
                }
                translated != null && translate != null -> {
                    translate.confirm(translated.text, text, translated.from, translated.to, always = false, engine = translated.engine)
                    onSentInMode()
                }
                else -> submit(text, mentions)
            }
            if (draftNow.value == base) onDraft("")
            preview = null
            modeError = null
            return null
        } catch (e: Exception) {
            e.rethrowCancellation()
            return e.message ?: "Could not send the message"
        } finally {
            modeBusy = false
        }
    }

    // The dropdown's top entries, above the channels (views.md "Composer").
    val modeEntries = buildList {
        // Each mode leaves the other as it is, so a translation can be scheduled.
        if (onSchedule != null) add(ComposerEntry("Send later…", Glyphs.Clock, enabled = draftMentions == null) {
            if (later == null) later = SendLaterTiming(defaultSendLaterTime(nowMillis(), localZoneId()))
        })
        if (translate != null && api != null && tr.available) {
            add(ComposerEntry("Translate…", Glyphs.Translate, enabled = draftMentions == null) {
                // The conversation's stored pair is the default: Always, then the last pair picked here.
                val (f, t) = translate.startPair()
                translateFrom = f?.ifBlank { null }
                translateTo = t?.ifBlank { null } ?: "en"
            })
        }
    }
    // The other features' entries, below the channels.
    val otherEntries = buildList {
        // G's other entries (such as Stop translating); its own "Translate and send…" is the mode above.
        if (translate != null && api != null && tr.available) addAll(translate.entries().drop(1))
        addAll(extraEntries)
    }

    // On the screen's background, with no tinted or raised surface (views.md "Composer").
    Surface(color = MaterialTheme.colorScheme.background) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 6.dp, vertical = 3.dp).animateContentSize()) {
            CompositionLocalProvider(LocalReplyChipComposerIdle provides {
                replyChipComposerIdle(later != null, translateTo != null, modeBusy, pending?.editing != null,
                    draftMentions != null || mentionsBlocked, multi?.active == true)
            }) { contextBar() }
            emailReply?.let { r ->
                ComposeContextBar("Replying to: ${r.subject.ifBlank { "(no subject)" }}", r.label, onCancelEmailReply)
            }
            later?.let { timing ->
                SendLaterBar(
                    timing.selectedTs,
                    onChange = { later = timing.select(it) },
                    onClose = {
                        if (!modeBusy) {
                            later = null
                            pending?.editing = null
                        }
                    },
                    randomize = timing.randomize,
                    onRandomize = if (pending?.editing == null) ({ later = timing.randomize(it) }) else null,
                    enabled = !modeBusy,
                )
            }
            translateTo?.let { to ->
                var askDownload by remember { mutableStateOf<List<String>?>(null) }
                val p0 = preview
                val line = when {
                    st?.translationDownload != null -> "Downloading ${modelsPhrase(st.translationDownload ?: emptyList())}…"
                    draft.isBlank() -> "Type a message to see its translation"
                    p0 == null -> "Translating…"
                    p0 is TranslatePreview.Ready -> p0.text
                    p0 is TranslatePreview.NeedsModels -> "Needs the ${modelsPhrase(p0.langs)}. Tap Download."
                    p0 is TranslatePreview.Failed -> p0.reason
                    else -> ""
                }
                // "[English ▾] → [Slovak ▾]"; while the source is detected, "Detect (English) ▾".
                val from = translateFrom
                val shownFrom = from ?: (p0 as? TranslatePreview.Ready)?.from ?: (p0 as? TranslatePreview.NeedsModels)?.from
                val fromLabel = if (from == null) "Detect" + (shownFrom?.let { " (${languageName(it)})" } ?: "") else languageName(from)
                TranslateBar(
                    fromLabel = fromLabel, to = to, from = from, line = line,
                    langs = availableTargets().sortedBy { languageName(it) },
                    needsModels = (p0 as? TranslatePreview.NeedsModels)?.langs,
                    onFrom = { l -> translateFrom = l; if (l != null) translate?.picked(l, null) },
                    onTo = { l -> translateTo = l; translate?.picked(null, l) },
                    onDownload = { askDownload = it },
                    onClose = { translateTo = null; preview = null },
                )
                // Models download only after the user's tap and a confirmation naming them (views.md).
                val dl = askDownload
                if (dl != null && st != null) {
                    TranslationModelDialog(st, dl, onDismiss = { askDownload = null }, onInstalled = { askDownload = null; previewAttempt++ })
                }
            }
            modeError?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall,
                modifier = Modifier.padding(horizontal = 8.dp)) }
            if (draftMentions != null) {
                Row(Modifier.fillMaxWidth().padding(start = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(when {
                        mentionsBlocked -> "Mentions can only be sent in their original chat."
                        bypassAutoTranslation -> "Mentions will send in the original language."
                        else -> "Send later and translation need plain text."
                    }, Modifier.weight(1f), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    TextButton(onClick = { onMentionDraft?.invoke(draft, null) }) { Text("Use as text") }
                }
            }
            // The toolbar: attachment, emoji and voice icons above the field, which keeps the full width.
            // While the voice panel is open it takes the toolbar's place and Send's; its transcript
            // goes into this draft at the cursor, and Send text is this composer's Send (views.md "Voice").
            val currentDraft by rememberUpdatedState(draft)
            val currentMentions by rememberUpdatedState(draftMentions)
            val currentOnDraft by rememberUpdatedState(onDraft)
            val currentOnMentionDraft by rememberUpdatedState(onMentionDraft)
            val cursor = remember { intArrayOf(-1) }
            val sendFromVoice by rememberUpdatedState<() -> Unit>({ sendNow() })
            val submitFromTalk by rememberUpdatedState<suspend (String, String) -> String?>({ body, base -> submitTalk(body, base) })
            val voiceHost = remember {
                ComposerVoiceHost(
                    draft = { currentDraft },
                    cursor = { cursor[0].takeIf { it in 0..currentDraft.length } ?: currentDraft.length },
                    setDraft = { text ->
                        val handler = currentOnMentionDraft
                        if (handler != null) handler(text, currentMentions?.updated(currentDraft, text)) else currentOnDraft(text)
                    },
                    send = { sendFromVoice() },
                    submitTalk = { body, base -> submitFromTalk(body, base) },
                )
            }
            Row(
                // Bounded width, so the toolbar can tell which icons fit and overflow the rest into "+".
                Modifier.fillMaxWidth().heightIn(min = 32.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) { CompositionLocalProvider(LocalComposerVoice provides voiceHost) { leading() } }
            val voiceActive = voiceHost.active.value
            // Talk mode is the whole composer: no subject, field or Send (talk-mode.md "The talk area").
            if (voiceHost.talk.value) return@Column
            val multiple = multi?.active == true
            if (multi?.active == true && multi.selected.any { it.email }) {
                Text("Email subject", style = MaterialTheme.typography.labelSmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(start = 12.dp, bottom = 2.dp))
                RoundedField(subject, onSubject, "Subject", Modifier.fillMaxWidth().padding(bottom = 4.dp), singleLine = true)
            } else if (!multiple && selected is ReplyTarget.Email && emailReply == null) {
                RoundedField(subject, onSubject, "Subject", Modifier.fillMaxWidth().padding(bottom = 4.dp), singleLine = true)
            }
            // The field and Send share one shape, the same radius on every corner, with a small gap.
            Row(verticalAlignment = Alignment.Bottom) {
                MentionField(api, mentionScope.takeUnless { mentionsBlocked }, draft, draftMentions,
                    onMentionDraft ?: { text, _ -> onDraft(text) }, Modifier.weight(1f), onCursor = { cursor[0] = it })
                if (voiceActive) return@Row
                Spacer(Modifier.width(4.dp))
                val canSend = when {
                    mentionsBlocked -> false
                    multiple -> multiHasContent
                    translateTo != null -> preview is TranslatePreview.Ready
                    else -> draft.isNotBlank()
                }
                SendButton(p, emails, selected, sending || modeBusy, canSend, emailReply != null,
                    ::sendNow, onPick,
                    modeEntries, otherEntries, state = SendIconState(translate = translateTo != null, later = later != null),
                    multi = multi?.takeIf { it.active || (draftMentions == null && translateTo == null && later == null) })
            }
        }
    }
}

/** The one shape of the composer's field and Send button: half the 44 dp line height on every corner. */
private val ComposerShape = RoundedCornerShape(22.dp)

/** A rounded, borderless text field on a raised container. */
@Composable
internal fun RoundedField(
    value: String,
    onValue: (String) -> Unit,
    placeholder: String,
    modifier: Modifier,
    singleLine: Boolean = false,
    shape: androidx.compose.ui.graphics.Shape = ComposerShape,
) {
    // A compact field (views.md "Composer"): 10 dp vertical padding instead of a 56 dp text field.
    val style = MaterialTheme.typography.bodyLarge.copy(color = MaterialTheme.colorScheme.onSurface)
    androidx.compose.foundation.text.BasicTextField(
        value = value, onValueChange = onValue, singleLine = singleLine, maxLines = if (singleLine) 1 else 6,
        textStyle = style, cursorBrush = androidx.compose.ui.graphics.SolidColor(MaterialTheme.colorScheme.primary),
        modifier = modifier.animateContentSize(),
        decorationBox = { inner -> RoundedFieldDecoration(value.isEmpty(), placeholder, shape, inner) },
    )
}

@Composable
internal fun RoundedMessageField(value: TextFieldValue, onValue: (TextFieldValue) -> Unit, modifier: Modifier,
    transformation: VisualTransformation) {
    androidx.compose.foundation.text.BasicTextField(
        value = value, onValueChange = onValue, maxLines = 6, visualTransformation = transformation,
        textStyle = MaterialTheme.typography.bodyLarge.copy(color = MaterialTheme.colorScheme.onSurface),
        cursorBrush = androidx.compose.ui.graphics.SolidColor(MaterialTheme.colorScheme.primary),
        modifier = modifier.animateContentSize(),
        decorationBox = { inner -> RoundedFieldDecoration(value.text.isEmpty(), "Message", ComposerShape, inner) },
    )
}

@Composable
private fun RoundedFieldDecoration(isEmpty: Boolean, placeholder: String, shape: androidx.compose.ui.graphics.Shape,
    inner: @Composable () -> Unit) {
    Box(Modifier.heightIn(min = 44.dp).clip(shape).background(MaterialTheme.colorScheme.surfaceContainerHigh)
        .padding(horizontal = 14.dp, vertical = 10.dp), contentAlignment = Alignment.CenterStart) {
        if (isEmpty) Text(placeholder, style = MaterialTheme.typography.bodyLarge, color = MaterialTheme.colorScheme.onSurfaceVariant)
        inner()
    }
}

/**
 * Send, beside the field in the same shape: a paper plane with the modes' badges, then the compact
 * channel control (the network icon alone) and its dropdown.
 */
@Composable
private fun SendButton(
    p: PersonDetail,
    emails: List<EmailAddressOption>,
    selected: ReplyTarget,
    sending: Boolean,
    hasText: Boolean,
    replyingToEmail: Boolean,
    onSend: () -> Unit,
    onPick: (ReplyTarget) -> Unit,
    modeEntries: List<ComposerEntry> = emptyList(),
    otherEntries: List<ComposerEntry> = emptyList(),
    state: SendIconState = SendIconState(translate = false, later = false),
    multi: PersonMultiMenu? = null,
) {
    var menu by remember { mutableStateOf(false) }
    val onPrimary = MaterialTheme.colorScheme.onPrimary
    val accounts = LocalAccounts.current
    val channels = p.channels.filter { it.canUseComposer(accounts) }
    val newChats = p.newChats.filter { it.canUseComposer(accounts) }
    val choices = channels.size + newChats.size + emails.sumOf { it.accounts.size.coerceAtLeast(1) }
    val multiple = multi?.active == true
    val selectedNetworks = multi?.selected.orEmpty().map { it.network }.distinct()
    Row(Modifier.height(44.dp).then(if (multiple) Modifier else Modifier.clip(ComposerShape).background(MaterialTheme.colorScheme.primary)),
        verticalAlignment = Alignment.CenterVertically) {
        val enabled = hasText && !sending
        val label = when {
            sending -> "Sending"
            multiple && selectedNetworks.isNotEmpty() -> "Send on " + selectedNetworks.joinToString(", ") { networkLabel(it) }
            else -> state.description
        }
        val buttonSurface = if (multiple) Modifier.clip(CircleShape).background(MaterialTheme.colorScheme.primary) else Modifier
        val networkMarks = multiple && selectedNetworks.isNotEmpty()
        Box(Modifier.size(44.dp).then(buttonSurface).clickable(enabled = enabled, onClickLabel = label, onClick = onSend)
            .then(if (networkMarks) Modifier.semantics { contentDescription = label } else Modifier),
            contentAlignment = Alignment.Center) {
            if (networkMarks) MultiSendNetworkMarks(selectedNetworks)
            else SendIcon(state, label, onPrimary.copy(alpha = if (enabled) 1f else 0.55f))
        }
        if (choices < 2 && modeEntries.isEmpty() && otherEntries.isEmpty() && multi == null) return@Row
        Box {
            // Just the network icon: compact, no chevron, still opening the menu (views.md "Composer").
            val network = if (replyingToEmail) selected.network.takeIf { it in EmailNetworks } ?: "gmail" else selected.network
            val channelName = if (replyingToEmail) "Email" else replyLabel(p, selected)
            Box(Modifier.size(width = if (multiple) 38.dp else 34.dp, height = 44.dp)
                .clickable(enabled = !multiple || !sending, onClickLabel = "Change channels") { menu = true }
                .semantics { contentDescription = if (multiple) "Change sending networks" else "Send via $channelName, change" }
                .padding(end = if (multiple) 0.dp else 6.dp),
                contentAlignment = Alignment.Center) {
                if (multiple) Icon(Glyphs.Group, contentDescription = null, modifier = Modifier.size(20.dp))
                else NetworkIconChip(network, 20)
            }
            DropdownMenu(expanded = menu, onDismissRequest = { menu = false },
                modifier = if (multi == null) Modifier else Modifier.widthIn(min = 228.dp, max = 320.dp)) {
                @Composable
                fun Feature(x: ComposerEntry) = DropdownMenuItem(
                    enabled = x.enabled,
                    leadingIcon = menuIcon(x.icon),
                    text = { Text(x.label) },
                    onClick = { menu = false; x.onClick() },
                )
                // Send later… and Translate… first, then a divider (views.md "Composer").
                for (x in modeEntries) Feature(x)
                if (modeEntries.isNotEmpty()) HorizontalDivider()
                val headingPadding = Modifier.padding(horizontal = 12.dp, vertical = 4.dp)
                @Composable
                fun RouteHeading(modifier: Modifier) {
                    Text("Send on", style = MaterialTheme.typography.labelMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = modifier)
                }
                if (multi == null) RouteHeading(headingPadding)
                else {
                    Row(Modifier.fillMaxWidth().then(headingPadding), verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        RouteHeading(Modifier.weight(1f))
                        Row(Modifier.toggleable(multiple, enabled = !sending, role = Role.Checkbox, onValueChange = multi.onToggle)
                            .heightIn(min = 40.dp), verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                            Checkbox(multiple, onCheckedChange = null, enabled = !sending)
                            Text("Select multiple", style = MaterialTheme.typography.bodySmall)
                        }
                    }
                }
                @Composable
                fun Entry(target: ReplyTarget, label: String, detail: String?, enabled: Boolean = true) {
                    val chosen = when {
                        target is ReplyTarget.Existing && selected is ReplyTarget.Existing -> target.channel.id == selected.channel.id
                        target is ReplyTarget.Email && selected is ReplyTarget.Email -> target.option.address == selected.option.address &&
                            target.option.defaultAccountId == selected.option.defaultAccountId
                        target is ReplyTarget.New && selected is ReplyTarget.New -> target.option.sameRoute(selected.option)
                        else -> false
                    }
                    DropdownMenuItem(
                        enabled = enabled,
                        leadingIcon = { NetworkIcon(target.network, 18) },
                        text = {
                            Column {
                                Text(label + if (chosen) "  ✓" else "", maxLines = 1, overflow = TextOverflow.Ellipsis)
                                if (!detail.isNullOrBlank()) Text(detail, style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            }
                        },
                        onClick = { menu = false; onPick(target) },
                    )
                }
                if (multiple && multi != null) {
                    PersonMultiRouteChoices(multi, enabled = !sending)
                } else {
                    // Email goes by address, not by thread (views.md "Reply channel").
                    for (c in channels.filter { emails.isEmpty() || it.kind != "email_thread" }) Entry(ReplyTarget.Existing(c), replyLabel(p, ReplyTarget.Existing(c)), null)
                    for (e in emails) {
                        val sendingOptions = e.accounts.mapNotNull { e.forAccount(it.id) }.ifEmpty { listOf(e) }
                        for (option in sendingOptions) {
                            val t = ReplyTarget.Email(option)
                            Entry(t, replyLabel(p, t), option.defaultAccount.takeIf { it.isNotBlank() }?.let { "from $it" })
                        }
                    }
                    for (o in newChats) {
                        Entry(ReplyTarget.New(o), replyLabel(p, ReplyTarget.New(o)), o.handle)
                    }
                }
                // The other features' entries (views.md "Composer").
                if (otherEntries.isNotEmpty()) HorizontalDivider()
                for (x in otherEntries) Feature(x)
            }
        }
    }
}

@Composable
private fun MultiSendNetworkMarks(networks: List<String>) {
    Box(Modifier.size(38.dp).clearAndSetSemantics {}, contentAlignment = Alignment.Center) {
        val marks = networks.take(3)
        val positions = when (marks.size) {
            1 -> listOf(Alignment.Center)
            2 -> listOf(Alignment.TopStart, Alignment.BottomEnd)
            else -> listOf(Alignment.TopStart, Alignment.TopEnd, Alignment.BottomStart)
        }
        marks.forEachIndexed { index, network ->
            Box(Modifier.align(positions[index]).padding(2.dp)) { NetworkIconChip(network, 17) }
        }
        if (networks.size > marks.size) Text("+${networks.size - marks.size}", Modifier.align(Alignment.BottomEnd).padding(3.dp),
            style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onPrimary)
    }
}

/**
 * The send icon: always the paper plane, with a small translate badge ("文A") at the top corner in
 * translate mode and a clock badge at the bottom corner in send-later mode; both when both are on.
 */
@Composable
private fun SendIcon(state: SendIconState, description: String, tint: androidx.compose.ui.graphics.Color) {
    val primary = MaterialTheme.colorScheme.primary
    Box(Modifier.size(28.dp).semantics { contentDescription = description }) {
        Icon(Glyphs.SendPlane, contentDescription = null, tint = tint, modifier = Modifier.size(20.dp).align(Alignment.Center))
        @Composable
        fun Badge(icon: ImageVector, at: Alignment) = Box(
            Modifier.align(at).size(13.dp).clip(androidx.compose.foundation.shape.CircleShape).background(tint),
            contentAlignment = Alignment.Center,
        ) { Icon(icon, contentDescription = null, tint = primary, modifier = Modifier.size(10.dp)) }
        if (state.translateBadge) Badge(Glyphs.Translate, Alignment.TopEnd)
        if (state.clockBadge) Badge(Glyphs.Clock, Alignment.BottomEnd)
    }
}

/** "WhatsApp", "WhatsApp · Nadja" when the person has several 1:1s on one network, "Telegram · new chat", "Email · nadja@…". */
@Composable
private fun replyLabel(p: PersonDetail, t: ReplyTarget): String {
    val accounts = LocalAccounts.current
    return when (t) {
        is ReplyTarget.New -> networkWithAccount(accounts, t.network, t.option.accountId) + " · new chat"
        is ReplyTarget.Email -> "Email · ${t.option.address}"
        is ReplyTarget.Existing -> {
            val c = p.channels.firstOrNull { it.id == t.channel.id } ?: t.channel
            // With several accounts on a network, the account names the channel (views.md).
            val several = p.channels.count { it.network == c.network && it.accountId == c.accountId } > 1
            val recipient = p.defaultRoutes.firstOrNull { it.conversationId == c.id }?.recipient.orEmpty()
            networkWithAccount(accounts, c.network, c.accountId) +
                if (recipient.isNotBlank()) " · $recipient"
                else if ((several || c.network == "kdeconnect" || c.network == "localsend") && c.title.isNotBlank()) " · ${c.title}"
                else ""
        }
    }
}
