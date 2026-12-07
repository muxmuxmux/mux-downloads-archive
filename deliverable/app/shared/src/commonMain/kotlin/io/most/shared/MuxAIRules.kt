package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.PrimaryTabRow
import androidx.compose.material3.Switch
import androidx.compose.material3.Tab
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
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put
import kotlin.time.ExperimentalTime
import kotlin.time.Instant

// The mux assistant rules (mux-ai.md "Rules list and run log"): the list with its state, next eligible match,
// last outcome, trigger and action; pause, resume, delete, pause all, approve a revision; the run
// log. Rules live only on the device that created them.

/** Core sends rules and run log rows with Go's field names, not snake case. */
private val RulesJson = Json { ignoreUnknownKeys = true; coerceInputValues = true; explicitNulls = false }

@Serializable
data class MuxAIRuleGroup(
    @SerialName("window_seconds") val windowSeconds: Int = 0,
    @SerialName("group_by") val groupBy: String = "",
)

@Serializable
data class MuxAIRuleDraft(val body: String = "")

@Serializable
data class MuxAIRuleTurn(
    @SerialName("account_id") val accountId: String = "",
    val prompt: String = "",
    @SerialName("max_calls") val maxCalls: Int = 0,
    @SerialName("max_tokens") val maxTokens: Int = 0,
    /** The user's own message that asked for the rule; Core stores it, the model never writes it. */
    @SerialName("user_request") val userRequest: String = "",
    @SerialName("auto_send") val autoSend: Boolean = false,
)

@Serializable
data class MuxAIRuleAction(
    @SerialName("group_notifications") val group: MuxAIRuleGroup? = null,
    @SerialName("draft_on_match") val draft: MuxAIRuleDraft? = null,
    @SerialName("background_turn") val turn: MuxAIRuleTurn? = null,
)

@Serializable
data class MuxAIRuleLimits(
    @SerialName("daily_runs") val dailyRuns: Int = 0,
    @SerialName("cooldown_seconds") val cooldownSeconds: Int = 0,
)

@Serializable
data class MuxAIRuleSpec(
    val events: List<String> = emptyList(),
    val accounts: List<String> = emptyList(),
    @SerialName("when") val condition: JsonElement? = null,
    val actions: List<MuxAIRuleAction> = emptyList(),
    val limits: MuxAIRuleLimits = MuxAIRuleLimits(),
    @SerialName("one_shot") val oneShot: Boolean = false,
    @SerialName("expires_at") val expiresAt: String? = null,
)

/** One row of the Rules list. */
@Serializable
data class MuxAIRule(
    @SerialName("ID") val id: String = "",
    @SerialName("Revision") val revision: Int = 0,
    @SerialName("Profile") val profile: String = "",
    @SerialName("State") val state: String = "",
    @SerialName("Spec") val spec: MuxAIRuleSpec = MuxAIRuleSpec(),
    @SerialName("NextEligible") val nextEligible: String = "",
    @SerialName("LastOutcome") val lastOutcome: String = "",
    @SerialName("LastRun") val lastRun: String = "",
    /** The state to show: the stored state, or expired or needs_approval. */
    @SerialName("Display") val display: String = "",
    /** The approval hash of the current revision. */
    @SerialName("Hash") val hash: String = "",
    /** Whether the user's request for the rule asks mux to send, so Sends automatically may be on. */
    @SerialName("MaySend") val maySend: Boolean = false,
    /** Whether the rule's runs send by themselves now. */
    @SerialName("AutoSend") val autoSend: Boolean = false,
) {
    val awaitingApproval: Boolean get() = display == "awaiting_approval" || display == "needs_approval"
}

/** One run log row: references only, never message text. */
@Serializable
data class MuxAIRunLogEntry(
    @SerialName("ID") val id: Long = 0,
    @SerialName("Time") val time: String = "",
    @SerialName("RuleID") val ruleId: String = "",
    @SerialName("Revision") val revision: Int = 0,
    @SerialName("EventRef") val eventRef: String = "",
    @SerialName("Action") val action: String = "",
    @SerialName("Decision") val decision: String = "",
    @SerialName("Status") val status: String = "",
    @SerialName("Reason") val reason: String = "",
    @SerialName("Provider") val provider: String = "",
    @SerialName("Model") val model: String = "",
    @SerialName("Tokens") val tokens: Int = 0,
)

