package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Checkbox
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.SnackbarDuration
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal data class EmailReportTarget(val itemId: Long, val conversationId: Long, val accountId: String)

internal fun Item.reportTarget(): EmailReportTarget = EmailReportTarget(id, conversationId, accountId)

@Serializable
internal data class EmailReportOptions(
    val mute: Boolean = false,
    val archive: Boolean = false,
    val spam: Boolean = false,
    val unsubscribe: UnsubSender? = null,
    val spamIncludesArchive: Boolean = false,
    /** The local-only choice of POP3 accounts, which have no server folders. */
    val hide: Boolean = false,
    /**
     * The email is one mux moved to Spam or Junk on an IMAP account, so [Api.emailReportNotSpam] may
     * offer Not spam. The options never wait for that server check.
     */
    val notSpamCheck: Boolean = false,
    /** On a generic IMAP account: "server" moves to the special-use folder, "local" hides in mux. */
    val spamRoute: String = "",
    val archiveRoute: String = "",
    /** The receiving account's network: gmail, outlook, imap or pop3. */
    val provider: String = "",
    /** How many emails of the provider thread Archive, Report spam and Hide cover. */
    val threadSize: Int = 1,
    val threadSubject: String = "",
    /** What already happened to the email: spam, trash, archived, unsubscribed or removed. */
    val already: List<String> = emptyList(),
)

@Serializable
internal data class EmailReportOutcome(
    val action: String,
    val status: String,
    val detail: String = "",
    @SerialName("open_url") val openUrl: String = "",
) {
    val retryable: Boolean get() = status == "failed"
}

@Serializable
internal data class EmailReportRun(
    val results: List<EmailReportOutcome> = emptyList(),
    /** The thread left the Inbox (archived, moved to Spam or hidden), so a view of only it can close. */
    val conversationLeftInbox: Boolean = false,
)

internal suspend fun Api.emailReportOptions(target: EmailReportTarget): EmailReportOptions =
    client.request("email.report.options", buildJsonObject {
        put("item_id", target.itemId)
        put("conversation_id", target.conversationId)
        put("account_id", target.accountId)
    })

/** Whether the server's Junk mailbox still shows the email, so Not spam applies. */
internal suspend fun Api.emailReportNotSpam(target: EmailReportTarget): Boolean =
    client.request<EmailReportNotSpamCheck>("email.report.not_spam", buildJsonObject {
        put("item_id", target.itemId)
        put("conversation_id", target.conversationId)
        put("account_id", target.accountId)
    }).available

@Serializable
private data class EmailReportNotSpamCheck(val available: Boolean = false)

/** The Not spam slot while its server check runs separately from the rest of the sheet. */
internal enum class NotSpamSlot { Omitted, Checking, Offered }

/**
 * [answer] is null while the check runs; a timeout or error ([failed]) omits the choice quietly
 * (email.md "Report an email", Not spam).
 */
internal fun notSpamSlot(check: Boolean, answer: Boolean?, failed: Boolean): NotSpamSlot = when {
    !check || failed || answer == false -> NotSpamSlot.Omitted
    answer == true -> NotSpamSlot.Offered
    else -> NotSpamSlot.Checking
}

/** How long the sheet waits for the Not spam check before leaving the choice out. */
internal const val NotSpamCheckMs = 12_000L

internal suspend fun Api.applyEmailReport(
    target: EmailReportTarget,
    selected: Set<String>,
    method: String,
): EmailReportRun =
    client.request<EmailReportRun>("email.report.apply", buildJsonObject {
        put("item_id", target.itemId)
        put("conversation_id", target.conversationId)
        put("account_id", target.accountId)
        put("actions", JsonArray(selected.map { JsonPrimitive(it) }))
        put("unsubscribe_method", method)
        put("confirmed", true)
    })

internal data class EmailReportChoice(val id: String, val title: String, val description: String)

internal data class EmailReportSelection(val actions: Set<String>, val archiveIncluded: Boolean) {
    fun isChecked(action: String): Boolean = action in actions || isIncluded(action)
    fun isIncluded(action: String): Boolean = action == "archive" && archiveIncluded

    fun archiveOutcome(spam: EmailReportOutcome?): EmailReportOutcome? {
        if (!archiveIncluded || spam == null || spam.status == "failed") return null
        return if (spam.status == "done") EmailReportOutcome("archive", "done", "Included in the move to Spam")
        else EmailReportOutcome("archive", "uncertain")
    }
}

internal fun emailReportSelection(
    selected: Set<String>,
    usable: Set<String>,
    spamIncludesArchive: Boolean,
): EmailReportSelection {
    val actions = selected intersect usable
    val archiveIncluded = spamIncludesArchive && "spam" in actions && "archive" in usable
    return EmailReportSelection(if (archiveIncluded) actions - "archive" else actions, archiveIncluded)
}

