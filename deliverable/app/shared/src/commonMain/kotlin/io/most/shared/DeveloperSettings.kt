package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.FilterChip
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch

internal enum class DeveloperFlag(val key: String, val label: String, val summary: String) {
    WhatsNew("developer.whats_new", WhatsNewTitle, "Show update notes in More when this build includes them"),
}

/** Experimental flags are local preferences outside the exchange and portable archive allowlists. */
internal class DeveloperFlags {
    private var enabled by mutableStateOf(emptySet<DeveloperFlag>())
    var loaded by mutableStateOf(false)
        private set
    var saving by mutableStateOf(false)
        private set
    var error by mutableStateOf<String?>(null)
        private set

    fun isEnabled(flag: DeveloperFlag): Boolean = flag in enabled

    fun whatsNew(checklist: QaChecklist?): QaChecklist? =
        checklist.takeIf { isEnabled(DeveloperFlag.WhatsNew) }

    suspend fun load(api: Api) {
        try {
            val prefs = api.prefs()
            enabled = DeveloperFlag.entries.filterTo(mutableSetOf()) { prefs[it.key] == "1" }
        } catch (e: Exception) {
            e.rethrowCancellation()
            error = "Couldn't read developer settings."
        }
        loaded = true
    }

    suspend fun set(api: Api, flag: DeveloperFlag, on: Boolean) {
        if (!loaded || saving) return
        saving = true
        error = null
        try {
            api.setPref(key = flag.key, value = if (on) "1" else "0")
            enabled = if (on) enabled + flag else enabled - flag
        } catch (e: Exception) {
            e.rethrowCancellation()
            error = "Couldn't save developer settings."
        } finally {
            saving = false
        }
    }
}

internal val LocalDeveloperFlags = staticCompositionLocalOf<DeveloperFlags?> { null }

@Composable
internal fun rememberDeveloperFlags(api: Api): DeveloperFlags {
    val flags = remember(api) { DeveloperFlags() }
    LaunchedEffect(api, flags) { flags.load(api) }
    return flags
}

@Composable
internal fun DeveloperSettingsRows(api: Api, nav: SettingsNav) {
    SettingsLinkRow("logs", nav, summary = SettingsSection.Logs.summary)
    SettingsLinkRow("app-health", nav, summary = SettingsSection.Performance.summary)
    val scope = rememberCoroutineScope()
    if (feedbackPlatform == "android") {
        SettingsSwitchRow("Shake to send feedback", "Shake the phone to open a feedback report you can email",
            checked = FeedbackSettings.shake, enabled = !FeedbackSettings.saving,
            onChange = { value -> scope.launch { FeedbackSettings.set(api, value) } })
        if (FeedbackSettings.shake) {
            Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                Text("Shake sensitivity", style = MaterialTheme.typography.bodyLarge)
                Text("How firm a back-and-forth shake opens feedback", style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    for (level in ShakeSensitivity.entries) {
                        FilterChip(selected = FeedbackSettings.sensitivity == level, enabled = !FeedbackSettings.saving,
                            onClick = { scope.launch { FeedbackSettings.setSensitivity(api, level) } },
                            label = { Text(level.label) })
                    }
                }
            }
        }
    }
    val flags = LocalDeveloperFlags.current ?: return
    SettingsHeader("Experimental")
    for (flag in DeveloperFlag.entries) {
        SettingsSwitchRow(flag.label, flag.summary, checked = flags.isEnabled(flag),
            enabled = flags.loaded && !flags.saving, onChange = { value -> scope.launch { flags.set(api, flag, value) } })
    }
    flags.error?.let {
        Text(it, Modifier.padding(horizontal = 16.dp, vertical = 8.dp), color = MaterialTheme.colorScheme.error)
    }
}
