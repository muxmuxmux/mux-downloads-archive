package io.most.shared

import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.material3.Button
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.put

// The phone's call history (phone.md): the platform reads it; shared screens offer the opt-in, show
// call rows in timelines and open the dialer for Call back.

/** Whether the phone's call history is used. */
enum class CallHistoryAccess { Unavailable, NotGranted, Restricted, On }

/** The platform's side of the call history. Android sets it at start; elsewhere it stays unavailable. */
object CallHistoryHook {
    val access = MutableStateFlow(CallHistoryAccess.Unavailable)

    /** Asks for READ_CALL_LOG and, once granted, syncs. Called only from a "Use phone call history" tap. */
    var request: (() -> Unit)? = null

    /** Opens the app's system settings page, for "Allow restricted settings". */
    var openAppSettings: (() -> Unit)? = null
}

suspend fun Api.callHistoryNotifyMissed(): Boolean =
    ((client.call("calllog.state") as? JsonObject)?.get("notify_missed") as? JsonPrimitive)?.booleanOrNull == true

suspend fun Api.setCallHistoryNotifyMissed(on: Boolean) {
    client.call("calllog.set_notify", buildJsonObject { put("on", on) })
}

/** Whether ringing calls raise the incoming-call alert at all (chat-networks.md "Incoming calls"). */
suspend fun Api.callAlerts(): Boolean =
    ((client.call("calls.settings") as? JsonObject)?.get("alerts") as? JsonPrimitive)?.booleanOrNull != false

suspend fun Api.setCallAlerts(on: Boolean) {
    client.call("calls.set_settings", buildJsonObject { put("alerts", on) })
}

/** Turns one account's incoming-call alerts on or off. */
suspend fun Api.setAccountCallAlerts(accountId: String, on: Boolean) {
    client.call("account.set_prefs", buildJsonObject { put("account_id", accountId); put("call_alerts", on) })
}

/** Whether the account's network can ring, so its settings offer Incoming calls (networks.md). */
fun accountCanRing(acc: Account): Boolean = networkSpec(acc.network)?.incomingCalls?.supported == true

/** Whether the Accounts Phone card has something to offer before or besides its account. */
fun callHistoryPromptShown(access: CallHistoryAccess): Boolean =
    access == CallHistoryAccess.NotGranted || access == CallHistoryAccess.Restricted

/**
 * The call history's prompt inside the Accounts Phone card: "Use phone call history" while not
 * granted, and the restricted-settings steps when Android blocked the permission (phone.md "Access").
 */
@Composable
fun CallHistoryPrompt(modifier: Modifier = Modifier) {
    val access by CallHistoryHook.access.collectAsState()
    if (!callHistoryPromptShown(access)) return
    Column(modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp)) {
        if (access == CallHistoryAccess.Restricted) {
            Text(
                "Android blocked call history access for mux, because it was not installed from a store. To allow it:\n" +
                    "1. Tap Open app settings.\n" +
                    "2. Tap ⋮ at the top right, then Allow restricted settings, and confirm.\n" +
                    "3. Tap Permissions → Call logs → Allow.\n" +
                    "4. Come back here.",
                style = MaterialTheme.typography.bodySmall,
            )
            Row {
                Button(onClick = { CallHistoryHook.openAppSettings?.invoke() }, modifier = Modifier.padding(top = 6.dp, end = 8.dp)) {
                    Text("Open app settings")
                }
                TextButton(onClick = { CallHistoryHook.request?.invoke() }, modifier = Modifier.padding(top = 6.dp)) { Text("Try again") }
            }
        } else {
            Text("See who called and when in each person's timeline, beside their chats. The call history stays on this phone.",
                style = MaterialTheme.typography.bodySmall)
            Button(onClick = { CallHistoryHook.request?.invoke() }, modifier = Modifier.padding(top = 6.dp)) {
                Text("Use phone call history")
            }
        }
    }
}

