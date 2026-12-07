package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp

/**
 * One way to call a person (views.md "Call"): the dialer with [dial] filled in, or the person's chat
 * in a network's own app at [link]. Neither places the call; the user does, in that app.
 */
data class CallOption(
    val network: String,
    val label: String,
    val handle: String,
    val dial: String = "",
    val link: String = "",
)

/** The apps whose chat a Call option opens, in the order the options list them. */
private val callApps = listOf("whatsapp", "signal", "telegram", "messenger")

/** The line under an option that only opens the chat, whose header calls in one tap (views.md "Call"). */
const val OpenChatToCall = "Open chat in app to call"

/** Networks whose chat link comes from the person's identity, in the order the options list them. */
private val chatCallApps = listOf("instagram", "matrix", "slack")

/** Networks whose chat link is a 1:1 chat's Open in app link from the core. */
private val chatLinkCallApps = listOf("discord", "x")

/** The link that opens the chat with a person on a [chatCallApps] network, or null without one. */
private fun chatCallLink(network: String, ii: IdentityInfo): String? {
    val user = ii.username.trim().removePrefix("@")
    val id = ii.nativeId.trim()
    return when (network) {
        "instagram" -> user.takeIf { it.isNotEmpty() && it.all { c -> c.isLetterOrDigit() || c == '.' || c == '_' } }?.let { "https://ig.me/m/$it" }
        "matrix" -> matrixId(id).ifBlank { matrixId(user) }.takeIf { it.isNotEmpty() }?.let { matrixLink(it) }
        // A Slack ghost is "<team>-<user>", lowercased by the connector; Slack's IDs are upper case.
        "slack" -> id.split('-').takeIf { p -> p.size == 2 && p.all { s -> s.isNotEmpty() && s.all { it.isLetterOrDigit() } } }
            ?.let { (team, u) -> "slack://user?team=${team.uppercase()}&id=${u.uppercase()}" }
        else -> null
    }
}

/** The networks whose 1:1 channel view puts the phone's numbers first. */
private val phoneNetworks = setOf("phone", "gmessages", "sms", PhoneNetwork, PhoneSmsNetwork)

/**
 * Every way to call a person with these [identities] (views.md "Call"): each phone number once,
 * for the dialer, then the chat in WhatsApp, Signal, Telegram and Messenger, then "Open chat in app
 * to call" on Instagram, Matrix and Slack from the identities, and on Discord and X from
 * [chatLinks], the person's 1:1 chats' Open in app links. The options of [preferNetwork] (a 1:1
 * channel view's network) come first.
 */
fun callOptions(identities: List<IdentityInfo>, preferNetwork: String = "", chatLinks: List<OpenInAppEntry> = emptyList()): List<CallOption> {
    val phones = mutableListOf<CallOption>()
    val seenNumbers = mutableSetOf<String>()
    for (ii in identities) {
        for (raw in phonesOf(ii)) {
            val number = e164(raw).ifBlank { raw.trim() }
            val key = number.filter { it.isDigit() }
            if (key.length < 3 || !seenNumbers.add(key)) continue
            phones += CallOption("phone", "Phone", number, dial = number)
        }
    }
    val apps = mutableListOf<CallOption>()
    for (network in callApps) {
        for (ii in identities.filter { it.network == network }) {
            val phone = phonesOf(ii).firstOrNull { e164(it).isNotBlank() }.orEmpty()
            val link = callLink(network, phone, ii.username, ii.nativeId) ?: continue
            if (apps.any { it.link == link }) continue
            apps += CallOption(network, networkLabel(network), callHandle(ii, phone), link = link)
        }
    }
    for (network in chatCallApps) {
        for (ii in identities.filter { it.network == network }) {
            val link = chatCallLink(network, ii) ?: continue
            if (apps.any { it.link == link }) continue
            apps += CallOption(network, networkLabel(network), OpenChatToCall, link = link)
        }
    }
    for (network in chatLinkCallApps) {
        for (e in chatLinks.filter { it.network == network && it.url.startsWith("https://") }) {
            if (apps.any { it.link == e.url }) continue
            apps += CallOption(network, networkLabel(network), OpenChatToCall, link = e.url)
        }
    }
    val all = phones + apps
    val prefer = if (preferNetwork in phoneNetworks) "phone" else preferNetwork
    return if (prefer.isBlank()) all else all.sortedBy { if (it.network == prefer) 0 else 1 }
}

