package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch

// The import bar in a Takeout export email's conversation, and its chip in the hub
// (google-photos.md "In the email's conversation"): a shortcut to the same state as Settings.

/** The latest Google Photos status, shared by the hub chips, the import bars and Settings. */
object GPhotosState {
    val status = MutableStateFlow<GPhotosStatus?>(null)
}

/** Keeps [GPhotosState] current: at start, and whenever the core says Google Photos or mail changed. */
@Composable
fun GPhotosStatusSync(api: Api) {
    LaunchedEffect(api) {
        suspend fun load() {
            try { GPhotosState.status.value = api.gphotosStatus() } catch (e: Exception) { e.rethrowCancellation() }
        }
        load()
        // New mail can bring an export email; a burst of it reloads at most every 15 seconds.
        var lastMail = 0L
        api.client.events.collect {
            when (it.type()) {
                "gphotos.changed" -> load()
                "item.added" -> if (nowMillis() - lastMail > 15_000) { lastMail = nowMillis(); load() }
            }
        }
    }
}

/** The Google Photos account's error text while an export waits for a sign-in (the core's gphotos.SignInError). */
const val GPhotosSignInError = "Sign in to download the new Google Photos export"

/** What an export's bar says. */
enum class ExportBarKind { Ready, Downloading, Imported, Paused, Failed, Expired }

data class ExportBar(
    val kind: ExportBarKind,
    val title: String,
    /** One line per part while downloading, or the error. */
    val lines: List<String> = emptyList(),
    /** The hub chip: "Export ready", "Importing", "Imported", "Needs attention", "Expired". */
    val chip: String,
    /** Google wants a new sign-in: the button is Sign in again. */
    val signIn: Boolean = false,
)

private val activeStates = setOf("reading", "waiting", "queued")

/** The bar of export [e], from its parts and the index's numbers. */
fun exportBar(e: GPhotosExport, parts: List<GPhotosPart>, stats: GPhotosStats, auto: String = ""): ExportBar {
    val mine = parts.filter { it.exportId == e.id }.sortedBy { it.index }
    val active = mine.filter { it.state in activeStates && !(it.state == "queued" && it.error.isNotBlank()) }
    val failed = mine.filter { it.state == "failed" || it.state == "sign_in" || (it.state == "queued" && it.error.isNotBlank()) }
    val done = mine.count { it.state == "done" }
    fun lineOf(p: GPhotosPart): String = "Part ${p.index + 1} · " + io.most.shared.partLine(p).substringAfter(" · ")
    val imported = ExportBar(ExportBarKind.Imported,
        "Imported · ${stats.photos} photos · ${stats.people} people · ${stats.places} places", emptyList(), "Imported")
    return when {
        e.complete -> imported
        active.isNotEmpty() -> ExportBar(ExportBarKind.Downloading, "Google Photos export · importing" +
            (if (done > 0) " · $done read" else ""), mine.filter { it.state != "done" }.map(::lineOf), "Importing")
        !e.expired && (auto == "sign_in" || failed.any { it.state == "sign_in" && !it.resumeInBrowser }) ->
            ExportBar(ExportBarKind.Failed, "Sign in to Google to download this export", listOf(GPhotosSignInError), "Needs attention",
                signIn = true)
        !e.expired && failed.isNotEmpty() && failed.all { it.resumeInBrowser } ->
            ExportBar(ExportBarKind.Paused, "Google Photos export paused", failed.map(::lineOf), "Paused")
        failed.isNotEmpty() && !e.expired -> ExportBar(ExportBarKind.Failed, "Google Photos export · a part needs attention",
            failed.map(::lineOf), "Needs attention")
        done > 0 && (e.parts == 0 || done >= e.parts) -> imported
        e.expired -> ExportBar(ExportBarKind.Expired, "Links expired — request a new export", emptyList(), "Expired")
        else -> ExportBar(ExportBarKind.Ready, "Google Photos export" + (if (e.parts > 0) " · ${e.parts} parts" else "") +
            (if (done > 0) " · $done read" else "") + " · expires ${shortDate(e.expires)}", emptyList(), "Export ready")
    }
}

