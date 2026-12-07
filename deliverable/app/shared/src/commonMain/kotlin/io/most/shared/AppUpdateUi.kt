package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch

/** The "Update available" card (apps.md "Direct Android updates"); nothing without an update to show. */
@Composable
fun AppUpdateCard() {
    val updater = AppUpdates.updater.collectAsState().value ?: return
    val state by updater.state.collectAsState()
    val offer = state.offer
    if (!state.showCard || offer == null) return
    val scope = rememberCoroutineScope()
    val uri = LocalUriHandler.current
    Card(Modifier.fillMaxWidth().padding(12.dp)) {
        Column(Modifier.padding(12.dp)) {
            Text("Update available: ${offer.version}", style = MaterialTheme.typography.titleSmall)
            val notes = state.notes
            if (notes != null) {
                Text(notes, style = MaterialTheme.typography.bodySmall,
                    modifier = Modifier.padding(top = 4.dp).heightIn(max = 160.dp).verticalScroll(rememberScrollState()))
            } else {
                TextButton(onClick = { runCatching { uri.openUri(offer.pageUrl) } }) { Text("Release notes") }
            }
            autoInstallNote(state)?.let {
                Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.padding(top = 4.dp))
            }
            state.error?.let {
                Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error,
                    modifier = Modifier.padding(top = 4.dp))
            }
            Row(Modifier.fillMaxWidth().padding(top = 6.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                when (state.status) {
                    AppUpdateState.Status.Ready -> Button(onClick = { scope.launch { updater.install() } }) { Text("Install") }
                    AppUpdateState.Status.Available -> Button(onClick = { scope.launch { updater.download() } }) {
                        Text(if (state.metered) "Download (uses mobile data)" else "Download")
                    }
                    AppUpdateState.Status.Downloading -> Text("Downloading…", style = MaterialTheme.typography.bodyMedium,
                        modifier = Modifier.padding(vertical = 10.dp))
                    AppUpdateState.Status.Installing -> Text("Installing…", style = MaterialTheme.typography.bodyMedium,
                        modifier = Modifier.padding(vertical = 10.dp))
                    else -> {}
                }
                TextButton(onClick = { updater.dismiss() }) { Text("Not now") }
            }
        }
    }
}

/** Settings → About's update rows; nothing outside the direct Android edition. */
@Composable
fun AppUpdateRows(
    row: @Composable (title: String, summary: String, onClick: (() -> Unit)?) -> Unit,
    switchRow: @Composable (title: String, summary: String, checked: Boolean, onChange: (Boolean) -> Unit) -> Unit,
) {
    val updater = AppUpdates.updater.collectAsState().value ?: return
    val state by updater.state.collectAsState()
    if (!state.enabled) {
        row("Updates", "Updates are off for development builds", null)
        return
    }
    AppUpdateCard()
    val scope = rememberCoroutineScope()
    val summary = when (state.status) {
        AppUpdateState.Status.Checking -> "Checking…"
        AppUpdateState.Status.UpToDate -> "mux is up to date" + (state.lastCheckMs?.let { " · " + checkedAgo(it) } ?: "")
        AppUpdateState.Status.Failed -> state.error ?: "The check failed"
        AppUpdateState.Status.Idle -> state.lastCheckMs?.let(::checkedAgo) ?: "Not checked yet"
        else -> state.offer?.let { "Version ${it.version} is available" } ?: ""
    }
    row("Check for updates", summary) { scope.launch { updater.check() } }
    switchRow("Automatically check for updates", "Every few hours, from GitHub Releases", state.autoCheck) { updater.setAutoCheck(it) }
    if (state.silentSupported) {
        switchRow("Install updates automatically",
            "Without asking, when mux is idle and nothing is sending", state.autoInstall) { updater.setAutoInstall(it) }
    }
}

/** The first update after a browser install: Android needs the user once, then mux updates itself. */
internal const val FIRST_UPDATE_NOTE =
    "The first update needs your OK: tap Install, allow mux to install apps, then confirm. Later updates install by themselves."

/** The card's one line about automatic installs for a ready update; null when there is nothing to say. */
internal fun autoInstallNote(state: AppUpdateState): String? = when {
    state.status != AppUpdateState.Status.Ready -> null
    // The error line (such as "Allow mux to install apps, then tap Install again") says it already.
    state.error != null -> null
    state.silentSupported && state.autoInstall && !state.installAllowed -> FIRST_UPDATE_NOTE
    state.confirm -> "Android asked to confirm this update. Tap Install."
    !state.silentSupported || !state.autoInstall -> null
    state.waiting != null -> "Installs by itself when mux is idle. Waiting: ${state.waiting.replaceFirstChar { it.lowercase() }}."
    else -> "Installs by itself when mux is idle."
}

private fun checkedAgo(at: Long): String {
    val minutes = ((nowMillis() - at) / 60_000).coerceAtLeast(0)
    return when {
        minutes < 1 -> "Checked just now"
        minutes < 60 -> "Checked $minutes min ago"
        minutes < 48 * 60 -> "Checked ${minutes / 60} h ago"
        else -> "Checked ${minutes / (24 * 60)} days ago"
    }
}
