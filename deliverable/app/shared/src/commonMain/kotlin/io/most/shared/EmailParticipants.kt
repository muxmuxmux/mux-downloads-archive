package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.produceState
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Email thread participants: the baseline, change points and roster (email.md "Thread participants").

@Serializable
internal data class EmailParticipantChange(
    val kind: String,
    val addr: String,
    val name: String = "",
    val self: Boolean = false,
    val role: String,
    val from: String = "",
)

@Serializable
internal data class EmailParticipantPoint(val restored: Boolean = false, val changes: List<EmailParticipantChange> = emptyList())

@Serializable
internal data class EmailRosterEntry(
    val addr: String,
    val name: String = "",
    val roles: List<String> = emptyList(),
    val self: Boolean = false,
    val baseline: Boolean = false,
    val contact: EmailHeaderContact? = null,
)

@Serializable
internal data class EmailThreadParticipants(
    @SerialName("first_item_id") val firstItemId: Long = 0,
    val points: Map<Long, EmailParticipantPoint> = emptyMap(),
    val roster: List<EmailRosterEntry> = emptyList(),
)

/** The participants of the email thread a channel shows, for its bubbles. */
internal data class EmailThreadScope(val conversationId: Long, val participants: EmailThreadParticipants)

internal val LocalEmailThreadParticipants = compositionLocalOf<EmailThreadScope?> { null }

internal suspend fun Api.emailThreadParticipants(conversationId: Long, profileId: String): EmailThreadParticipants =
    client.request("email.thread_participants", buildJsonObject {
        put("conversation_id", conversationId)
        put("profile_id", profileId)
    })

@Composable
internal fun rememberEmailThreadParticipants(api: Api, conversationId: Long?): EmailThreadScope? {
    val profiles = LocalProfiles.current
    val profileId = if (profiles == null || profiles.loaded) profiles?.scopeId ?: EverythingProfileId else null
    if (conversationId == null || profileId == null) return null
    val loaded by key(api, conversationId, profileId) {
        produceState<EmailThreadScope?>(null) {
            suspend fun load() {
                value = try {
                    EmailThreadScope(conversationId, api.emailThreadParticipants(conversationId, profileId))
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    null
                }
            }
            load()
            api.client.events.collect { event ->
                val type = event.type()
                if (type in setOf("profiles.changed", "graph.changed", "people.changed") ||
                    (type in setOf("item.added", "item.changed", "item.removed") && event.long("conversation_id") == conversationId)) load()
            }
        }
    }
    return loaded
}

internal fun emailRoleLabel(role: String): String = when (role) {
    "from" -> "From"
    "to" -> "To"
    "cc" -> "Cc"
    "bcc" -> "Bcc"
    else -> role.replaceFirstChar { it.uppercase() }
}

/** What a bubble's header lists about participants. */
internal sealed interface EmailParticipantsShown {
    /** Every participant of the message: outside a thread, or on the thread's first bubble. */
    data object Full : EmailParticipantsShown
    /** Only the difference from the baseline, on the first bubble where the participants change. */
    data class Changes(val point: EmailParticipantPoint) : EmailParticipantsShown
    /** Nothing: the participants are the same as on the previous message. */
    data object Unchanged : EmailParticipantsShown
}

internal fun emailParticipantsShown(item: Item, thread: EmailThreadScope?): EmailParticipantsShown {
    val participants = thread?.takeIf { it.conversationId == item.conversationId }?.participants
    if (participants == null || participants.firstItemId == 0L || participants.firstItemId == item.id) return EmailParticipantsShown.Full
    return participants.points[item.id]?.let { EmailParticipantsShown.Changes(it) } ?: EmailParticipantsShown.Unchanged
}

private fun EmailParticipantChange.who(contacts: Map<String, EmailHeaderContact>): String =
    if (self) "You" else contacts[addr.trim().lowercase()]?.name?.takeIf { it.isNotBlank() } ?: name.ifBlank { addr }

/** The chip text of one change: "+ Carol (Cc)", "Bob (To) removed", "Bob: To → Cc". */
internal fun emailChangeLabel(change: EmailParticipantChange, contacts: Map<String, EmailHeaderContact> = emptyMap()): String {
    val who = change.who(contacts)
    return when (change.kind) {
        "added" -> "+ $who (${emailRoleLabel(change.role)})"
        "removed" -> "$who (${emailRoleLabel(change.role)}) removed"
        "moved" -> "$who: ${emailRoleLabel(change.from)} → ${emailRoleLabel(change.role)}"
        else -> who
    }
}

/** The labels of a point's chips, in order. */
internal fun emailChangeLabels(point: EmailParticipantPoint, contacts: Map<String, EmailHeaderContact> = emptyMap()): List<String> =
    if (point.restored || point.changes.isEmpty()) listOf("Original participants")
    else point.changes.map { emailChangeLabel(it, contacts) }

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun EmailParticipantChanges(
    point: EmailParticipantPoint,
    contacts: Map<String, EmailHeaderContact>,
    onOpen: (EmailParticipantChange) -> Unit,
) {
    FlowRow(Modifier.padding(top = 2.dp), horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        if (point.restored || point.changes.isEmpty()) {
            ParticipantChip("Original participants", Modifier)
            return@FlowRow
        }
        for (change in point.changes) {
            val label = emailChangeLabel(change, contacts)
            val modifier = Modifier.clickable(onClickLabel = "Show email addresses") { onOpen(change) }
                .semantics { contentDescription = label }
            if (change.kind == "removed") {
                val text = buildAnnotatedString {
                    withStyle(SpanStyle(textDecoration = TextDecoration.LineThrough)) {
                        append("${change.who(contacts)} (${emailRoleLabel(change.role)})")
                    }
                    append(" removed")
                }
                Row(modifier.chipBackground(MaterialTheme.colorScheme.errorContainer)) {
                    Text(text, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onErrorContainer)
                }
            } else {
                ParticipantChip(label, modifier)
            }
        }
    }
}

@Composable
private fun ParticipantChip(label: String, modifier: Modifier) {
    Row(modifier.chipBackground(MaterialTheme.colorScheme.secondaryContainer)) {
        Text(label, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSecondaryContainer)
    }
}

private fun Modifier.chipBackground(color: androidx.compose.ui.graphics.Color) =
    clip(RoundedCornerShape(8.dp)).background(color).padding(horizontal = 6.dp, vertical = 2.dp)
