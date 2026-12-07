package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.FilterChip
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Approval settings (mux-ai.md "Approval settings", mcp-server.md "Approval settings"): for each
// action group, Allow, Ask or Never. Reading, Mux-only changes and phone tools are allowed by
// default; anything that reaches other people or providers asks.

/** An action group with its label and what it covers. */
data class ApprovalGroup(val id: String, val label: String, val covers: String)

val approvalGroups = listOf(
    ApprovalGroup("read", "Read", "Search and read chats, messages, mail, People, calendars and stories"),
    ApprovalGroup("local", "Mux-only changes", "Drafts, archive, reminders and saved Blast audiences: changes inside mux that send nothing"),
    ApprovalGroup("send", "Send messages and replies", "Messages, email, Blast sends and feedback reports"),
    ApprovalGroup("organize", "Reactions and edits", "Reactions and edits of your own messages on the network"),
    ApprovalGroup("contacts", "Contacts", "Creating, editing and merging contacts"),
    ApprovalGroup("delete", "Delete", "Deleting messages, drafts, contacts or chats"),
    ApprovalGroup("calendar", "Calendar changes", "Creating and changing events"),
    ApprovalGroup("phone", "Phone tools", "Location, clipboard, camera, photos, flashlight, Clock and speech"),
    ApprovalGroup("settings", "Settings and accounts", "Rules and other settings changes"),
)

/** The label of a group ID, for cards. */
fun approvalGroupLabel(id: String): String = approvalGroups.firstOrNull { it.id == id }?.label ?: id

/** A group's default: reading, Mux-only changes and phone tools are allowed; anything that reaches others asks. */
fun defaultApprovalDecision(group: String): String = if (group in setOf("read", "local", "phone")) "allow" else "ask"

/** The decisions in display order with their labels. */
val approvalDecisions = listOf("allow" to "Allow", "ask" to "Ask", "never" to "Never")

/** The effective decision of [group] in [policy]. */
fun approvalDecision(policy: Map<String, String>, group: String): String =
    policy[group]?.takeIf { d -> approvalDecisions.any { it.first == d } } ?: defaultApprovalDecision(group)

/** The "Always allow …" label of a card for [group]; null when the group is unknown. */
fun alwaysAllowLabel(group: String): String? =
    approvalGroups.firstOrNull { it.id == group }?.let { "Always allow ${it.label.replaceFirstChar { c -> c.lowercase() }}" }

@Serializable
data class ApprovalPolicyView(val policy: Map<String, String> = emptyMap())

suspend fun Api.approvalPolicy(): ApprovalPolicyView = client.request("approval.policy.get")

suspend fun Api.setApprovalDecision(group: String, decision: String): ApprovalPolicyView =
    client.request("approval.policy.set", buildJsonObject { put("group", group); put("decision", decision) })

/** One group's row: its label, what it covers, and Allow / Ask / Never. */
@Composable
fun ApprovalPolicyRow(group: ApprovalGroup, decision: String, onChange: (String) -> Unit) {
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp)) {
        Text(group.label)
        Text(group.covers, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            for ((d, label) in approvalDecisions) FilterChip(selected = decision == d, onClick = { onChange(d) }, label = { Text(label) })
        }
    }
}

/** The editor for [groups] of [policy]. */
@Composable
fun ApprovalPolicyEditor(policy: Map<String, String>, groups: List<ApprovalGroup> = approvalGroups, onChange: (String, String) -> Unit) {
    Column(Modifier.fillMaxWidth()) {
        for (g in groups) ApprovalPolicyRow(g, approvalDecision(policy, g.id)) { onChange(g.id, it) }
    }
}

/** The mux assistant's approval settings, in the mux profile's Approvals (mux-ai.md "Profile"). */
@Composable
fun AssistantApprovalSettings(api: Api) {
    var view by remember { mutableStateOf(ApprovalPolicyView()) }
    val policy = view.policy
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api) {
        runCatching { view = api.approvalPolicy() }.onFailure { error = it.message }
        api.client.events.collect { e ->
            if (e.type() == "approval.policy.changed") runCatching { view = api.approvalPolicy() }
        }
    }
    Column(Modifier.fillMaxWidth()) {
        Text("What mux may do without asking", style = MaterialTheme.typography.titleSmall,
            modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp))
        Text("Allow runs the action at once, Ask shows a card, Never blocks it. Every action is still recorded.",
            style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(horizontal = 16.dp))
        ApprovalPolicyEditor(policy) { group, decision ->
            scope.launch {
                runCatching { api.setApprovalDecision(group, decision) }
                    .onSuccess { view = view.copy(policy = it.policy); error = null }.onFailure { error = it.message }
            }
        }
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(horizontal = 16.dp)) }
    }
}