fun parseMuxAIRules(el: JsonElement): List<MuxAIRule> = RulesJson.decodeFromJsonElement(el)
fun parseMuxAIRunLog(el: JsonElement): List<MuxAIRunLogEntry> = RulesJson.decodeFromJsonElement(el)

private fun rulesParams(profileId: String?, extra: kotlinx.serialization.json.JsonObjectBuilder.() -> Unit = {}) = buildJsonObject {
    profileId?.let { put("profile_id", it) }
    extra()
}

suspend fun Api.muxAIRules(profileId: String?): List<MuxAIRule> =
    parseMuxAIRules(client.call("muxai.rules.list", rulesParams(profileId)))
suspend fun Api.muxAIRunLog(profileId: String?, limit: Int = 200): List<MuxAIRunLogEntry> =
    parseMuxAIRunLog(client.call("muxai.rules.log", rulesParams(profileId) { put("limit", limit) }))
suspend fun Api.muxAIRulesPaused(profileId: String?): Boolean =
    ((client.call("muxai.rules.paused", rulesParams(profileId)) as? JsonObject)?.get("paused") as? kotlinx.serialization.json.JsonPrimitive)
        ?.content == "true"
suspend fun Api.muxAIRulePause(id: String) { client.call("muxai.rules.pause", buildJsonObject { put("id", id) }) }
suspend fun Api.muxAIRuleResume(id: String) { client.call("muxai.rules.resume", buildJsonObject { put("id", id) }) }
suspend fun Api.muxAIRuleDelete(id: String) { client.call("muxai.rules.delete", buildJsonObject { put("id", id) }) }
suspend fun Api.muxAIRulesPauseAll(profileId: String?, paused: Boolean) {
    client.call("muxai.rules.pause_all", rulesParams(profileId) { put("paused", paused) })
}
/** The rule's Sends automatically switch; it applies at once, without a new approval. */
suspend fun Api.muxAIRuleSetAutoSend(id: String, on: Boolean) {
    client.call("muxai.rules.auto_send", buildJsonObject { put("id", id); put("on", on) })
}

/** The badge on a rule that sends by itself (mux-ai.md "Sending from background turns"). */
const val MuxAIRuleAutoSendBadge = "Sends automatically"

/** The one line under the Sends automatically switch, naming where it may send. */
const val MuxAIRuleAutoSendExplanation =
    "Replies by itself in the chat that started the rule, on SMS/RCS, Signal, Telegram, WhatsApp, Messenger and email. " +
        "Other networks and Incognito chats wait for your tap."

/** The badge to show on a rule, or null. */
fun muxAIRuleBadge(r: MuxAIRule): String? = if (r.autoSend) MuxAIRuleAutoSendBadge else null

/** Whether a rule shows the Sends automatically switch: only when the user's words asked to send. */
fun muxAIRuleShowsAutoSendSwitch(r: MuxAIRule): Boolean = r.maySend

suspend fun Api.muxAIRuleApprove(rule: MuxAIRule) {
    client.call("muxai.rules.approve", buildJsonObject {
        put("id", rule.id); put("revision", rule.revision); put("approval_hash", rule.hash)
    })
}

/** Go's time as Unix milliseconds; null for the zero time or an unreadable value. */
@OptIn(ExperimentalTime::class)
fun goTimeMillis(s: String?): Long? {
    if (s.isNullOrBlank() || s.startsWith("0001-01-01")) return null
    return runCatching { Instant.parse(s).toEpochMilliseconds() }.getOrNull()
}

fun muxAIRuleStateLabel(display: String): String = when (display) {
    "enabled" -> "On"
    "paused" -> "Paused"
    "awaiting_approval" -> "Waiting for your approval"
    "needs_approval" -> "Needs your approval again"
    "expired" -> "Expired"
    "completed" -> "Done"
    else -> display
}