/** "this email" for a one-message thread, otherwise "this thread (4 emails)". */
internal fun emailReportScope(threadSize: Int): String =
    if (threadSize <= 1) "this email" else "this thread ($threadSize emails)"

internal fun emailReportChoices(options: EmailReportOptions, notSpam: Boolean = false): List<EmailReportChoice> = buildList {
    val scope = emailReportScope(options.threadSize)
    val title = scope.replaceFirstChar { it.uppercase() }
    options.unsubscribe?.takeIf { it.offered }?.let {
        add(EmailReportChoice("unsubscribe", "Unsubscribe", unsubscribeConfirmText(it)))
    }
    if (notSpam) {
        add(EmailReportChoice("notspam", "Not spam",
            "Moves this email from Spam back to the Inbox on the server. Best effort: the server may treat it only as a move."))
    }
    if (options.mute) add(EmailReportChoice("mute", "Mute this thread in mux", "New mail still arrives. This thread stops notifying on this device."))
    val localNote = "The mail stays on the server."
    if (options.archive) add(EmailReportChoice("archive", "Archive $scope", when (options.archiveRoute) {
        "server" -> "$title moves to the server’s Archive folder."
        "local" -> "This server has no Archive folder, so mux hides $scope on this device. $localNote"
        else -> "Removes $scope from the account’s Inbox."
    }))
    if (options.spam) add(EmailReportChoice("spam", "Report spam", when (options.spamRoute) {
        "server" -> "$title moves to the server’s Junk folder."
        "local" -> "This server has no Junk folder, so mux hides $scope on this device. $localNote"
        else -> "$title moves to Gmail Spam."
    }))
    if (options.hide) {
        add(EmailReportChoice("hide", "Hide $scope in mux",
            "$title leaves the mux Inbox on this device. POP3 has no server folders, so the mail stays on the server. " +
                "A new email in the thread brings it back."))
    }
}

/** The labels of what already happened to the email (email.md "Report an email", Already handled). */
internal fun emailReportAlreadyLabels(already: List<String>): List<String> = already.mapNotNull {
    when (it) {
        "spam" -> "Already reported as spam"
        "trash" -> "Already in Trash"
        "archived" -> "Already archived"
        "unsubscribed" -> "Unsubscribed"
        "removed" -> "This email is no longer in this mailbox"
        else -> null
    }
}

/** What the sheet says when the check itself failed, with what failed. */
internal fun emailReportLoadError(reason: String?): String {
    val detail = reason?.trim()?.trimEnd('.')?.takeIf { it.isNotEmpty() }
    return if (detail == null) "Couldn’t check the available actions." else "Couldn’t check the available actions: $detail."
}

/** What the sheet does after Apply: close with a confirmation, or stay with each result. */
internal sealed interface EmailReportNext {
    /** Every selected action succeeded; [leaveScreen] when the thread left the Inbox. */
    data class Dismiss(val message: String, val leaveScreen: Boolean) : EmailReportNext
    data object Stay : EmailReportNext
}

internal fun emailReportNext(outcomes: Map<String, EmailReportOutcome>, leftInbox: Boolean): EmailReportNext {
    if (outcomes.isEmpty() || outcomes.values.any { it.status != "done" }) return EmailReportNext.Stay
    return EmailReportNext.Dismiss(emailReportConfirmation(outcomes.keys, outcomes), leftInbox)
}

/**
 * "Reported as spam · Unsubscribed": the confirmation for the actions that succeeded. A generic
 * IMAP move says which happened ("Moved to Junk on the server", "Hidden in mux: this server has no
 * Junk folder").
 */
internal fun emailReportConfirmation(actions: Set<String>, outcomes: Map<String, EmailReportOutcome> = emptyMap()): String = buildList {
    // Only the route a generic IMAP move reports replaces the default wording.
    fun said(id: String, fallback: String) =
        add(outcomes[id]?.detail?.takeIf { it.startsWith("Moved to ") || it.startsWith("Hidden in mux") } ?: fallback)
    when {
        "spam" in actions -> said("spam", "Reported as spam")
        "archive" in actions -> said("archive", "Archived")
        "hide" in actions -> said("hide", "Hidden in mux")
    }
    if ("notspam" in actions) add("Moved to Inbox")
    if ("unsubscribe" in actions) add("Unsubscribed")
    if ("mute" in actions) add("Muted")
}.joinToString(" · ").ifEmpty { "Done" }

/**
 * Whether the view closes after a successful Report: the thread left the Inbox and the view shows
 * no other conversation from any network (email.md "Report an email", After Apply).
 */