/** Opens the phone's dialer with a number filled in; it never places the call (phone.md). */
@Composable
expect fun rememberDialer(): ((String) -> Unit)?

/** Opens the system's blocked-number settings when the current user can manage them. */
@Composable
internal expect fun rememberBlockedNumbersSettings(): (() -> Boolean)?

private fun JsonObject.str(key: String) = (this[key] as? JsonPrimitive)?.content.orEmpty()

/** The parts of a call item a row needs, from its payload. */
data class CallRowInfo(val state: String, val direction: String, val video: Boolean, val durationSec: Int, val number: String)

fun callRowInfo(item: Item): CallRowInfo {
    val p = item.payload as? JsonObject
    val action = p?.get("com.beeper.action_message") as? JsonObject
    return CallRowInfo(
        // Call items stored before the core wrote most.call_state keep their state in the summary
        // (localmx CallSummary): "Missed …", "Declined …", "Incoming …".
        state = p?.str("most.call_state").orEmpty().ifBlank {
            when {
                item.summary.startsWith("Missed") -> "missed"
                item.summary.startsWith("Declined") -> "rejected"
                item.summary.startsWith("Incoming") -> "ringing"
                else -> ""
            }
        },
        direction = p?.str("most.call_direction").orEmpty().ifBlank { if (item.fromMe) "outgoing" else "incoming" },
        video = action?.str("call_type") == "video",
        durationSec = (p?.get("most.call_duration") as? JsonPrimitive)?.intOrNull ?: 0,
        number = p?.str("most.call_number").orEmpty(),
    )
}

/** Whether a call state reads as missed: shown in the error colour, here and in the hub. */
fun callMissed(state: String): Boolean = state == "missed" || state == "rejected" || state == "blocked"

/** A call's direction arrow: ↗ for an outgoing call, ↙ for an incoming or missed one. */
fun callArrow(state: String, direction: String): String =
    if (!callMissed(state) && direction == "outgoing") "↗︎" else "↙︎"

/** A call's length for a preview: "45 s", "4 min", "1 h 5 min". */
fun callDuration(seconds: Int): String = when {
    seconds < 60 -> "$seconds s"
    seconds < 3600 -> "${((seconds + 30) / 60).coerceAtLeast(1)} min"
    else -> {
        val minutes = (seconds + 30) / 60
        if (minutes % 60 == 0) "${minutes / 60} h" else "${minutes / 60} h ${minutes % 60} min"
    }
}

/** A hub row's preview of a call (views.md "Hub list"): the mark's arrow and glyph, its text, and whether it is missed. */
data class CallPreviewLine(val arrow: String, val video: Boolean, val missed: Boolean, val text: String)

fun callPreviewLine(call: CallPreview, network: String = ""): CallPreviewLine {
    // With the row's network, the line names it as the timeline does: "Missed WhatsApp video call".
    val where = when (network) {
        "" -> ""
        PhoneNetwork -> "phone "
        else -> networkLabel(network) + " "
    }
    val kind = if (call.video) "video call" else if (where.isNotEmpty() && network != PhoneNetwork) "voice call" else "call"
    val what = where + kind
    val text = when (call.state) {
        "missed" -> "Missed $what"
        "rejected" -> "Declined $what"
        "blocked" -> "Blocked $what"
        "voicemail" -> "Voicemail"
        "group" -> (if (where.isEmpty()) "Group call" else where + "group call") +
            (if (call.durationSec > 0) " · " + callDuration(call.durationSec) else "")
        else -> (if (call.direction == "outgoing") "Outgoing $what" else "Incoming $what") +
            (if (call.durationSec > 0) " · " + callDuration(call.durationSec) else "")
    }
    return CallPreviewLine(callArrow(call.state, call.direction), call.video, callMissed(call.state), text)
}

