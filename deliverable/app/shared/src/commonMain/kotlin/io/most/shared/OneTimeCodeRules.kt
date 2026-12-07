package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

// Not a code rules and recent detections (views.md "One-time codes").
// The code itself is never logged.

/** One Not a code rule the user may add for a message: "This sender (no-reply@example.com)". */
@Serializable
data class OtpChoice(val kind: String = "", val value: String = "", val label: String = "")

/** A stored Not a code rule. */
@Serializable
data class OtpRule(val id: Long = 0, val kind: String = "", val value: String = "", val label: String = "", val createdTs: Long = 0)

/** A code that was offered, with only a masked code. */
@Serializable
data class OtpDetection(
    val id: Long = 0, val itemId: Long = 0, val conversationId: Long = 0, val network: String = "",
    val sender: String = "", val senderName: String = "", val subject: String = "", val masked: String = "",
    val why: String = "", val score: Int = 0, val ts: Long = 0,
)

/** The existing explanation API also supplies the choices and any rule already matching this item. */
@Serializable
internal data class OtpCorrectionOptions(val ruled: OtpRule? = null, val choices: List<OtpChoice> = emptyList())

internal suspend fun Api.otpCorrectionOptions(itemId: Long): OtpCorrectionOptions =
    client.request("otp.explain", buildJsonObject { put("item_id", itemId) })

suspend fun Api.otpRules(): List<OtpRule> = rulesOf(client.call("otp.rules"))

/** Adds a rule for a message: the core takes the value from the item. */
suspend fun Api.otpRuleAdd(kind: String, itemId: Long): List<OtpRule> =
    rulesOf(client.call("otp.rule_add", buildJsonObject { put("kind", kind); put("item_id", itemId) }))

suspend fun Api.otpRuleDelete(id: Long): List<OtpRule> = rulesOf(client.call("otp.rule_delete", buildJsonObject { put("id", id) }))

suspend fun Api.otpRecent(): List<OtpDetection> {
    val o = client.call("otp.recent") as? JsonObject ?: return emptyList()
    return o["detections"]?.let { runCatching { MostJson.decodeFromJsonElement<List<OtpDetection>>(it) }.getOrNull() }.orEmpty()
}

private fun rulesOf(e: kotlinx.serialization.json.JsonElement?): List<OtpRule> {
    val o = e as? JsonObject ?: return emptyList()
    return o["rules"]?.let { runCatching { MostJson.decodeFromJsonElement<List<OtpRule>>(it) }.getOrNull() }.orEmpty()
}

/** A rule as the settings list shows it: "Sender no-reply@example.com", "Subject “updated invitation”". */
fun otpRuleText(r: OtpRule): String = when (r.kind) {
    "sender" -> "Sender ${r.value}"
    "domain" -> "Domain ${r.value}"
    "subject" -> "Subject “${r.value}”"
    "chat" -> "Chat ${r.label.ifBlank { r.value }}"
    else -> r.value
}

/** What a Not a code choice confirms once stored: "No more codes from no-reply@example.com". */
fun otpRuledOutText(c: OtpChoice): String = when (c.kind) {
    "sender" -> "No more codes from ${c.value}"
    "domain" -> "No more codes from ${c.value}"
    "subject" -> "No more codes from emails starting “${c.value}”"
    "chat" -> "No more codes from this chat"
    else -> "Ruled out"
}

/** The platform withdraws a code's notification; set by the app. */
object OneTimeCodeNotices {
    var withdraw: ((itemId: Long) -> Unit)? = null
}

private var otpRulesRevision by mutableIntStateOf(0)

/** Stores a Not a code rule and puts the code away everywhere it is shown. */
suspend fun ruleOutCode(api: Api, itemId: Long, choice: OtpChoice): Boolean = try {
    api.otpRuleAdd(choice.kind, itemId)
    otpRulesRevision++
    OneTimeCodeState.handled(itemId)
    OneTimeCodeNotices.withdraw?.invoke(itemId)
    true
} catch (e: Exception) {
    e.rethrowCancellation()
    false
}

/** The **Not a code** button with its rule choices. */
@Composable
fun NotACodeButton(api: Api, itemId: Long, choices: List<OtpChoice>, onDone: (String) -> Unit) {
    var open by remember(itemId) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    Box {
        TextButton(onClick = { open = true }, enabled = choices.isNotEmpty()) { Text("Not a code") }
        DropdownMenu(expanded = open && choices.isNotEmpty(), onDismissRequest = { open = false }) {
            Text("Never show codes from…", style = MaterialTheme.typography.labelMedium,
                modifier = Modifier.padding(horizontal = 16.dp, vertical = 6.dp), color = MaterialTheme.colorScheme.onSurfaceVariant)
            for (c in choices) {
                DropdownMenuItem(text = { Text(c.label) }, onClick = {
                    open = false
                    scope.launch { onDone(if (ruleOutCode(api, itemId, c)) otpRuledOutText(c) else "Could not save the rule") }
                })
            }
        }
    }
}

