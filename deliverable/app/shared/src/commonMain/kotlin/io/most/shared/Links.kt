package io.most.shared

import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.LocalTextStyle
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalViewConfiguration
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Links (links.md): a tap opens at once unless the core's on-device checks find a reason to warn;
// a long-press shows the link sheet with the full real address.

@Serializable
data class LinkReason(val code: String = "", val text: String = "", val danger: Boolean = false)

@Serializable
data class LinkSettings(
    val warn: Boolean = true,
    /** "custom_tab" (the in-app browser) or "browser" (the browser app). */
    val openIn: String = "custom_tab",
    val unwrap: Boolean = true,
    val safeBrowsing: Boolean = false,
    val hasKey: Boolean = false,
)

/** The core's `link.check` answer (core/links.Verdict with the settings). */
@Serializable
data class LinkCheck(
    val url: String = "",
    val scheme: String = "",
    /** web, mail, phone, map, app or blocked. */
    val kind: String = "",
    val host: String = "",
    val displayHost: String = "",
    val domain: String = "",
    val displayDomain: String = "",
    val textDomain: String = "",
    val final: String = "",
    val finalHost: String = "",
    val finalDisplayHost: String = "",
    val finalDomain: String = "",
    val finalDisplayDomain: String = "",
    val blocked: Boolean = false,
    val reasons: List<LinkReason> = emptyList(),
    val settings: LinkSettings = LinkSettings(),
    /** "off", "checked" or "unavailable". */
    val safeBrowsing: String = "off",
)

suspend fun Api.linkCheck(url: String, text: String, itemId: Long, reputation: Boolean): LinkCheck =
    client.request("link.check", buildJsonObject {
        put("url", url); put("text", text); put("item_id", itemId); put("reputation", reputation)
    })

suspend fun Api.linkSettings(): LinkSettings =
    (client.call("settings.get") as? kotlinx.serialization.json.JsonObject)?.get("links")
        ?.let { MostJson.decodeFromJsonElement(LinkSettings.serializer(), it) } ?: LinkSettings()

suspend fun Api.setLinkSettings(
    warn: Boolean? = null, openIn: String? = null, unwrap: Boolean? = null,
    safeBrowsing: Boolean? = null, safeBrowsingKey: String? = null,
): LinkSettings = (client.call("settings.set_links", buildJsonObject {
    warn?.let { put("warn", it) }
    openIn?.let { put("open_in", it) }
    unwrap?.let { put("unwrap", it) }
    safeBrowsing?.let { put("safe_browsing", it) }
    safeBrowsingKey?.let { put("safe_browsing_key", it) }
}) as? kotlinx.serialization.json.JsonObject)?.get("links")
    ?.let { MostJson.decodeFromJsonElement(LinkSettings.serializer(), it) } ?: LinkSettings()

/** How a link is opened. */
enum class LinkOpenHow {
    /** A tap: an app that is the link's verified handler, else the browser the settings chose. */
    Default,
    /** The in-app browser (Chrome Custom Tabs). */
    InAppBrowser,
    /** The default browser app, never another app. */
    BrowserApp,
    /** Only a non-browser app that handles the link. */
    AppOnly,
}

/** What the platform does with a link. */
interface LinkPlatform {
    /** Opens [url]; returns a note for the user when it could not. */
    fun open(url: String, how: LinkOpenHow, inAppBrowser: Boolean): String?
    fun share(url: String)
}

@Composable
expect fun rememberLinkPlatform(): LinkPlatform

/** A tap or long-press on a link, with the link's visible text and, in an email, its item. */
data class LinkRequest(val url: String, val text: String = "", val itemId: Long = 0, val longPress: Boolean = false)

/** The links of the whole app go through one host (links.md "Tap and long-press"). */
object Links {
    internal val requests = MutableSharedFlow<LinkRequest>(extraBufferCapacity = 16)

    fun tap(url: String, text: String = "", itemId: Long = 0) {
        if (isMuxLocalScheme(url)) return
        // A Takeout export's Manage or download link opens most's Takeout browser, which hands each
        // part to the core (google-photos.md "In the app").
        val open = GPhotosHook.openExport
        if (open != null) takeoutLink(url)?.let { (link, id) -> open(listOf(link), id); return }
        if (url.isNotBlank()) requests.tryEmit(LinkRequest(url, text, itemId))
    }

    fun longPress(url: String, text: String = "", itemId: Long = 0) {
        if (url.isNotBlank() && !isMuxLocalScheme(url)) requests.tryEmit(LinkRequest(url, text, itemId, longPress = true))
    }
}