/** The rule's trigger in words: the event, the exact accounts and how many conditions. */
fun muxAIRuleTrigger(spec: MuxAIRuleSpec, accountLabel: (String) -> String = { it }): String {
    val events = spec.events.map {
        when (it) {
            "incoming_mail" -> "new mail"
            "incoming_message" -> "new message"
            else -> it
        }
    }.ifEmpty { listOf("new item") }.joinToString(" or ")
    val accounts = spec.accounts.map(accountLabel).filter { it.isNotBlank() }
    val on = if (accounts.isEmpty()) "" else " on " + accounts.joinToString(", ")
    val conditions = spec.condition?.let { " matching its conditions" }.orEmpty()
    return events.replaceFirstChar { it.uppercase() } + on + conditions + if (spec.oneShot) " (once)" else ""
}

/** The rule's actions in words. */
fun muxAIRuleAction(spec: MuxAIRuleSpec, accountLabel: (String) -> String = { it }): String =
    spec.actions.mapNotNull { a ->
        when {
            a.group != null -> "Group notifications by " + (if (a.group.groupBy == "conversation") "conversation" else "account") +
                (if (a.group.windowSeconds > 0) " over ${durationLabel(a.group.windowSeconds)}" else "")
            a.draft != null -> "Draft on match"
            a.turn != null -> "Background AI turn" + accountLabel(a.turn.accountId).takeIf { it.isNotBlank() }?.let { " with $it" }.orEmpty()
            else -> null
        }
    }.joinToString("; ").ifBlank { "No action" }

private fun durationLabel(seconds: Int): String = when {
    seconds % 3600 == 0 -> "${seconds / 3600} h"
    seconds % 60 == 0 -> "${seconds / 60} min"
    else -> "$seconds s"
}

fun muxAIRunLogLine(e: MuxAIRunLogEntry): String = listOf(
    e.action.replace('_', ' '),
    e.decision.replace('_', ' '),
    e.status,
    e.reason,
    listOf(e.provider, e.model).filter { it.isNotBlank() }.joinToString(" · "),
    if (e.tokens > 0) "${e.tokens} tokens" else "",
).filter { it.isNotBlank() }.joinToString(" · ")

private enum class RulesTab(val title: String) { Rules("Rules"), Log("Run log") }

