package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

/** The privacy preferences last loaded from Core. */
data class Privacy(
    val incognito: Boolean = false,
    val suppressReadReceipts: Boolean = true,
    val suppressTypingIndicators: Boolean = true,
    val banner: Boolean = true,
    val linkPreviews: Boolean = false,
    val otpCodes: Boolean = true,
    val otpAutoCopy: Boolean = false,
    val keepDeletedMessages: Boolean = true,
    val storyIncognito: Boolean = false,
) {
    val storiesPrivate: Boolean get() = incognito || storyIncognito
}

internal fun privacyOf(o: JsonObject?): Privacy {
    fun str(k: String) = (o?.get(k) as? JsonPrimitive)?.content
    return Privacy(
        incognito = str("incognito") == "true",
        suppressReadReceipts = str("suppress_read_receipts") != "false",
        suppressTypingIndicators = str("suppress_typing_indicators") != "false",
        banner = str("receipt_banner") != "false",
        linkPreviews = str("link_previews") == "true",
        otpCodes = str("otp_codes") != "false",
        otpAutoCopy = str("otp_auto_copy") == "true",
        keepDeletedMessages = str("keep_deleted_messages") != "false",
        storyIncognito = str("story_incognito") == "true",
    )
}

object IncognitoState {
    var privacy by mutableStateOf(Privacy())
    /** Bumped when a conversation or the privacy preferences change. */
    var revision by mutableIntStateOf(0)
    val on: Boolean get() = privacy.incognito
    var pageOpen by mutableStateOf(false)
}

suspend fun Api.privacy(): Privacy = privacyOf(client.call("settings.get") as? JsonObject)

suspend fun Api.setPrivacy(
    incognito: Boolean? = null,
    suppressReadReceipts: Boolean? = null, suppressTypingIndicators: Boolean? = null, banner: Boolean? = null,
    linkPreviews: Boolean? = null, otpCodes: Boolean? = null, otpAutoCopy: Boolean? = null,
    keepDeletedMessages: Boolean? = null,
    storyIncognito: Boolean? = null,
): Privacy = privacyOf(client.call("settings.set_privacy", buildJsonObject {
    incognito?.let { put("incognito", it) }
    suppressReadReceipts?.let { put("suppress_read_receipts", it) }
    suppressTypingIndicators?.let { put("suppress_typing_indicators", it) }
    banner?.let { put("receipt_banner", it) }
    linkPreviews?.let { put("link_previews", it) }
    otpCodes?.let { put("otp_codes", it) }
    otpAutoCopy?.let { put("otp_auto_copy", it) }
    keepDeletedMessages?.let { put("keep_deleted_messages", it) }
    storyIncognito?.let { put("story_incognito", it) }
}) as? JsonObject)

/** Opening always marks read locally; Core applies the conversation's receipt policy. */
suspend fun Api.markReadOnOpen(conversationId: Long) {
    client.call("channel.mark_read", buildJsonObject { put("conversation_id", conversationId); put("auto", true) })
}

suspend fun Api.markReadNow(conversationId: Long) {
    client.call("channel.mark_read", buildJsonObject { put("conversation_id", conversationId); put("auto", false) })
}

/** A user's explicit tap sends the receipt for this conversation once. */
suspend fun Api.sendReceiptNow(conversationId: Long, profileId: String? = null) {
    client.call("channel.send_receipt", buildJsonObject {
        put("conversation_id", conversationId)
        profileId?.let { put("profile_id", it) }
    })
}

internal suspend fun Api.setChatIncognito(conversationId: Long, show: Boolean, profileId: String? = null) {
    client.call("chat.set_incognito", buildJsonObject {
        put("conversation_id", conversationId)
        put("show", show)
        profileId?.let { put("profile_id", it) }
    })
}

internal fun incognitoChatAction(show: Boolean): String = if (show) "Always use Incognito" else "Clear chat Incognito"

@Composable
fun IncognitoSync(api: Api) {
    LaunchedEffect(api) {
        try { IncognitoState.privacy = api.privacy() } catch (e: Exception) { e.rethrowCancellation() }
        api.client.events.collect { evt ->
            when (evt.type()) {
                "settings.changed" -> {
                    IncognitoState.privacy = privacyOf(evt["settings"] as? JsonObject)
                    IncognitoState.revision++
                }
                "chat.incognito_changed" -> IncognitoState.revision++
            }
        }
    }
}