/** The sheet over a link: the long-press link sheet, or the warning sheet before opening. */
data class LinkSheet(val request: LinkRequest, val check: LinkCheck?, val warning: Boolean)

/** What the host does now. */
sealed class LinkAction {
    data class Open(val url: String, val how: LinkOpenHow) : LinkAction()
    data class Copy(val url: String) : LinkAction()
    data class Share(val url: String) : LinkAction()
}

private val blockedLocally = Regex("^\\s*(javascript|vbscript|data|file|content|blob|intent):", RegexOption.IGNORE_CASE)

/**
 * The link sheets' state (links.md "Tap and long-press", "Warning sheet"). Pure, so tests drive it
 * without a UI: [checked] decides what a tap or long-press does once the core answered.
 */
class LinkSheetState {
    var sheet by mutableStateOf<LinkSheet?>(null)
        private set

    /** The core's answer for [r]; returns the link to open now, or null when a sheet shows instead. */
    fun checked(r: LinkRequest, check: LinkCheck?): LinkAction? {
        if (r.longPress) {
            sheet = LinkSheet(r, check, warning = false)
            return null
        }
        if (check == null) {
            // The core could not check it: open, unless it is plainly a blocked scheme.
            if (blockedLocally.containsMatchIn(r.url)) {
                sheet = LinkSheet(r, LinkCheck(url = r.url, kind = "blocked", blocked = true,
                    reasons = listOf(LinkReason("blocked_scheme", "This link runs code or opens a file instead of a website, so it is blocked.", true))), warning = true)
                return null
            }
            return LinkAction.Open(r.url, LinkOpenHow.Default)
        }
        if (check.blocked || (check.reasons.isNotEmpty() && check.settings.warn)) {
            sheet = LinkSheet(r, check, warning = true)
            return null
        }
        return LinkAction.Open(check.url.ifBlank { r.url }, LinkOpenHow.Default)
    }

    /** Go back: the sheet closes and nothing opens. */
    fun dismiss() {
        sheet = null
    }

    /** Open anyway, or one of the link sheet's buttons; a blocked link never opens. */
    fun act(action: LinkAction): LinkAction? {
        val s = sheet ?: return null
        if (action is LinkAction.Open && s.check?.blocked == true) return null
        if (action is LinkAction.Open) sheet = null
        return action
    }
}

/** The address to show: the unwrapped target when there is one and the setting allows. */
fun shownTarget(check: LinkCheck): String? = check.final.takeIf { it.isNotBlank() && check.settings.unwrap }

/** Where the registrable [domain] sits in [url]'s host, to show it in bold; null when it is not there. */
fun domainRange(url: String, domain: String): IntRange? {
    if (domain.isBlank()) return null
    val start = url.indexOf("://").let { if (it < 0) 0 else it + 3 }
    var end = url.length
    for (c in "/?#") { val i = url.indexOf(c, start); if (i in start until end) end = i }
    val authority = url.substring(start, end)
    val hostStart = start + (authority.lastIndexOf('@') + 1)
    val host = url.substring(hostStart, end).substringBefore(':').lowercase()
    if (host != domain.lowercase() && !host.endsWith("." + domain.lowercase())) return null
    val at = hostStart + host.length - domain.length
    return at until at + domain.length
}

/** An address with its registrable domain in bold. */
fun emphasised(url: String, domain: String, color: Color = Color.Unspecified): AnnotatedString = buildAnnotatedString {
    val r = domainRange(url, domain)
    if (r == null) {
        append(url)
        return@buildAnnotatedString
    }
    append(url.substring(0, r.first))
    withStyle(SpanStyle(fontWeight = FontWeight.Bold, color = color)) { append(url.substring(r)) }
    append(url.substring(r.last + 1))
}

/** The tag of link annotations in text that [LinkText] handles. */
const val LINK_TAG = "most.link"

val LinkStyle = SpanStyle(color = Color(0xFF1A73E8), textDecoration = TextDecoration.Underline)

/**
 * Text whose [LINK_TAG] annotations are links: a tap opens one through [Links.tap], a long-press
 * shows the link sheet. Touches outside a link are left to the parent, so a bubble's own long-press
 * menu and the list's scrolling keep working.
 */