/** The rule list and run log in Settings → Mux AI. [titled] adds its own heading. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun MuxAIRulesPanel(api: Api, profileId: String?, modifier: Modifier = Modifier, titled: Boolean = true) {
    val scope = rememberCoroutineScope()
    var tab by remember { mutableStateOf(RulesTab.Rules) }
    var rules by remember { mutableStateOf<List<MuxAIRule>?>(null) }
    var log by remember { mutableStateOf<List<MuxAIRunLogEntry>?>(null) }
    var allPaused by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    var deleting by remember { mutableStateOf<MuxAIRule?>(null) }
    var editing by remember { mutableStateOf<MuxAIRule?>(null) }
    var testing by remember { mutableStateOf<MuxAIRule?>(null) }
    val accounts = LocalAccounts.current
    val label: (String) -> String = { id -> accountLabel(accounts, id) ?: id }

    suspend fun load() {
        try {
            rules = api.muxAIRules(profileId)
            allPaused = api.muxAIRulesPaused(profileId)
            log = api.muxAIRunLog(profileId)
            error = null
        } catch (e: Exception) {
            e.rethrowCancellation(); error = e.message
        }
    }
    LaunchedEffect(api, profileId) { load() }
    fun act(block: suspend () -> Unit) = scope.launch {
        try { block() } catch (e: Exception) { e.rethrowCancellation(); error = e.message; return@launch }
        load()
    }

    Column(modifier.fillMaxWidth()) {
        if (titled) Text("Rules", style = MaterialTheme.typography.titleLarge, modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp))
        Text("Rules and their run log are kept only on this device. They are not synced, backed up or exported.",
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.padding(horizontal = 16.dp))
        PrimaryTabRow(selectedTabIndex = tab.ordinal, modifier = Modifier.padding(top = 8.dp)) {
            for (t in RulesTab.entries) Tab(selected = tab == t, onClick = { tab = t }, text = { Text(t.title) })
        }
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall,
            modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp)) }
        when (tab) {
            RulesTab.Rules -> {
                Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text("Pause all rules", modifier = Modifier.weight(1f))
                    Switch(checked = allPaused, onCheckedChange = { on -> act { api.muxAIRulesPauseAll(profileId, on) } })
                }
                HorizontalDivider()
                val list = rules
                when {
                    list == null -> Text("Loading…", modifier = Modifier.padding(16.dp))
                    list.isEmpty() -> Text("No rules yet. Ask mux in its chat to make one.", modifier = Modifier.padding(16.dp),
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                    else -> LazyColumn(Modifier.heightIn(max = 560.dp)) {
                        items(list, key = { it.id }) { r ->
                            RuleRow(r, label, onPause = { act { api.muxAIRulePause(r.id) } },
                                onAutoSend = { on -> act { api.muxAIRuleSetAutoSend(r.id, on) } },
                                onResume = { act { api.muxAIRuleResume(r.id) } },
                                onApprove = { act { api.muxAIRuleApprove(r) } },
                                onDelete = { deleting = r }, onEdit = { editing = r }, onTest = { testing = r })
                            HorizontalDivider()
                        }
                    }
                }
            }
            RulesTab.Log -> {
                Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text("Kept for 7 days or 1,000 entries.", style = MaterialTheme.typography.bodySmall, modifier = Modifier.weight(1f))
                    TextButton(enabled = !log.isNullOrEmpty(), onClick = { act { api.muxAIRulesClearLog(profileId) } }) { Text("Clear") }
                }
                val entries = log
                when {
                    entries == null -> Text("Loading…", modifier = Modifier.padding(16.dp))
                    entries.isEmpty() -> Text("No runs yet.", modifier = Modifier.padding(16.dp),
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                    else -> LazyColumn(Modifier.heightIn(max = 560.dp)) {
                        items(entries, key = { it.id }) { e ->
                            Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp)) {
                                Text(listOfNotNull(goTimeMillis(e.time)?.let { friendlyTime(it) }, "Rule ${e.ruleId} r${e.revision}")
                                    .joinToString(" · "), style = MaterialTheme.typography.labelMedium)
                                Text(muxAIRunLogLine(e), style = MaterialTheme.typography.bodySmall)
                            }
                        }
                    }
                }
            }
        }
    }
    editing?.let { r -> RuleEditDialog(api, profileId, r, onDone = { editing = null; scope.launch { load() } }) }
    testing?.let { r -> RuleTestDialog(api, r, onDone = { testing = null }) }
    deleting?.let { r ->
        AlertDialog(onDismissRequest = { deleting = null },
            title = { Text("Delete this rule?") },
            text = { Text(muxAIRuleTrigger(r.spec, label) + " → " + muxAIRuleAction(r.spec, label)) },
            confirmButton = { TextButton(onClick = { deleting = null; act { api.muxAIRuleDelete(r.id) } }) { Text("Delete") } },
            dismissButton = { TextButton(onClick = { deleting = null }) { Text("Cancel") } })
    }
}

/** Each rule's spec exactly as Core sent it, so an edit changes only the fields the user touched. */
suspend fun Api.muxAIRuleRawSpecs(profileId: String?): Map<String, JsonObject> =
    ((client.call("muxai.rules.list", rulesParams(profileId)) as? JsonArray) ?: JsonArray(emptyList()))
        .mapNotNull { it as? JsonObject }
        .mapNotNull { o -> ((o["ID"] as? JsonPrimitive)?.content ?: return@mapNotNull null) to (o["Spec"] as? JsonObject ?: return@mapNotNull null) }
        .toMap()

