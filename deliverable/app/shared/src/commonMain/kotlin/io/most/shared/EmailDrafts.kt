package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.State
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// New-email drafts synced with Gmail (email.md, Drafts): listed in the hub's Drafts view.

@Serializable
data class EmailDraft(
    val id: String = "",
    val accountId: String = "",
    val to: List<String> = emptyList(),
    val cc: List<String> = emptyList(),
    val subject: String = "",
    val body: String = "",
    val updatedTs: Long = 0,
)

fun splitAddresses(s: String): List<String> = s.split(',', ';', ' ').map { it.trim() }.filter { it.isNotEmpty() }

suspend fun Api.emailDrafts(profileId: String? = null): List<EmailDraft> =
    client.request("email.drafts", buildJsonObject { profileId?.let { put("profile_id", it) } })

suspend fun Api.emailDraftSet(d: EmailDraft, profileId: String? = null): EmailDraft =
    client.request("email.draft.set", buildJsonObject {
        if (d.id.isNotBlank()) put("id", d.id)
        if (d.accountId.isNotBlank()) put("account_id", d.accountId)
        profileId?.let { put("profile_id", it) }
        put("to", JsonArray(d.to.map { JsonPrimitive(it) }))
        put("cc", JsonArray(d.cc.map { JsonPrimitive(it) }))
        put("subject", d.subject)
        put("body", d.body)
    })

suspend fun Api.emailDraftDelete(id: String, profileId: String? = null) {
    client.call("email.draft.delete", buildJsonObject {
        put("id", id)
        profileId?.let { put("profile_id", it) }
    })
}

/** The new-email drafts, kept current from the core's events. */
@Composable
fun rememberEmailDrafts(api: Api): State<List<EmailDraft>> = produceState(emptyList(), api) {
    suspend fun load() {
        value = try { api.emailDrafts() } catch (e: Exception) { e.rethrowCancellation(); emptyList() }
    }
    load()
    api.client.events.collect { if (it.type() == "email.drafts.changed" || it.type() == "core.ready") load() }
}

/** The hub's rows for new-email drafts while Drafts is selected; a tap continues the draft. */
@Composable
fun EmailDraftRows(api: Api, drafts: List<EmailDraft>) {
    var open by remember { mutableStateOf<EmailDraft?>(null) }
    open?.let { d -> EmailComposeDialog(api, reply = null, onDismiss = { open = null }, draft = d) }
    LaunchedEffect(drafts) { if (open != null && drafts.none { it.id == open?.id }) open = null }
    for (d in drafts) {
        Column(Modifier.fillMaxWidth().clickable { open = d }.padding(horizontal = 16.dp, vertical = 10.dp)) {
            Text(d.subject.ifBlank { "(no subject)" }, fontWeight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text("To " + d.to.joinToString(", ").ifBlank { "nobody yet" }, style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text("Draft: " + d.body.lineSequence().firstOrNull().orEmpty(), style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.error, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        HorizontalDivider()
    }
}