@Composable
fun LinkText(
    text: AnnotatedString,
    modifier: Modifier = Modifier,
    style: TextStyle = LocalTextStyle.current,
    color: Color = Color.Unspecified,
    itemId: Long = 0,
    /** Images placed in the text, such as custom emoji (CustomEmoji.kt). */
    inlineContent: Map<String, androidx.compose.foundation.text.InlineTextContent> = emptyMap(),
) {
    val hasLinks = remember(text) { text.getStringAnnotations(LINK_TAG, 0, text.length).isNotEmpty() }
    if (!hasLinks) {
        Text(text, modifier, color = color, style = style, inlineContent = inlineContent)
        return
    }
    var layout by remember { mutableStateOf<TextLayoutResult?>(null) }
    val config = LocalViewConfiguration.current
    Text(
        text,
        modifier.pointerInput(text, itemId) {
            awaitEachGesture {
                val down = awaitFirstDown()
                val hit = layout?.let { linkAt(text, it, down.position) } ?: return@awaitEachGesture
                down.consume()
                val tapped = withTimeoutOrNull(config.longPressTimeoutMillis) {
                    while (true) {
                        val change = awaitPointerEvent().changes.firstOrNull { it.id == down.id } ?: return@withTimeoutOrNull false
                        if (!change.pressed) {
                            change.consume()
                            return@withTimeoutOrNull true
                        }
                        if ((change.position - down.position).getDistance() > config.touchSlop) return@withTimeoutOrNull false
                    }
                    @Suppress("UNREACHABLE_CODE") false
                }
                when (tapped) {
                    true -> Links.tap(hit.first, hit.second, itemId)
                    null -> {
                        Links.longPress(hit.first, hit.second, itemId)
                        // The rest of this touch belongs to the long-press.
                        while (true) {
                            val ev = awaitPointerEvent()
                            ev.changes.forEach { it.consume() }
                            if (ev.changes.none { it.pressed }) break
                        }
                    }
                    false -> {}
                }
            }
        },
        color = color,
        style = style,
        inlineContent = inlineContent,
        onTextLayout = { layout = it },
    )
}

/** The link (address, visible text) under [pos], or null. */
private fun linkAt(text: AnnotatedString, layout: TextLayoutResult, pos: Offset): Pair<String, String>? {
    val offset = layout.getOffsetForPosition(pos)
    val line = layout.getLineForOffset(offset)
    // getOffsetForPosition snaps to the nearest character: ignore touches past the line's end.
    if (pos.x > layout.getLineRight(line) + 4 || pos.x < layout.getLineLeft(line) - 4) return null
    val a = text.getStringAnnotations(LINK_TAG, offset, offset).firstOrNull()
        ?: text.getStringAnnotations(LINK_TAG, (offset - 1).coerceAtLeast(0), (offset - 1).coerceAtLeast(0)).firstOrNull()
        ?: return null
    return a.item to text.substring(a.start, a.end)
}