/** An identity's phone numbers; a WhatsApp ID that is a number is one too (a LID is "lid-…"). */
private fun phonesOf(ii: IdentityInfo): List<String> {
    val id = ii.nativeId.trim()
    val fromId = if (ii.network == "whatsapp" && id.length >= 7 && id.all { it.isDigit() }) listOf("+$id") else emptyList()
    return (ii.phones + fromId).filter { it.isNotBlank() }
}

/** The link that opens the person's chat in [network]'s app, or null without a usable handle. */
private fun callLink(network: String, phone: String, username: String, nativeId: String): String? {
    val id = nativeId.trim()
    if (network == "telegram" && username.isBlank() && phone.isBlank()) {
        // Not documented by Telegram, already used by "Open in Telegram" on calls (apps.md).
        return id.takeIf { it.isNotEmpty() && it.all { c -> c.isDigit() } }?.let { "tg://openmessage?user_id=$it" }
    }
    return profileLink(network, phone, username, nativeId)
}

/** What the picker shows under an app option: the username, else the number, else the name. */
private fun callHandle(ii: IdentityInfo, phone: String): String {
    val user = ii.username.trim().removePrefix("@")
    return when {
        user.isNotEmpty() -> "@$user"
        e164(phone).isNotEmpty() -> e164(phone)
        ii.displayName.isNotBlank() -> ii.displayName
        else -> ii.nativeId
    }
}

/**
 * The header's Call button (views.md "Call"): one option opens straight away, several open a picker
 * sheet, none hides the button. It opens the dialer or the network's app; it never dials itself.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun CallButton(name: String, options: List<CallOption>) {
    val dial = rememberDialer()
    var note by remember { mutableStateOf<String?>(null) }
    val openUrl = rememberUrlOpener { note = it }
    val usable = options.filter { it.link.isNotBlank() || (it.dial.isNotBlank() && dial != null) }
    if (usable.isEmpty()) return
    var picking by remember { mutableStateOf(false) }
    fun go(o: CallOption) {
        if (o.dial.isNotBlank()) dial?.invoke(o.dial) else openUrl(o.link)
    }
    IconButton(onClick = { if (usable.size == 1) go(usable[0]) else picking = true }) {
        Icon(Glyphs.Phone, contentDescription = "Call", modifier = Modifier.size(22.dp))
    }
    if (picking) {
        ModalBottomSheet(onDismissRequest = { picking = false }) {
            Column(Modifier.fillMaxWidth().navigationBarsPadding().padding(bottom = 12.dp)) {
                Text("Call ${name.ifBlank { "this person" }}", style = MaterialTheme.typography.titleMedium,
                    modifier = Modifier.padding(horizontal = 20.dp, vertical = 8.dp))
                for (o in usable) {
                    Row(Modifier.fillMaxWidth().clickable { picking = false; go(o) }.padding(horizontal = 20.dp, vertical = 12.dp),
                        verticalAlignment = Alignment.CenterVertically) {
                        NetworkIcon(o.network, 24)
                        Spacer(Modifier.width(14.dp))
                        Column(Modifier.weight(1f)) {
                            Text(o.label, style = MaterialTheme.typography.bodyLarge)
                            Text(o.handle, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                                maxLines = 1, overflow = TextOverflow.Ellipsis)
                        }
                    }
                }
            }
        }
    }
    note?.let { n ->
        AlertDialog(onDismissRequest = { note = null }, text = { Text(n) },
            confirmButton = { TextButton(onClick = { note = null }) { Text("OK") } })
    }
}

/** The standard top-bar back arrow (views.md "Buttons"). */
@Composable
fun BackIconButton(onBack: () -> Unit) {
    IconButton(onClick = onBack) { Icon(Glyphs.Back, contentDescription = "Back", modifier = Modifier.size(22.dp)) }
}

/** An ✕ icon that closes a full-screen view or dismisses a bar (views.md "Buttons"). */
@Composable
fun CloseIconButton(onClose: () -> Unit, description: String = "Close", tint: androidx.compose.ui.graphics.Color? = null) {
    IconButton(onClick = onClose) {
        Icon(Glyphs.Close, contentDescription = description, modifier = Modifier.size(20.dp),
            tint = tint ?: androidx.compose.material3.LocalContentColor.current)
    }
}

/** The "⋯" icon that opens a bubble's or row's menu (views.md "Buttons"). */
@Composable
fun MoreIconButton(onClick: () -> Unit, description: String = "More actions") {
    IconButton(onClick = onClick) { Icon(Glyphs.More, contentDescription = description, modifier = Modifier.size(20.dp)) }
}