/**
 * A timeline call row's text (views.md "Bubbles"): the state, the network and the kind, then the
 * time for a missed call or the length when known, then the account when the user has several on
 * that network. "Missed WhatsApp video call · 2 min ago", "Incoming Messenger voice call · 4 min ·
 * Work", "Outgoing phone call · 45 s".
 */
fun callRowText(info: CallRowInfo, network: String, account: String?, ago: String): String {
    val phone = network == PhoneNetwork
    val kind = when {
        info.video -> "video call"
        phone -> "call"
        else -> "voice call"
    }
    val what = (if (phone) "phone" else networkLabel(network)) + " " + kind
    val head = when (info.state) {
        "missed" -> "Missed $what"
        "rejected" -> "Declined $what"
        "blocked" -> "Blocked $what"
        "voicemail" -> "Voicemail · ${if (phone) "phone" else networkLabel(network)}"
        "ringing" -> "Incoming $what"
        "group" -> (if (phone) "Phone" else networkLabel(network)) + " group call"
        else -> (if (info.direction == "outgoing") "Outgoing " else "Incoming ") + what
    }
    val detail = when {
        callMissed(info.state) -> ago
        info.durationSec > 0 -> callDuration(info.durationSec)
        else -> ""
    }
    return listOf(head, detail, account.orEmpty()).filter { it.isNotBlank() }.joinToString(" · ")
}

/**
 * A call's mark, the same in timelines and hub previews: the direction arrow and a phone or video
 * glyph, in the error colour for a missed call.
 */
@Composable
fun CallMark(arrow: String, video: Boolean, missed: Boolean, size: Int = 14) {
    val tint = if (missed) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text(arrow, color = tint, style = MaterialTheme.typography.bodyMedium)
        Icon(if (video) Glyphs.Video else Glyphs.Phone, contentDescription = null, tint = tint, modifier = Modifier.size(size.dp))
    }
}

/**
 * What a timeline's call rows can open (views.md "Bubbles"): the person's call options and the
 * conversations' Open in app links, and how to message from the timeline. Each screen provides it
 * around its timeline; without it a call row only calls back on the phone.
 */
data class CallRowContext(
    val options: List<CallOption> = emptyList(),
    val openInApp: List<OpenInAppEntry> = emptyList(),
    val onMessage: ((Item) -> Unit)? = null,
    /** The caller is already saved as a phone contact, so the row offers no Create contact. */
    val saved: Boolean = false,
)

val LocalCallRowContext = androidx.compose.runtime.compositionLocalOf { CallRowContext() }

/**
 * Where a call row's tap goes: the dialer with [number] for a phone call, else the call's chat in
 * the network's app at [link]; null when there is neither, and the menu opens instead.
 */
data class CallRowTarget(val number: String, val link: String)

/** The row's tap target and the number to copy, from the call and the screen's context. */
fun callRowTarget(info: CallRowInfo, network: String, ctx: CallRowContext): CallRowTarget {
    val number = info.number.ifBlank { ctx.options.firstOrNull { it.network == "phone" }?.dial.orEmpty() }
    if (network == PhoneNetwork) return CallRowTarget(info.number, "")
    val link = ctx.options.firstOrNull { it.network == network && it.link.isNotBlank() }?.link
        ?: ctx.openInApp.firstOrNull { it.network == network }?.url.orEmpty()
    return CallRowTarget(number, link)
}

/**
 * A call in a timeline, as a compact row rather than a bubble (views.md "Bubbles"): its mark, the
 * network's icon and its state, network, kind and account. Tapping it calls back where the call
 * happened: a phone call in the dialer (ACTION_DIAL, or `mux` when it is the phone app), another
 * network's call in that network's app at the caller's chat. Long-press offers Call back in
 * <app>, Message and Copy number. `mux` never places a call itself.
 */