internal fun emailReportClosesView(leftInbox: Boolean, actedConversationId: Long, viewConversationIds: Collection<Long>?): Boolean =
    leftInbox && viewConversationIds != null && viewConversationIds.none { it != actedConversationId }

/** How long a confirmation stays eligible for the next screen's snackbar. */
private const val NoticeFreshMs = 5_000L

/**
 * Shows fresh [UiState.notices] on this screen's snackbar while the screen is on top. A conversation
 * view ([conversationId]) that a notice closes hands it on to the screen it returns to.
 */
@Composable
internal fun ScreenNotices(snackbar: SnackbarHostState, conversationIds: Set<Long> = emptySet()) {
    val active = LocalScreenActive.current
    LaunchedEffect(active, snackbar, conversationIds) {
        if (!active) return@LaunchedEffect
        for (notice in UiState.notices) {
            if (notice.leaving != null && notice.leaving in conversationIds) {
                UiState.notices.trySend(notice)
                break
            }
            if (nowMillis() - notice.at <= NoticeFreshMs) {
                launch { snackbar.showSnackbar(notice.text, duration = SnackbarDuration.Short) }
            }
        }
    }
}

@Composable
internal fun EmailReportIconButton(onClick: () -> Unit) {
    IconButton(onClick = onClick) {
        Icon(MenuGlyphs.Report, contentDescription = "Report email", modifier = Modifier.size(20.dp),
            tint = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

/**
 * Owned by the timeline so outcomes stay visible if a confirmed Spam move removes the row. When
 * every selected action succeeds it closes itself, posts a confirmation and calls [onSucceeded]
 * with whether the thread left the Inbox; a failure keeps it open with each action's result.
 */
@Composable
internal fun EmailReportDialog(
    api: Api,
    target: EmailReportTarget,
    onDismiss: () -> Unit,
    onApplied: () -> Unit = {},
    /** True where the view shows several threads, so the sheet names the thread's subject. */
    showSubject: Boolean = false,
    /** The conversations the view shows; null for a view that never closes after Report. */
    viewConversationIds: Set<Long>? = null,
    /** Returns to the previous screen once the view has nothing left to show. */
    onCloseView: () -> Unit = {},
) {
    var options by remember(target) { mutableStateOf<EmailReportOptions?>(null) }
    var selected by remember(target) { mutableStateOf(emptySet<String>()) }
    var outcomes by remember(target) { mutableStateOf(emptyMap<String, EmailReportOutcome>()) }
    var loadingError by remember(target) { mutableStateOf<String?>(null) }
    var attempt by remember(target) { mutableStateOf(0) }
    var busy by remember(target) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val browser = rememberLinkPlatform()
    var notSpamAnswer by remember(target) { mutableStateOf<Boolean?>(null) }
    var notSpamFailed by remember(target) { mutableStateOf(false) }
    LaunchedEffect(api, target, attempt) {
        loadingError = null
        try {
            options = api.emailReportOptions(target)
        } catch (e: Exception) {
            e.rethrowCancellation()
            loadingError = emailReportLoadError(e.message)
        }
    }
    // The Not spam check runs on its own; the sheet never waits for it.
    LaunchedEffect(api, target, options?.notSpamCheck) {
        if (options?.notSpamCheck != true || notSpamAnswer != null) return@LaunchedEffect
        notSpamFailed = try {
            val answer = withTimeoutOrNull(NotSpamCheckMs) { api.emailReportNotSpam(target) }
            notSpamAnswer = answer
            answer == null
        } catch (e: Exception) {
            e.rethrowCancellation()
            true
        }
    }
    val slot = notSpamSlot(options?.notSpamCheck == true, notSpamAnswer, notSpamFailed)

    val choices = options?.let { emailReportChoices(it, notSpam = slot == NotSpamSlot.Offered) }.orEmpty()
    val usable = choices.filter { outcomes[it.id]?.retryable != false }.map { it.id }.toSet()
    val selection = emailReportSelection(selected, usable, options?.spamIncludesArchive == true)
    val finished = outcomes.isNotEmpty() && usable.isEmpty()
    val already = emailReportAlreadyLabels(options?.already.orEmpty())
    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        title = { Text("Report email") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState())) {
                val subject = options?.threadSubject.orEmpty()
                if (showSubject && subject.isNotBlank()) {
                    Text(subject, style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(bottom = 6.dp))
                }
                for (label in already) {
                    Text(label, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.primary,
                        modifier = Modifier.padding(bottom = 4.dp))
                }
                if (slot == NotSpamSlot.Checking) {
                    Row(Modifier.fillMaxWidth().padding(vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                        CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp)
                        Text("Not spam", style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier.padding(start = 12.dp))
                    }
                }
                when {
                    loadingError != null -> Text(loadingError.orEmpty(), color = MaterialTheme.colorScheme.error)
                    options == null -> Text("Checking available actions…")
                    slot == NotSpamSlot.Checking && choices.isEmpty() -> {}
                    choices.isEmpty() && already.isNotEmpty() -> Text("Nothing else applies to this email.")
                    choices.isEmpty() -> Text("There are no report actions available for this email.")
                }
                for (choice in choices) {
                    val result = outcomes[choice.id]
                    val included = selection.isIncluded(choice.id)
                    val checked = selection.isChecked(choice.id)
                    val enabled = !busy && choice.id in usable && !included
                    Row(
                        Modifier.fillMaxWidth().toggleable(
                            value = checked,
                            enabled = enabled,
                            role = Role.Checkbox,
                            onValueChange = { on -> selected = if (on) selected + choice.id else selected - choice.id },
                        ).padding(vertical = 8.dp),
                        verticalAlignment = Alignment.Top,
                    ) {
                        Checkbox(checked, onCheckedChange = null, enabled = enabled)
                        Column(Modifier.padding(start = 10.dp)) {
                            Text(choice.title, style = MaterialTheme.typography.bodyMedium)
                            Text(
                                if (included) "Moving to Spam also removes ${emailReportScope(options?.threadSize ?: 1)} from the Inbox." else choice.description,
                                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                            )
                            if (result != null) {
                                Text(reportOutcomeText(result), style = MaterialTheme.typography.labelMedium,
                                    color = if (result.status == "done") MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.error)
                            }
                        }
                    }
                }
            }
        },
        confirmButton = {
            if (loadingError != null) {
                TextButton(onClick = { attempt++ }) { Text("Retry") }
            } else if (finished || (options != null && choices.isEmpty() && slot != NotSpamSlot.Checking)) {
                TextButton(onClick = onDismiss) { Text("Done") }
            } else {
                TextButton(
                    enabled = !busy && selection.actions.isNotEmpty(),
                    onClick = {
                        if (!busy && selection.actions.isNotEmpty()) {
                            busy = true
                            scope.launch {
                                try {
                                    val run = api.applyEmailReport(target, selection.actions, options?.unsubscribe?.method.orEmpty())
                                    val resolved = run.results.associateBy { it.action }.toMutableMap()
                                    for (id in selection.actions) {
                                        val result = resolved[id]
                                        if (result == null) {
                                            resolved[id] = EmailReportOutcome(id, "uncertain")
                                        } else if (result.status == "browser") {
                                            val opened = runCatching {
                                                result.openUrl.isNotBlank() &&
                                                    browser.open(result.openUrl, LinkOpenHow.InAppBrowser, inAppBrowser = true) == null
                                            }.getOrDefault(false)
                                            resolved[id] = if (opened) EmailReportOutcome(id, "done", "Finish on the unsubscribe page")
                                            else EmailReportOutcome(id, "uncertain", "Couldn’t open the unsubscribe page")
                                        }
                                    }
                                    selection.archiveOutcome(resolved["spam"])?.let { resolved[it.action] = it }
                                    outcomes = outcomes + resolved
                                    onApplied()
                                    when (val next = emailReportNext(outcomes, run.conversationLeftInbox)) {
                                        is EmailReportNext.Dismiss -> {
                                            val close = emailReportClosesView(next.leaveScreen, target.conversationId, viewConversationIds)
                                            UiState.notices.trySend(ScreenNotice(next.message, nowMillis(),
                                                leaving = target.conversationId.takeIf { close }))
                                            onDismiss()
                                            if (close) onCloseView()
                                        }
                                        EmailReportNext.Stay -> {}
                                    }
                                } catch (e: Exception) {
                                    e.rethrowCancellation()
                                    val unresolved = selection.actions.associateWith { EmailReportOutcome(it, "uncertain") }.toMutableMap()
                                    selection.archiveOutcome(unresolved["spam"])?.let { unresolved[it.action] = it }
                                    outcomes = outcomes + unresolved
                                } finally {
                                    selected = emptySet()
                                    busy = false
                                }
                            }
                        }
                    },
                ) { Text(if (busy) "Applying…" else "Apply") }
            }
        },
        dismissButton = {
            if (!finished && (options == null || choices.isNotEmpty() || loadingError != null)) {
                TextButton(onClick = onDismiss, enabled = !busy) { Text(if (outcomes.isEmpty()) "Cancel" else "Close") }
            }
        },
    )
}

private fun reportOutcomeText(outcome: EmailReportOutcome): String = when (outcome.status) {
    "done" -> outcome.detail.ifBlank { "Applied" }
    "failed" -> outcome.detail.ifBlank { "Couldn’t apply" }
    else -> outcome.detail.ifBlank { "Outcome unconfirmed. Check before trying again." }
}