/** The user's edit: a new revision that does not run until approved (mux-ai.md "Rules list"). */
suspend fun Api.muxAIRuleEdit(id: String, spec: JsonObject) {
    client.call("muxai.rules.edit", buildJsonObject { put("id", id); put("spec", spec) })
}

/** Tests a rule against a synthetic incoming item, without acting. */
suspend fun Api.muxAIRulePreview(id: String, type: String, accountId: String, senderAddress: String): Boolean {
    val r = client.call("muxai.rules.preview", buildJsonObject {
        put("id", id)
        put("event", buildJsonObject {
            put("type", type); put("account_id", accountId); put("sender_address", senderAddress); put("sender_provider_id", senderAddress)
        })
    }) as? JsonObject
    return (r?.get("matches") as? JsonPrimitive)?.content == "true"
}

/** Applies the editable fields to a raw spec: the draft body, the background prompt and the daily runs. */
fun editMuxAIRuleSpec(raw: JsonObject, draftBody: String?, prompt: String?, dailyRuns: Int?): JsonObject {
    val actions = (raw["actions"] as? JsonArray)?.map { a ->
        val o = a as? JsonObject ?: return@map a
        JsonObject(o.mapValues { (k, v) ->
            val inner = v as? JsonObject
            when {
                k == "draft_on_match" && inner != null && draftBody != null -> JsonObject(inner + ("body" to JsonPrimitive(draftBody)))
                k == "background_turn" && inner != null && prompt != null -> JsonObject(inner + ("prompt" to JsonPrimitive(prompt)))
                else -> v
            }
        })
    }
    val out = raw.toMutableMap()
    if (actions != null) out["actions"] = JsonArray(actions)
    if (dailyRuns != null) {
        val limits = (raw["limits"] as? JsonObject) ?: JsonObject(emptyMap())
        out["limits"] = JsonObject(limits + ("daily_runs" to JsonPrimitive(dailyRuns)))
    }
    return JsonObject(out)
}

suspend fun Api.muxAIRulesClearLog(profileId: String?) { client.call("muxai.rules.clear_log", rulesParams(profileId)) }

@Composable
private fun RuleRow(
    r: MuxAIRule, label: (String) -> String,
    onAutoSend: (Boolean) -> Unit,
    onPause: () -> Unit, onResume: () -> Unit, onApprove: () -> Unit, onDelete: () -> Unit,
    onEdit: () -> Unit, onTest: () -> Unit,
) {
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(muxAIRuleTrigger(r.spec, label), fontWeight = FontWeight.SemiBold, modifier = Modifier.weight(1f))
            Spacer(Modifier.width(8.dp))
            Text(muxAIRuleStateLabel(r.display), style = MaterialTheme.typography.labelMedium,
                color = if (r.awaitingApproval) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Text(muxAIRuleAction(r.spec, label), style = MaterialTheme.typography.bodyMedium)
        muxAIRuleBadge(r)?.let { badge ->
            Text(badge, style = MaterialTheme.typography.labelMedium, fontWeight = FontWeight.SemiBold,
                color = MaterialTheme.colorScheme.primary)
        }
        if (muxAIRuleShowsAutoSendSwitch(r)) {
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Text(MuxAIRuleAutoSendBadge, style = MaterialTheme.typography.bodyMedium)
                    Text(MuxAIRuleAutoSendExplanation, style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                Spacer(Modifier.width(8.dp))
                Switch(checked = r.autoSend, onCheckedChange = onAutoSend)
            }
        }
        val next = goTimeMillis(r.nextEligible)
        Text(listOfNotNull(
            if (r.display == "enabled") "Next match: " + (next?.let { friendlyTime(it) } ?: "now") else null,
            r.lastOutcome.takeIf { it.isNotBlank() }?.let { o ->
                "Last: " + o.replace('_', ' ') + (goTimeMillis(r.lastRun)?.let { " · " + friendlyTime(it) }.orEmpty())
            },
            r.spec.expiresAt?.let(::goTimeMillis)?.let { "Expires " + friendlyTime(it) },
            "Revision ${r.revision}",
        ).joinToString(" · "), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            if (r.awaitingApproval && r.hash.isNotBlank()) Button(onClick = onApprove) { Text("Approve revision ${r.revision}") }
            when (r.display) {
                "enabled" -> OutlinedButton(onClick = onPause) { Text("Pause") }
                "paused" -> OutlinedButton(onClick = onResume) { Text("Resume") }
            }
            TextButton(onClick = onEdit) { Text("Edit") }
            TextButton(onClick = onTest) { Text("Test") }
            TextButton(onClick = onDelete) { Text("Delete") }
        }
    }
}

