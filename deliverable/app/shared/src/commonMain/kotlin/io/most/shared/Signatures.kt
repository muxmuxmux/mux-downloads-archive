package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.MaterialTheme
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
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Email signatures (email.md "Signatures", people.md "Email signatures"): the global switch in
// Settings › People & contacts and the suggestions on the contact profile.

@Serializable
data class SignatureStatus(
    val on: Boolean = true,
    val senders: Int = 0,
    val fields: Int = 0,
    val linked: Int = 0,
    val backfill: Boolean = false,
)

@Serializable
data class SignatureSuggestion(
    val address: String,
    val type: String,
    val value: String,
    val label: String = "",
    val confidence: Double = 0.0,
    val emails: Int = 0,
    val lastTs: Long = 0,
    val evidence: String = "",
    val state: String = "",
    val linked: Boolean = false,
)

suspend fun Api.signatureStatus(): SignatureStatus = client.request("signatures.status")

suspend fun Api.setSignatures(on: Boolean): SignatureStatus =
    client.request("signatures.set", buildJsonObject { put("on", on) })

suspend fun Api.personSignatures(personId: Long, profileId: String): List<SignatureSuggestion> =
    client.request("signatures.person", buildJsonObject { put("person_id", personId); put("profile_id", profileId) })

suspend fun Api.decideSignature(s: SignatureSuggestion, decision: String) {
    client.call("signatures.decide", buildJsonObject {
        put("address", s.address); put("type", s.type); put("value", s.value); put("decision", decision)
    })
}

/** The switch's title and description (the user's wording). */
const val SIGNATURES_TITLE = "Email signatures"
const val SIGNATURES_NOTE = "Read contact details from email signatures, on this device"

/** The status line under the switch: "12 people · 3 linked · reading older email". */
fun signatureStatusLine(s: SignatureStatus): String {
    if (!s.on) return "Off. Nothing is read; what was read is deleted"
    val parts = mutableListOf(if (s.senders == 1) "1 person" else "${s.senders} people")
    if (s.linked > 0) parts.add("${s.linked} linked")
    if (s.backfill) parts.add("reading older email")
    return parts.joinToString(" · ")
}

/** A suggestion's label: "Mobile", "Work phone", "Title", "LinkedIn" … */
fun signatureLabel(s: SignatureSuggestion): String = when (s.type) {
    "phone" -> when (s.label) {
        "mobile" -> "Mobile"
        "work" -> "Work phone"
        "direct" -> "Direct line"
        "fax" -> "Fax"
        else -> "Phone"
    }
    "email" -> "Email"
    "title" -> "Title"
    "company" -> "Company"
    "website" -> "Website"
    "linkedin" -> "LinkedIn"
    "x" -> "X"
    "github" -> "GitHub"
    "location" -> if (s.label == "address") "Address" else "Location"
    else -> s.type
}

/** The actions a suggestion offers. */
enum class SignatureAction(val label: String, val decision: String) {
    Link("Link", "accepted"), Correct("Correct", "accepted"), NotRight("Not right", "rejected"), Undo("Undo", "")
}

/**
 * A phone or email that is not linked offers Link (it becomes the person's, people.md "Email
 * signatures") and Not right; a linked one Not right, or Undo when the user linked it; any other
 * field Correct and Not right, or Undo once confirmed.
 */
fun signatureActions(s: SignatureSuggestion): List<SignatureAction> {
    val identifier = s.type == "phone" && s.label != "fax" || s.type == "email"
    return when {
        s.state == "accepted" -> listOf(SignatureAction.Undo)
        identifier && s.linked -> listOf(SignatureAction.NotRight)
        identifier -> listOf(SignatureAction.Link, SignatureAction.NotRight)
        else -> listOf(SignatureAction.Correct, SignatureAction.NotRight)
    }
}

/** The evidence line with the confidence: "From their email signature, seen in 7 emails · 92 %". */
fun signatureEvidence(s: SignatureSuggestion): String {
    val parts = mutableListOf(s.evidence)
    if (s.linked) parts.add("linked")
    else if (s.state != "accepted") parts.add("${(s.confidence * 100).toInt()} % sure")
    return parts.joinToString(" · ")
}

/** Settings › People & contacts: the global switch with its status. */
@Composable
fun EmailSignaturesSwitch(api: Api) {
    var status by remember { mutableStateOf<SignatureStatus?>(null) }
    var reload by remember { mutableStateOf(0) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(reload) { status = try { api.signatureStatus() } catch (e: Exception) { e.rethrowCancellation(); null } }
    LaunchedEffect(Unit) { api.client.events.collect { if (it.type() == "signatures.changed") reload++ } }
    val s = status
    SettingsSwitchRow(SIGNATURES_TITLE, SIGNATURES_NOTE + (s?.let { "\n" + signatureStatusLine(it) } ?: ""), s?.on == true,
        enabled = s != null) { want ->
        scope.launch { status = try { api.setSignatures(want) } catch (e: Exception) { e.rethrowCancellation(); status } }
    }
}

/** The profile's "From email signatures" block, under the person's identities. */
@Composable
fun SignatureSuggestions(api: Api, personId: Long, profileId: String) {
    var list by remember(personId, profileId) { mutableStateOf<List<SignatureSuggestion>>(emptyList()) }
    var reload by remember { mutableStateOf(0) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(personId, profileId, reload) {
        list = try { api.personSignatures(personId, profileId) } catch (e: Exception) { e.rethrowCancellation(); emptyList() }
    }
    LaunchedEffect(Unit) {
        api.client.events.collect { if (it.type() == "signatures.changed" || it.type() == "people.changed") reload++ }
    }
    if (list.isEmpty()) return
    var explain by remember(personId, profileId) { mutableStateOf<SignatureSuggestion?>(null) }
    Column(Modifier.fillMaxWidth().padding(start = ProfileCardInset, end = ProfileCardInset, top = 8.dp)) {
        Text("From email signatures", style = MaterialTheme.typography.labelLarge)
        for ((label, values) in list.groupBy(::signatureLabel)) {
            ProfileFieldGroup(label) {
                for (s in values) ProfileFieldValue(s.value, listOf(ProfileSourceIcon.Inferred), onSources = { explain = s }) {
                    Row {
                        for (a in signatureActions(s)) TextButton(onClick = {
                            scope.launch {
                                try { api.decideSignature(s, a.decision); reload++ } catch (e: Exception) { e.rethrowCancellation() }
                            }
                        }) { Text(a.label) }
                    }
                }
            }
        }
    }
    explain?.let { s ->
        ProfileEvidenceDialog(signatureLabel(s), s.value,
            listOf(ProfileSourceExplanation(ProfileSourceIcon.Inferred, s.address, signatureEvidence(s)))) { explain = null }
    }
}
