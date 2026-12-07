package io.most.shared

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.delay
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.decodeFromJsonElement

// One-time codes (views.md "One-time codes"): the core finds a code in a new message and sends it on
// the message's item.added event as "otp". The app offers it in a notification with Copy and, while
// `most` is open, in a banner at the top. Copying never marks anything read and never sends a
// receipt. The code is never logged.

/** A one-time code found in a new message. */
data class OneTimeCode(
    val conversationId: Long,
    val itemId: Long,
    /** What is copied: "123456". */
    val code: String,
    /** The code grouped for reading: "123 456". */
    val display: String,
    /** The service the code is for, or "". */
    val issuer: String,
    val network: String,
    /** The conversation's title, shown when there is no issuer. */
    val title: String,
    /** Unix milliseconds after which the code is no longer offered. */
    val expiresAt: Long,
    /** "high" or "medium". */
    val confidence: String,
    /** The user turned on automatic copying and the code is likely enough. */
    val autoCopy: Boolean,
    /** Why it was found: "“code” right next to it · from no-reply@example.com · score 8". */
    val why: String = "",
    val score: Int = 0,
    /** The Not a code rules the user may add for this message. */
    val choices: List<OtpChoice> = emptyList(),
) {
    /** "Revolut · SMS", or the chat's title when the issuer is unknown. */
    val source: String get() = listOf(issuer.ifBlank { title }, if (network == "gmessages") "SMS" else networkLabel(network)).filter { it.isNotBlank() }.distinct().joinToString(" · ")
    fun expired(now: Long) = now >= expiresAt
}

/** The code on an item.added event, or null. */
fun oneTimeCodeOf(evt: JsonObject): OneTimeCode? {
    val o = evt["otp"] as? JsonObject ?: return null
    fun str(k: String) = (o[k] as? JsonPrimitive)?.content.orEmpty()
    val code = str("code").ifBlank { return null }
    val item = evt["item"] as? JsonObject
    val conv = evt["conversation"] as? JsonObject
    return OneTimeCode(
        conversationId = (evt["conversation_id"] as? JsonPrimitive)?.content?.toLongOrNull() ?: 0,
        itemId = (item?.get("id") as? JsonPrimitive)?.content?.toLongOrNull() ?: 0,
        code = code,
        display = str("display").ifBlank { code },
        issuer = str("issuer"),
        network = str("network"),
        title = (conv?.get("title") as? JsonPrimitive)?.content.orEmpty(),
        expiresAt = str("expires_at").toLongOrNull() ?: 0,
        confidence = str("confidence"),
        autoCopy = str("auto_copy") == "true",
        why = str("why"),
        score = str("score").toIntOrNull() ?: 0,
        choices = o["choices"]?.let { runCatching { MostJson.decodeFromJsonElement<List<OtpChoice>>(it) }.getOrNull() }.orEmpty(),
    )
}

/** "Expires in 9 min", "Expires in 40 s", or "" once expired. */
fun expiresInText(expiresAt: Long, now: Long): String {
    val left = (expiresAt - now) / 1000
    return when {
        left <= 0 -> ""
        left < 60 -> "Expires in $left s"
        else -> "Expires in ${(left + 59) / 60} min"
    }
}

/** The code the in-app banner shows, and which codes were already copied or dismissed. */
object OneTimeCodeState {
    var current by mutableStateOf<OneTimeCode?>(null)
        private set
    private val done = LinkedHashSet<Long>()

    /**
     * A new code: it replaces the banner's code unless it was already handled. The platform offers
     * it again with autoCopy once it really copied it, which turns the banner to "Copied".
     */
    fun offer(code: OneTimeCode) {
        if (code.itemId in done) return
        val cur = current
        if (cur?.itemId == code.itemId) {
            if (code.autoCopy && !cur.autoCopy) current = code
            return
        }
        current = code
    }

    /** The code was copied or dismissed, from the banner or its notification. */
    fun handled(itemId: Long) {
        done += itemId
        while (done.size > 64) done.remove(done.first())
        if (current?.itemId == itemId) current = null
    }

    fun clearIfExpired(now: Long) {
        val c = current ?: return
        if (c.expired(now)) handled(c.itemId)
    }
}

/**
 * Copies a one-time code to the clipboard, marked sensitive so the system's preview and keyboards
 * show dots. The platform sets it; false when it could not copy.
 */
object OneTimeCodeClipboard {
    var copy: ((code: String, label: String) -> Boolean)? = null
}

/**
 * The banner at the top of the app while a code is fresh (views.md "One-time codes"): the code in
 * large type, where it came from and when it expires, Copy, Not a code and dismiss. Tapping
 * the text opens the chat. It goes away when copied, dismissed, ruled out or expired.
 */
@Composable
fun OneTimeCodeBanner(api: Api, onOpen: (conversationId: Long, title: String) -> Unit) {
    LaunchedEffect(api) {
        api.client.events.collect { evt ->
            // Only the platform knows whether it copied the code, so the banner starts with Copy.
            if (evt.type() == "item.added") oneTimeCodeOf(evt)?.let { OneTimeCodeState.offer(it.copy(autoCopy = false)) }
        }
    }
    val code = OneTimeCodeState.current
    val now = MinuteClock.now
    var tick by androidx.compose.runtime.remember { mutableStateOf(0L) }
    LaunchedEffect(code?.itemId) {
        while (code != null) {
            tick = nowMillis()
            OneTimeCodeState.clearIfExpired(tick)
            if (OneTimeCodeState.current == null) break
            delay(1000)
        }
    }
    AnimatedVisibility(visible = code != null && !code.expired(maxOf(now, tick)),
        enter = slideInVertically { -it }, exit = slideOutVertically { -it }) {
        val c = code ?: return@AnimatedVisibility
        val copied = c.autoCopy
        Box(Modifier.fillMaxWidth().statusBarsPadding().padding(horizontal = 12.dp, vertical = 8.dp)) {
            Surface(shape = RoundedCornerShape(16.dp), tonalElevation = 6.dp, shadowElevation = 6.dp,
                color = MaterialTheme.colorScheme.secondaryContainer) {
                Column {
                Row(Modifier.fillMaxWidth().padding(start = 16.dp, end = 4.dp, top = 10.dp, bottom = 0.dp),
                    verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Column(Modifier.weight(1f).clickable {
                        OneTimeCodeState.handled(c.itemId)
                        onOpen(c.conversationId, c.title)
                    }) {
                        Text(c.display, fontFamily = FontFamily.Monospace, fontWeight = FontWeight.Bold, fontSize = 26.sp,
                            letterSpacing = 2.sp, color = MaterialTheme.colorScheme.onSecondaryContainer)
                        val sub = listOf(c.source, if (copied) "Copied" else expiresInText(c.expiresAt, maxOf(now, tick)))
                            .filter { it.isNotBlank() }.joinToString(" · ")
                        Text(sub, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSecondaryContainer)
                    }
                    if (!copied) {
                        TextButton(onClick = {
                            OneTimeCodeClipboard.copy?.invoke(c.code, c.issuer.ifBlank { "One-time code" })
                            OneTimeCodeState.handled(c.itemId)
                        }) { Text("Copy") }
                    }
                    CloseIconButton({ OneTimeCodeState.handled(c.itemId) }, description = "Dismiss")
                }
                Row(Modifier.fillMaxWidth().padding(start = 4.dp, end = 4.dp, bottom = 2.dp), verticalAlignment = Alignment.CenterVertically) {
                    NotACodeButton(api, c.itemId, c.choices) { }
                }
                }
            }
        }
    }
}
