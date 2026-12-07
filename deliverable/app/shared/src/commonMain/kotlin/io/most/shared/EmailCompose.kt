package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.runtime.LaunchedEffect
import kotlinx.coroutines.delay
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Sending email (email.md): new emails, and Reply / Reply all to one email. The composer (owned by
// the composer UI) uses the API and the reply hook below; the dialog is the fallback where no
// composer takes email replies.

/** An email account a message can be sent from. */
@Serializable
data class EmailAccountOption(val id: String, val address: String = "") {
    internal fun senderLabel() = "$address · ${networkLabel(emailNetworkOf(id))}"
}

/** One email address of a person, with the account a new email to it goes from by default. */
@Serializable
data class EmailAddressOption(
    val address: String,
    val defaultAccountId: String = "",
    val defaultAccount: String = "",
    val accounts: List<EmailAccountOption> = emptyList(),
    val contactName: String = "",
    val contactAvatar: String = "",
) {
    internal val canCompose: Boolean get() = defaultAccountId.isNotBlank() && accounts.any { it.id == defaultAccountId }
}

/** The Send dropdown's "Email · <address>" entries for a person (views.md "Reply channel"). */
suspend fun Api.emailAddresses(personId: Long, profileId: String = ""): List<EmailAddressOption> =
    client.request("email.addresses", buildJsonObject {
        put("person_id", personId)
        if (profileId.isNotBlank()) put("profile_id", profileId)
    })

internal suspend fun Api.contactFieldEmailOption(personId: Long, profileId: String, address: String): EmailAddressOption? =
    client.request("person.detail_email", buildJsonObject {
        put("person_id", personId)
        put("profile_id", profileId)
        put("value", address)
    })

/** Sends a new email; [accountId] empty picks the default account for the first recipient. */
suspend fun Api.emailCompose(
    accountId: String, to: List<String>, cc: List<String>, subject: String, body: String, draftId: String = "",
    profileId: String? = null,
): Item =
    client.request("email.compose", buildJsonObject {
        if (accountId.isNotBlank()) put("account_id", accountId)
        if (draftId.isNotBlank()) put("draft_id", draftId)
        profileId?.let { put("profile_id", it) }
        put("to", JsonArray(to.map { JsonPrimitive(it) }))
        put("cc", JsonArray(cc.map { JsonPrimitive(it) }))
        put("subject", subject)
        put("body", body)
    })

/** Sends a Reply or Reply all to one email, with its threading headers. */
suspend fun Api.emailReply(itemId: Long, all: Boolean, body: String, profileId: String? = null): Item =
    client.request("email.compose", buildJsonObject {
        put("reply_to_item_id", itemId); put("reply_all", all); put("body", body)
        profileId?.let { put("profile_id", it) }
    })

/** What an email bubble's Reply or Reply all asks the composer to target. */
data class EmailReplyTarget(
    val itemId: Long,
    val conversationId: Long,
    val all: Boolean,
    /** Who the reply goes to, for the composer's context bar. */
    val label: String,
    val subject: String,
)

/**
 * The hook a composer provides so an email bubble's Reply and Reply all set its target (views.md
 * "Reply channel"). The composer then sends with [emailReply]. Without one, the bubble opens
 * [EmailComposeDialog].
 */
val LocalEmailReply = compositionLocalOf<((EmailReplyTarget) -> Unit)?> { null }

/**
 * A small email composer: a Reply / Reply all to [reply], or a new email (recipients, account and
 * subject). Sends only when the user taps Send.
 */
@Composable
fun EmailComposeDialog(
    api: Api,
    reply: EmailReplyTarget?,
    onDismiss: () -> Unit,
    initialTo: String = "",
    accounts: List<EmailAccountOption> = emptyList(),
    initialAccountId: String = "",
    /** A new-email draft to continue (email.md, Drafts). */
    draft: EmailDraft? = null,
    /** The typed-address flow rechecks its sending and draft accounts against this profile. */
    profileId: String? = null,
) {
    val sendProfileId = profileId ?: LocalProfiles.current?.scopeId
    var to by remember { mutableStateOf(draft?.to?.joinToString(", ") ?: initialTo) }
    var cc by remember { mutableStateOf(draft?.cc?.joinToString(", ") ?: "") }
    var subject by remember { mutableStateOf(draft?.subject ?: "") }
    // The body keeps its caret, so dictation adds at the cursor (views.md "Voice").
    var bodyValue by remember { mutableStateOf(androidx.compose.ui.text.input.TextFieldValue(draft?.body ?: "")) }
    val body = bodyValue.text
    val bodyVoice = remember {
        ComposerVoiceHost(
            draft = { bodyValue.text },
            cursor = { bodyValue.selection.max },
            setDraft = { bodyValue = androidx.compose.ui.text.input.TextFieldValue(it, androidx.compose.ui.text.TextRange(it.length)) },
            send = null,
        )
    }
    var accountId by remember { mutableStateOf(draft?.accountId ?: initialAccountId) }
    // A new email is kept as a draft as it is typed; the core saves it to Gmail after a pause.
    var draftId by remember { mutableStateOf(draft?.id ?: "") }
    var draftAccountId by remember { mutableStateOf(draft?.accountId ?: "") }
    if (reply == null) {
        LaunchedEffect(to, cc, subject, body) {
            if (draftId.isBlank() && body.isBlank() && subject.isBlank()) return@LaunchedEffect
            delay(800)
            try {
                val savingAccountId = if (profileId == null) accountId else draftAccountId.ifBlank { accountId }
                val saved = api.emailDraftSet(
                    EmailDraft(id = draftId, accountId = savingAccountId, to = splitAddresses(to),
                        cc = splitAddresses(cc), subject = subject, body = body),
                    profileId,
                )
                draftId = saved.id
                draftAccountId = saved.accountId
            } catch (e: Exception) {
                e.rethrowCancellation()
            }
        }
    }
    var accountMenu by remember { mutableStateOf(false) }
    var sending by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    fun split(s: String) = s.split(',', ';', ' ').map { it.trim() }.filter { it.isNotEmpty() }
    AlertDialog(
        onDismissRequest = { if (!sending) onDismiss() },
        title = { Text(if (reply == null) "New email" else if (reply.all) "Reply all" else "Reply") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState())) {
                if (reply != null) {
                    Text("To ${reply.label}", style = MaterialTheme.typography.bodySmall)
                    Text(reply.subject, style = MaterialTheme.typography.bodySmall)
                } else {
                    if (accounts.size > 1) {
                        TextButton(onClick = { accountMenu = true }) {
                            Text("From " + (accounts.firstOrNull { it.id == accountId }?.senderLabel() ?: accounts.first().senderLabel()))
                        }
                        DropdownMenu(expanded = accountMenu, onDismissRequest = { accountMenu = false }) {
                            for (a in accounts) DropdownMenuItem(leadingIcon = menuCheck(a.id == accountId), text = { Text(a.senderLabel()) }, onClick = { accountId = a.id; accountMenu = false })
                        }
                    } else if (profileId != null && accounts.size == 1) {
                        Text("From ${accounts.single().senderLabel()}", style = MaterialTheme.typography.bodySmall)
                    }
                    if (profileId != null && draftAccountId.isNotBlank() && draftAccountId != accountId) {
                        accounts.firstOrNull { it.id == draftAccountId }?.let {
                            Text("Draft saved in ${it.address}", style = MaterialTheme.typography.bodySmall)
                        }
                    }
                    OutlinedTextField(to, { to = it }, label = { Text("To") }, singleLine = true, modifier = Modifier.fillMaxWidth())
                    OutlinedTextField(cc, { cc = it }, label = { Text("Cc") }, singleLine = true, modifier = Modifier.fillMaxWidth())
                    OutlinedTextField(subject, { subject = it }, label = { Text("Subject") }, singleLine = true, modifier = Modifier.fillMaxWidth())
                }
                OutlinedTextField(bodyValue, { bodyValue = it }, label = { Text("Message") }, modifier = Modifier.fillMaxWidth().heightIn(min = 120.dp))
                // Dictation into the body only; the subject is never touched.
                DictationControl(api, bodyVoice, "Voice notes can't be sent by email")
                error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = {
            TextButton(enabled = !sending && body.isNotBlank() && (reply != null || split(to).isNotEmpty()), onClick = {
                sending = true
                scope.launch {
                    try {
                        if (reply != null) api.emailReply(reply.itemId, reply.all, body, sendProfileId)
                        else api.emailCompose(accountId, split(to), split(cc), subject, body, draftId, sendProfileId)
                        onDismiss()
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        error = e.message
                    }
                    sending = false
                }
            }) { Text(if (sending) "Sending…" else "Send") }
        },
        dismissButton = {
            Row {
                if (reply == null && draftId.isNotBlank()) {
                    TextButton(onClick = {
                        scope.launch { runCatching { api.emailDraftDelete(draftId) }; onDismiss() }
                    }, enabled = !sending) { Text("Discard") }
                }
                TextButton(onClick = onDismiss, enabled = !sending) { Text(if (reply == null) "Close" else "Cancel") }
            }
        },
    )
}