/** Edits a rule's draft text, AI prompt and daily runs. Saving creates a revision to approve. */
@Composable
private fun RuleEditDialog(api: Api, profileId: String?, r: MuxAIRule, onDone: () -> Unit) {
    val scope = rememberCoroutineScope()
    val draft = r.spec.actions.firstNotNullOfOrNull { it.draft }
    val turn = r.spec.actions.firstNotNullOfOrNull { it.turn }
    var body by remember { mutableStateOf(draft?.body.orEmpty()) }
    var prompt by remember { mutableStateOf(turn?.prompt.orEmpty()) }
    var runs by remember { mutableStateOf(r.spec.limits.dailyRuns.takeIf { it > 0 }?.toString().orEmpty()) }
    var error by remember { mutableStateOf<String?>(null) }
    AlertDialog(onDismissRequest = onDone,
        title = { Text("Edit rule") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text("Saving creates a new revision. The rule does not run until you approve it.",
                    style = MaterialTheme.typography.bodySmall)
                if (draft != null) OutlinedTextField(body, { body = it }, label = { Text("Draft text") })
                if (turn != null) OutlinedTextField(prompt, { prompt = it }, label = { Text("Instruction for mux") })
                OutlinedTextField(runs, { runs = it.filter(Char::isDigit) }, label = { Text("Runs per day") }, singleLine = true)
                error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
            }
        },
        confirmButton = {
            TextButton(onClick = {
                scope.launch {
                    try {
                        val raw = api.muxAIRuleRawSpecs(profileId)[r.id] ?: error("This rule is gone")
                        api.muxAIRuleEdit(r.id, editMuxAIRuleSpec(raw, draft?.let { body }, turn?.let { prompt }, runs.toIntOrNull()))
                        onDone()
                    } catch (e: Exception) {
                        e.rethrowCancellation(); error = e.message
                    }
                }
            }) { Text("Save") }
        },
        dismissButton = { TextButton(onClick = onDone) { Text("Cancel") } })
}

/** Tests a rule against a made-up incoming item. Nothing is claimed, logged or done. */
@Composable
private fun RuleTestDialog(api: Api, r: MuxAIRule, onDone: () -> Unit) {
    val scope = rememberCoroutineScope()
    var sender by remember { mutableStateOf("") }
    var account by remember { mutableStateOf(r.spec.accounts.firstOrNull().orEmpty()) }
    var result by remember { mutableStateOf<String?>(null) }
    val type = r.spec.events.firstOrNull() ?: "incoming_mail"
    AlertDialog(onDismissRequest = onDone,
        title = { Text("Test rule") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text("Checks whether a made-up item would match. Nothing is sent, drafted or logged.",
                    style = MaterialTheme.typography.bodySmall)
                OutlinedTextField(sender, { sender = it }, label = { Text("Sender address or ID") }, singleLine = true)
                OutlinedTextField(account, { account = it }, label = { Text("Account") }, singleLine = true)
                result?.let { Text(it, fontWeight = FontWeight.SemiBold) }
            }
        },
        confirmButton = {
            TextButton(onClick = {
                scope.launch {
                    result = try {
                        if (api.muxAIRulePreview(r.id, type, account, sender.trim())) "It would match." else "It would not match."
                    } catch (e: Exception) {
                        e.rethrowCancellation(); e.message
                    }
                }
            }) { Text("Test") }
        },
        dismissButton = { TextButton(onClick = onDone) { Text("Close") } })
}