@Composable
fun IncognitoMenuItem(onClick: () -> Unit) {
    val enabled = IncognitoState.on
    DropdownMenuItem(
        modifier = Modifier.semantics { stateDescription = if (enabled) "On" else "Off" },
        leadingIcon = menuIcon(MenuGlyphs.Incognito),
        text = { Text("Incognito") },
        trailingIcon = menuIcon(Glyphs.Check.takeIf { enabled }),
        onClick = onClick,
    )
}

internal fun incognitoReceiptTargets(chats: List<Long>, featuresOf: (Long) -> ChatFeatures): List<Long> =
    chats.distinct().filter { id ->
        val features = featuresOf(id)
        features.readReceipts && features.incognito && features.receiptMode == "never" && features.receiptBanner && features.receiptPending
    }

@Composable
fun ReceiptBanner(api: Api, chats: List<Long>, featuresOf: (Long) -> ChatFeatures) {
    IncognitoSync(api)
    val targets = incognitoReceiptTargets(chats, featuresOf)
    if (targets.isEmpty()) return
    val scope = rememberCoroutineScope()
    val profileId = LocalProfiles.current?.scopeId
    var sending by remember(targets) { mutableStateOf(false) }
    var outcome by remember(targets) { mutableStateOf<ReceiptOutcome?>(null) }
    LaunchedEffect(outcome) {
        if (outcome?.ok == true) {
            delay(4000)
            outcome = null
        }
    }
    Column(Modifier.fillMaxWidth().padding(horizontal = 10.dp, vertical = 2.dp).clip(RoundedCornerShape(10.dp))
        .background(MaterialTheme.colorScheme.surfaceVariant).padding(start = 10.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text("Receipts off", style = MaterialTheme.typography.labelMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.weight(1f))
            TextButton(enabled = !sending && outcome?.ok != true, onClick = {
                scope.launch {
                    sending = true
                    try { outcome = sendReceipts(api, targets, profileId) }
                    finally { sending = false }
                }
            }) { Text(if (sending) "Sending…" else if (outcome?.ok == true) "Sent" else "Send receipts now") }
        }
        outcome?.let { result ->
            Text(result.text, style = MaterialTheme.typography.bodySmall,
                color = if (result.ok) MaterialTheme.colorScheme.onSurfaceVariant else MaterialTheme.colorScheme.error,
                modifier = Modifier.padding(end = 10.dp, bottom = 6.dp))
        }
    }
}

class ReceiptOutcome(val ok: Boolean, val text: String)

suspend fun sendReceipts(api: Api, conversationIds: List<Long>, profileId: String? = null): ReceiptOutcome {
    val errors = conversationIds.mapNotNull { runAction { api.sendReceiptNow(it, profileId) } }
    return when {
        errors.isEmpty() -> ReceiptOutcome(true, "Read receipt sent")
        errors.size == conversationIds.size -> ReceiptOutcome(false, "Read receipt not sent: ${errors.first()}")
        else -> ReceiptOutcome(false, "Read receipt sent to ${conversationIds.size - errors.size} of ${conversationIds.size} chats: ${errors.first()}")
    }
}

@Composable
fun IncognitoSettingsDialog(api: Api) {
    if (!IncognitoState.pageOpen) return
    Dialog(onDismissRequest = { IncognitoState.pageOpen = false },
        properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize()) {
            IncognitoSettingsScreen(api, onBack = { IncognitoState.pageOpen = false })
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun IncognitoSettingsScreen(api: Api, onBack: () -> Unit) {
    IncognitoSync(api)
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf<String?>(null) }
    val p = IncognitoState.privacy
    fun save(block: suspend () -> Privacy) {
        scope.launch { error = runAction { IncognitoState.privacy = block() } }
    }
    Scaffold(topBar = { TopAppBar(title = { Text("Incognito") }, navigationIcon = { BackIconButton(onBack) }) }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize().verticalScroll(rememberScrollState())) {
            SettingsSwitchRow("Suppress read receipts", "Clear unread on this device without sending a receipt",
                p.suppressReadReceipts) { want -> save { api.setPrivacy(suppressReadReceipts = want) } }
            SettingsSwitchRow("Suppress typing indicators", "Hide your typing while Incognito is active",
                p.suppressTypingIndicators) { want -> save { api.setPrivacy(suppressTypingIndicators = want) } }
            SettingsSwitchRow("Show “Send receipts now” bar", "Send receipts manually from the chat",
                p.banner) { want -> save { api.setPrivacy(banner = want) } }
            SettingsSwitchRow("Always view stories in Incognito", "Send a story receipt only when you tap Mark seen",
                p.storyIncognito) { want -> save { api.setPrivacy(storyIncognito = want) } }
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(16.dp)) }
        }
    }
}