/** The Android Not a code action opens only the choices, without navigating away. */
@Composable
internal fun OneTimeCodeCorrectionDialog(api: Api, itemId: Long, onDismiss: () -> Unit) {
    var options by remember(api, itemId) { mutableStateOf<OtpCorrectionOptions?>(null) }
    var error by remember(api, itemId) { mutableStateOf<String?>(null) }
    var confirmation by remember(api, itemId) { mutableStateOf<String?>(null) }
    var saving by remember(api, itemId) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api, itemId) {
        try {
            options = api.otpCorrectionOptions(itemId)
        } catch (e: Exception) {
            e.rethrowCancellation()
            error = "Could not load rule choices for this message."
        }
    }
    AlertDialog(
        onDismissRequest = { if (!saving) onDismiss() },
        title = { Text("Not a code") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                val available = options
                val saved = confirmation
                val existing = available?.ruled
                when {
                    saved != null -> Text(saved)
                    existing != null -> Text("Ruled out: ${otpRuleText(existing)}")
                    available == null && error == null -> Text("Loading rule choices…")
                    available?.choices?.isEmpty() == true -> Text("No rule choices are available for this message.")
                    available != null -> {
                        Text("Never show codes from…")
                        for (choice in available.choices) {
                            TextButton(enabled = !saving, onClick = {
                                if (!saving) {
                                    saving = true
                                    error = null
                                    scope.launch {
                                        try {
                                            if (ruleOutCode(api, itemId, choice)) confirmation = otpRuledOutText(choice)
                                            else error = "Could not save the rule"
                                        } finally { saving = false }
                                    }
                                }
                            }) { Text(choice.label) }
                        }
                    }
                }
                error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = { TextButton(onClick = onDismiss, enabled = !saving) { Text(if (confirmation == null) "Close" else "Done") } },
    )
}

/**
 * Settings → One-time codes (views.md "One-time codes"): the two switches, the Not a code rules with
 * delete, and the masked recent detections.
 */
@Composable
fun OneTimeCodesPage(api: Api) {
    IncognitoSync(api)
    val scope = rememberCoroutineScope()
    val p = IncognitoState.privacy
    var rules by remember { mutableStateOf<List<OtpRule>?>(null) }
    var recent by remember { mutableStateOf<List<OtpDetection>?>(null) }
    LaunchedEffect(api, otpRulesRevision) {
        rules = try { api.otpRules() } catch (e: Exception) { e.rethrowCancellation(); emptyList() }
    }
    LaunchedEffect(api) {
        recent = try { api.otpRecent() } catch (e: Exception) { e.rethrowCancellation(); emptyList() }
    }
    fun setCodes(codes: Boolean? = null, autoCopy: Boolean? = null) {
        scope.launch {
            try { IncognitoState.privacy = api.setPrivacy(otpCodes = codes, otpAutoCopy = autoCopy) } catch (e: Exception) { e.rethrowCancellation() }
        }
    }
    Column {
        CodesRow("One-time codes", "Verification codes from texts, emails and chats, with a Copy button") {
            Switch(checked = p.otpCodes, onCheckedChange = { setCodes(codes = it) })
        }
        CodesRow("Copy codes automatically", if (p.otpCodes) "Only while the phone is unlocked; the copy is marked sensitive" else "Turn on One-time codes first") {
            Switch(checked = p.otpAutoCopy && p.otpCodes, enabled = p.otpCodes, onCheckedChange = { setCodes(autoCopy = it) })
        }
        CodesHeader("Never a code from")
        val rs = rules
        when {
            rs == null -> {}
            rs.isEmpty() -> CodesRow("No rules", "Tap Not a code on a code to stop codes from a sender, domain, subject or chat")
            else -> for (r in rs) {
                CodesRow(otpRuleText(r), "") {
                    CloseIconButton({ scope.launch { rules = try { api.otpRuleDelete(r.id) } catch (e: Exception) { e.rethrowCancellation(); rules } } },
                        description = "Delete rule")
                }
            }
        }
        CodesHeader("Recent detections")
        val ds = recent
        when {
            ds == null -> {}
            ds.isEmpty() -> CodesRow("None yet", "The last 20 codes offered show here, masked")
            else -> for (d in ds) {
                val who = d.senderName.ifBlank { d.sender }.ifBlank { networkLabel(d.network) }
                CodesRow("${d.masked} · $who · ${friendlyTime(d.ts)}", d.why)
            }
        }
    }
}

@Composable
private fun CodesHeader(title: String) {
    Text(title, style = MaterialTheme.typography.titleSmall, color = MaterialTheme.colorScheme.primary,
        modifier = Modifier.padding(start = 16.dp, end = 16.dp, top = 16.dp, bottom = 4.dp))
}

@Composable
private fun CodesRow(title: String, summary: String, trailing: @Composable (() -> Unit)? = null) {
    Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Text(title)
            if (summary.isNotBlank()) Text(summary, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        trailing?.invoke()
    }
}