/**
 * The host of every link sheet (links.md): it checks each tap and long-press with the core, opens
 * what may open, and shows the link sheet or the warning sheet.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun LinkSheetHost(api: Api) {
    val platform = rememberLinkPlatform()
    val state = remember { LinkSheetState() }
    val clipboard = LocalClipboardManager.current
    var note by remember { mutableStateOf<String?>(null) }
    var inApp by remember { mutableStateOf(true) }
    fun run(action: LinkAction?) {
        when (action) {
            is LinkAction.Open -> note = platform.open(action.url, action.how, inApp)
            is LinkAction.Copy -> clipboard.setText(AnnotatedString(action.url))
            is LinkAction.Share -> platform.share(action.url)
            null -> {}
        }
    }
    LaunchedEffect(api) {
        Links.requests.collect { r ->
            val check = try { api.linkCheck(r.url, r.text, r.itemId, reputation = true) } catch (e: Exception) { e.rethrowCancellation(); null }
            check?.let { inApp = it.settings.openIn != "browser" }
            note = null
            run(state.checked(r, check))
        }
    }
    val s = state.sheet
    if (s != null) {
        ModalBottomSheet(onDismissRequest = { state.dismiss() }, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true)) {
            Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp).padding(bottom = 24.dp)) {
                if (s.warning) WarningSheet(s, run = { run(state.act(it)) }, back = { state.dismiss() })
                else LinkActionsSheet(s, inApp, note, run = { run(state.act(it)) })
            }
        }
    }
    note?.takeIf { s == null }?.let { n ->
        androidx.compose.material3.AlertDialog(onDismissRequest = { note = null }, text = { Text(n) },
            confirmButton = { TextButton(onClick = { note = null }) { Text("OK") } })
    }
}

@Composable
private fun Address(check: LinkCheck?, url: String) {
    val strong = MaterialTheme.colorScheme.onSurface
    SelectionContainer {
        Text(emphasised(url, check?.domain.orEmpty(), strong), style = MaterialTheme.typography.bodyMedium)
    }
    if (check != null && check.displayHost.isNotBlank() && check.displayHost != check.host) {
        Text("Shown as ${check.displayHost} · written ${check.host}", style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
    val target = check?.let { shownTarget(it) }
    if (check != null && target != null) {
        Spacer(Modifier.height(10.dp))
        Text("Goes to", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        SelectionContainer { Text(emphasised(target, check.finalDomain, strong), style = MaterialTheme.typography.bodyMedium) }
        Text("through ${check.displayDomain.ifBlank { check.displayHost }}", style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

@Composable
private fun Reasons(reasons: List<LinkReason>) {
    for (r in reasons) {
        Row(Modifier.padding(top = 6.dp)) {
            Text(if (r.danger) "⚠ " else "• ", color = if (r.danger) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
            Text(r.text, style = MaterialTheme.typography.bodyMedium)
        }
    }
}

@Composable
private fun WarningSheet(s: LinkSheet, run: (LinkAction) -> Unit, back: () -> Unit) {
    val c = s.check
    val blocked = c?.blocked == true
    Text(if (blocked) "This link is blocked" else "This link may not be safe", style = MaterialTheme.typography.titleLarge)
    Spacer(Modifier.height(12.dp))
    if (c != null && c.textDomain.isNotBlank()) {
        Text("The text says", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Text(c.textDomain, style = MaterialTheme.typography.bodyLarge, fontWeight = FontWeight.SemiBold)
        Spacer(Modifier.height(10.dp))
    }
    Text("It goes to", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
    Address(c, c?.url?.ifBlank { null } ?: s.request.url)
    Spacer(Modifier.height(12.dp))
    Text("Why", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
    Reasons(c?.reasons.orEmpty())
    Spacer(Modifier.height(20.dp))
    Button(onClick = back, modifier = Modifier.fillMaxWidth()) { Text("Go back") }
    if (blocked) {
        TextButton(onClick = { run(LinkAction.Copy(s.request.url)) }, modifier = Modifier.fillMaxWidth()) { Text("Copy link") }
    } else {
        TextButton(onClick = { run(LinkAction.Open(c?.url?.ifBlank { null } ?: s.request.url, LinkOpenHow.Default)) },
            modifier = Modifier.fillMaxWidth()) { Text("Open anyway", color = MaterialTheme.colorScheme.error) }
    }
}

@OptIn(androidx.compose.foundation.layout.ExperimentalLayoutApi::class)
@Composable
private fun LinkActionsSheet(s: LinkSheet, inApp: Boolean, note: String?, run: (LinkAction) -> Unit) {
    val c = s.check
    val url = c?.url?.ifBlank { null } ?: s.request.url
    Text(c?.displayDomain?.ifBlank { null } ?: c?.displayHost?.ifBlank { null } ?: "Link", style = MaterialTheme.typography.titleMedium)
    Spacer(Modifier.height(8.dp))
    Address(c, url)
    if (c != null && c.reasons.isNotEmpty()) {
        Spacer(Modifier.height(8.dp))
        Reasons(c.reasons)
    }
    if (c?.safeBrowsing == "unavailable") {
        Text("Safe Browsing could not be reached", style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 6.dp))
    }
    note?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 6.dp)) }
    Spacer(Modifier.height(16.dp))
    val blocked = c?.blocked == true
    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        if (!blocked) Button(onClick = { run(LinkAction.Open(url, LinkOpenHow.Default)) }) { Text("Open") }
        OutlinedButton(onClick = { run(LinkAction.Copy(url)) }) { Text("Copy link") }
        OutlinedButton(onClick = { run(LinkAction.Share(url)) }) { Text("Share") }
    }
    if (!blocked && (c == null || c.kind == "web")) {
        Spacer(Modifier.height(4.dp))
        if (inApp) TextButton(onClick = { run(LinkAction.Open(url, LinkOpenHow.BrowserApp)) }) { Text("Open in browser app") }
        else TextButton(onClick = { run(LinkAction.Open(url, LinkOpenHow.InAppBrowser)) }) { Text("Open in in-app browser") }
        TextButton(onClick = { run(LinkAction.Open(url, LinkOpenHow.AppOnly)) }) { Text("Open in an app") }
        val target = c?.let { shownTarget(it) }
        if (target != null) TextButton(onClick = { run(LinkAction.Open(target, LinkOpenHow.Default)) }) { Text("Open the target directly") }
    }
}

/** Plain text with its URLs as [LINK_TAG] links, for [LinkText]. */
fun linkify(text: String): AnnotatedString = buildAnnotatedString {
    var at = 0
    for ((range, url) in findLinks(text)) {
        append(text.substring(at, range.first))
        pushStringAnnotation(LINK_TAG, url)
        withStyle(LinkStyle) { append(text.substring(range)) }
        pop()
        at = range.last + 1
    }
    append(text.substring(at))
}