/**
 * Whether export [e]'s unfinished parts were all stopped by the user or wait for a sign-in: the bar
 * offers Resume (fast), which signs in once and reads only those parts, from where they stopped.
 */
fun stoppedOnly(e: GPhotosExport, parts: List<GPhotosPart>): Boolean {
    val open = parts.filter { it.exportId == e.id && it.state != "done" }
    return open.isNotEmpty() && open.all { (it.state == "queued" && it.error.isNotBlank()) || it.state == "sign_in" }
}

/** The export whose email is in conversation [conversationIds], if any. */
fun exportOf(status: GPhotosStatus?, conversationIds: Collection<Long>): GPhotosExport? =
    status?.exports?.firstOrNull { it.conversationId != 0L && it.conversationId in conversationIds }

/** The hub chip of a thread whose conversations hold an export email, or null. */
@Composable
fun GPhotosHubChip(conversationIds: Collection<Long>) {
    val status by GPhotosState.status.collectAsState()
    val e = exportOf(status, conversationIds) ?: return
    val bar = exportBar(e, status?.parts.orEmpty(), status?.stats ?: GPhotosStats(), status?.auto?.get(e.id).orEmpty())
    val color = when (bar.kind) {
        ExportBarKind.Failed -> MaterialTheme.colorScheme.errorContainer
        ExportBarKind.Expired -> MaterialTheme.colorScheme.surfaceVariant
        else -> MaterialTheme.colorScheme.primaryContainer
    }
    Box(Modifier.padding(horizontal = 4.dp).clip(RoundedCornerShape(8.dp)).background(color).padding(horizontal = 6.dp, vertical = 1.dp)) {
        Text(bar.chip, style = MaterialTheme.typography.labelSmall)
    }
}

/** One part's row: its number, its state, its own progress, and what was fetched. */
fun gphotosPartRow(index: Int, p: GPhotosPart?): StatusRow {
    val label = "Part ${index + 1}"
    if (p == null) return StatusRow("part-$index", label, "not started")
    val (state, tone) = when (p.state) {
        "done" -> "done" to StatusTone.Success
        "reading" -> (if (p.mode == "ranges") "precision" else "streaming") to StatusTone.Normal
        "waiting" -> p.error.ifBlank { "waiting" } to StatusTone.Warning
        "queued" -> if (p.error.isNotBlank()) "stopped" to StatusTone.Warning else "queued" to StatusTone.Normal
        "sign_in" -> if (p.resumeInBrowser) "ready to resume" to StatusTone.Warning else "needs sign-in" to StatusTone.Error
        "failed" -> "failed: ${p.error}" to StatusTone.Error
        else -> p.state to StatusTone.Normal
    }
    val progress = when (p.state) {
        "done", "reading", "waiting" -> StatusProgress(partFraction(p))
        "queued", "sign_in", "failed" -> if (p.bytes > 0 || p.sidecars > 0) StatusProgress(partFraction(p)) else null
        else -> null
    }
    val detail = if (p.fetched > 0) "${bytesRead(p.fetched)} fetched" else ""
    return StatusRow("part-$index", label, state, progress, tone, detail)
}

/** Every part the export has, known or not yet handed over, in order. */
fun gphotosPartRows(e: GPhotosExport, parts: List<GPhotosPart>): List<StatusRow> {
    val mine = parts.filter { it.exportId == e.id && it.index >= 0 }.associateBy { it.index }
    val n = maxOf(e.parts, (mine.keys.maxOrNull() ?: -1) + 1)
    return (0 until n).map { gphotosPartRow(it, mine[it]) }
}

