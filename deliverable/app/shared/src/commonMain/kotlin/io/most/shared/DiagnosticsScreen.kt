package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

// Diagnostics (login-and-health.md "Diagnostics"): one page, from the hub's overflow menu, for the
// logs, feedback and the performance and battery diagnostics.

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun DiagnosticsScreen(onBack: () -> Unit, onLogs: () -> Unit, onPerformance: () -> Unit) {
    Scaffold(topBar = {
        TopAppBar(title = { Text("Diagnostics") }, navigationIcon = { BackIconButton(onBack) })
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize().verticalScroll(rememberScrollState())) {
            DiagnosticsRow(SettingsSection.Performance.title, SettingsSection.Performance.summary, onPerformance)

            DiagnosticsRow("Logs", "Core, bridge and app logs: filter, search, copy and share", onLogs)
            DiagnosticsRow(
                "Send feedback",
                "Email a report to $FEEDBACK_ADDRESS. You review it and send it yourself.",
            ) { FeedbackHost.open() }
        }
    }
}

@Composable
internal fun DiagnosticsRow(title: String, summary: String, onClick: () -> Unit) {
    Column(Modifier.fillMaxWidth().clickable(onClick = onClick).padding(horizontal = 16.dp, vertical = 12.dp)) {
        Text(title, style = MaterialTheme.typography.bodyLarge)
        Text(summary, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
    HorizontalDivider()
}