@OptIn(androidx.compose.foundation.ExperimentalFoundationApi::class)
@Composable
fun CallRow(item: Item, network: String) {
    val info = remember(item.id) { callRowInfo(item) }
    val account = accountLabel(LocalAccounts.current, item.accountId)
    val ctx = LocalCallRowContext.current
    val target = remember(item.id, ctx) { callRowTarget(info, network, ctx) }
    val dial = rememberDialer()
    var error by remember { mutableStateOf<String?>(null) }
    val openUrl = rememberUrlOpener { error = it }
    val clipboard = androidx.compose.ui.platform.LocalClipboardManager.current
    var menu by remember { mutableStateOf(false) }
    val phone = network == PhoneNetwork
    val app = if (phone) "" else networkLabel(network)
    val callBack: (() -> Unit)? = when {
        phone && target.number.isNotBlank() && dial != null -> { { dial(target.number) } }
        !phone && target.link.isNotBlank() -> { { openUrl(target.link) } }
        else -> null
    }
    val missed = callMissed(info.state)
    val text = callRowText(info, network, account, friendlyTime(item.ts, MinuteClock.now))
    androidx.compose.foundation.layout.Box {
        Row(
            Modifier.fillMaxWidth()
                .combinedClickable(onClick = { callBack?.invoke() ?: run { menu = true } }, onLongClick = { menu = true })
                .padding(vertical = 6.dp, horizontal = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            CallMark(callArrow(info.state, info.direction), info.video, missed)
            Spacer(Modifier.width(6.dp))
            // The network's mark, so a call says where it came from in a merged person thread.
            NetworkIcon(network, 14)
            Spacer(Modifier.width(6.dp))
            Text(text, style = MaterialTheme.typography.bodySmall, fontWeight = if (missed) FontWeight.SemiBold else FontWeight.Normal,
                color = if (missed) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
        }
        androidx.compose.material3.DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
            callBack?.let { go ->
                androidx.compose.material3.DropdownMenuItem(text = { Text(if (phone) "Call back" else "Call back in $app") },
                    onClick = { menu = false; go() })
            }
            val message: (() -> Unit)? = when {
                phone && target.number.isNotBlank() -> { { openUrl("smsto:" + target.number) } }
                else -> ctx.onMessage?.let { m -> { m(item) } }
            }
            message?.let { m ->
                androidx.compose.material3.DropdownMenuItem(text = { Text("Message") }, onClick = { menu = false; m() })
            }
            if (target.number.isNotBlank()) {
                androidx.compose.material3.DropdownMenuItem(text = { Text("Copy number") }, onClick = {
                    menu = false
                    clipboard.setText(androidx.compose.ui.text.AnnotatedString(target.number))
                })
            }
            // An unsaved number can become a phone contact (phone.md "Calling and messaging a number").
            val saveContact = LocalSaveContact.current
            if (phone && target.number.isNotBlank() && saveContact != null && !ctx.saved) {
                androidx.compose.material3.DropdownMenuItem(text = { Text("Create contact") }, onClick = {
                    menu = false; saveContact(SaveContactRequest(phone = target.number))
                })
                androidx.compose.material3.DropdownMenuItem(text = { Text("Add to existing contact") }, onClick = {
                    menu = false; saveContact(SaveContactRequest(phone = target.number, existing = true))
                })
            }
            if (phone) {
                val manageBlockedNumbers = rememberBlockedNumbersSettings()
                if (manageBlockedNumbers != null) {
                    androidx.compose.material3.DropdownMenuItem(text = { Text("Manage blocked numbers") }, onClick = {
                        menu = false
                        if (!manageBlockedNumbers()) error = "Couldn't open Android's blocked numbers."
                    })
                }
            }
            if (callBack == null && message == null && target.number.isBlank()) {
                androidx.compose.material3.DropdownMenuItem(text = { Text("No way to call back from here") }, onClick = { menu = false }, enabled = false)
            }
        }
    }
    error?.let { e ->
        Text(e, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(horizontal = 8.dp))
    }
}