/** How much of export [e] is read, 0..1, over all its parts. */
fun exportFraction(e: GPhotosExport, parts: List<GPhotosPart>): Float {
    val mine = parts.filter { it.exportId == e.id && it.index >= 0 }
    val n = maxOf(e.parts, (mine.maxOfOrNull { it.index } ?: -1) + 1)
    return if (n == 0) 0f else (mine.sumOf { partFraction(it).toDouble() } / n).toFloat().coerceIn(0f, 1f)
}

/** What the export's bar does when tapped: the platform's actions, passed in so the mapping is testable. */
data class GPhotosBarActions(
    val open: () -> Unit = {},
    val stop: () -> Unit = {},
    val settings: () -> Unit = {},
)

/**
 * The export's [ChatStatusBar] (google-photos.md "In the email's conversation"): collapsed, one line
 * such as "Importing · 3 of 13 · 21%"; expanded, one row per part.
 */
fun gphotosStatusBar(e: GPhotosExport, s: GPhotosStatus, actions: GPhotosBarActions = GPhotosBarActions(), canOpen: Boolean = true): StatusBarState {
    val bar = exportBar(e, s.parts, s.stats, s.auto[e.id].orEmpty())
    val rows = gphotosPartRows(e, s.parts)
    val done = rows.count { it.state == "done" }
    val n = rows.size
    val fraction = exportFraction(e, s.parts)
    val pct = (fraction * 100).toInt()
    val settings = StatusAction("Google Photos settings", actions.settings)
    val base = StatusBarState(key = "gphotos", title = bar.title, icon = GPhotosNetwork, rows = rows, actions = listOf(settings))
    return when (bar.kind) {
        ExportBarKind.Downloading -> base.copy(title = "Importing", summary = (if (n > 0) "$done of $n · " else "") + "$pct%" +
            (s.downloadsWaitFor()?.let { " · waiting for $it" } ?: ""),
            progress = StatusProgress(if (n > 0) fraction else null), actions = listOf(StatusAction("Stop", actions.stop), settings))
        ExportBarKind.Paused -> base.copy(tone = StatusTone.Warning, summary = if (n > 0) "$done of $n" else "",
            primary = if (canOpen) StatusAction("Resume (fast)", actions.open) else null)
        ExportBarKind.Failed -> base.copy(tone = StatusTone.Error, summary = if (n > 0) "$done of $n" else "",
            primary = if (canOpen) StatusAction(if (bar.signIn) "Sign in again" else if (stoppedOnly(e, s.parts)) "Resume (fast)" else "Retry", actions.open) else null)
        ExportBarKind.Imported -> base.copy(done = true, dismissKey = "gphotos-done:${e.id}", tone = StatusTone.Success, rows = emptyList(), actions = emptyList())
        ExportBarKind.Expired -> base.copy(done = true, dismissKey = "gphotos-expired:${e.id}", tone = StatusTone.Warning, rows = emptyList(), actions = emptyList())
        ExportBarKind.Ready -> base.copy(primary = if (canOpen) StatusAction("Download in mux", actions.open) else null)
    }
}

/** The import bar above an export email's conversation: the standard [ChatStatusBar]. */
@Composable
fun GPhotosExportBar(api: Api, conversationId: Long, modifier: Modifier = Modifier) {
    val status by GPhotosState.status.collectAsState()
    val e = exportOf(status, listOf(conversationId)) ?: return
    val s = status ?: return
    val scope = rememberCoroutineScope()
    val state = gphotosStatusBar(e, s, GPhotosBarActions(
        open = { GPhotosHook.openExport?.invoke(e.links, e.id) },
        stop = { scope.launch { try { api.gphotosCancel() } catch (x: Exception) { x.rethrowCancellation() } } },
        settings = { AppNavigation.request(NavRequest.Settings(SettingsSection.GooglePhotos.key)) },
    ), canOpen = GPhotosHook.openExport != null)
    ChatStatusBar(state, modifier)
}
