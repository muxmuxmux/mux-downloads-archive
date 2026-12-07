package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

// The mux voices in Talk settings and the talk area (talk-mode.md "mux voices").

internal fun megabytes(bytes: Long): String = "${(bytes + 500_000) / 1_000_000} MB"

/** The download row: what it costs, its progress, and the choices of its current state. */
@Composable
internal fun MuxVoicesDownloadRow(onNotNow: (() -> Unit)? = null) {
    val colors = MaterialTheme.colorScheme
    Column(Modifier.fillMaxWidth()) {
        when (val s = MuxVoices.state) {
            MuxVoicesState.Unavailable, is MuxVoicesState.Installed -> {}
            is MuxVoicesState.NotInstalled -> Row(verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Text("mux voices: Kristin and John")
                    Text(if (s.savedBytes > 0) "${megabytes(s.savedBytes)} of ${megabytes(MuxVoices.downloadBytes)} saved. English; works offline once downloaded."
                        else "English, ${megabytes(MuxVoices.downloadBytes)} download. Works offline once downloaded.",
                        style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                }
                if (onNotNow != null) TextButton(onClick = onNotNow) { Text("Not now") }
                TextButton(onClick = { MuxVoices.requestDownload() }) { Text(if (s.savedBytes > 0) "Continue" else "Get mux voices") }
            }
            MuxVoicesState.AskMobileData -> Column {
                Text("You're on mobile data. Download ${megabytes(MuxVoices.downloadBytes)} now?", style = MaterialTheme.typography.bodyMedium)
                Row {
                    TextButton(onClick = { MuxVoices.waitForWifi() }) { Text("Wait for Wi-Fi") }
                    TextButton(onClick = { MuxVoices.useMobileData() }) { Text("Use mobile data") }
                }
            }
            MuxVoicesState.WaitingForWifi -> Row(verticalAlignment = Alignment.CenterVertically) {
                Text("mux voices will download on Wi-Fi.", Modifier.weight(1f), style = MaterialTheme.typography.bodySmall)
                TextButton(onClick = { MuxVoices.useMobileData() }) { Text("Use mobile data") }
                TextButton(onClick = { MuxVoices.cancel() }) { Text("Cancel") }
            }
            is MuxVoicesState.Downloading -> Column {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text("Downloading mux voices… ${megabytes(s.done)} of ${megabytes(s.total)}", Modifier.weight(1f),
                        style = MaterialTheme.typography.bodySmall)
                    TextButton(onClick = { MuxVoices.cancel() }) { Text("Cancel") }
                }
                LinearProgressIndicator(progress = { if (s.total > 0) s.done.toFloat() / s.total else 0f }, modifier = Modifier.fillMaxWidth())
            }
            is MuxVoicesState.Failed -> Row(verticalAlignment = Alignment.CenterVertically) {
                Text(s.reason, Modifier.weight(1f), style = MaterialTheme.typography.bodySmall, color = colors.error)
                TextButton(onClick = { MuxVoices.requestDownload() }) { Text("Retry") }
                if (s.savedBytes > 0) TextButton(onClick = { MuxVoices.delete() }) { Text("Delete") }
            }
        }
    }
}

/**
 * The voice choices of Talk settings: the mux voices (or their download), System voice, then the
 * installed system voices by language. The marked row is the voice [pref] resolves to.
 */
@Composable
internal fun TalkVoiceChoices(
    pref: String,
    systemVoices: List<TalkVoice>,
    onPick: (String) -> Unit,
    onPreview: (String) -> Unit,
) {
    val installed = MuxVoices.installed
    val route = resolveTalkVoice(pref, installed)
    @Composable
    fun row(label: String, detail: String?, id: String, selected: Boolean) {
        Row(Modifier.fillMaxWidth().clickable { onPick(id) }, verticalAlignment = Alignment.CenterVertically) {
            RadioButton(selected = selected, onClick = { onPick(id) })
            Column(Modifier.weight(1f)) {
                Text(label)
                detail?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant) }
            }
            TextButton(onClick = { onPreview(id) }) { Text("Preview") }
        }
    }
    if (MuxVoices.state != MuxVoicesState.Unavailable) {
        Text("mux voices", style = MaterialTheme.typography.labelLarge, modifier = Modifier.padding(top = 6.dp))
        if (installed) {
            for (v in MuxVoiceList) row(v.name, v.description, v.id, route.mux && route.voice == v.id)
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text("${megabytes((MuxVoices.state as? MuxVoicesState.Installed)?.bytes ?: 0)} on this device",
                    Modifier.weight(1f).padding(start = 12.dp), style = MaterialTheme.typography.bodySmall)
                TextButton(onClick = { MuxVoices.delete() }) { Text("Delete") }
            }
        } else MuxVoicesDownloadRow()
    }
    Text("System voices", style = MaterialTheme.typography.labelLarge, modifier = Modifier.padding(top = 6.dp))
    row("System voice", "The voice chosen in the device's text-to-speech settings", TalkSettings.SYSTEM_VOICE, !route.mux && route.voice.isBlank())
    for ((language, group) in talkVoiceGroups(systemVoices, deviceLanguage())) {
        Text(language, style = MaterialTheme.typography.labelMedium, modifier = Modifier.padding(top = 4.dp, start = 12.dp))
        for (v in group) row(v.label, null, v.id, !route.mux && route.voice == v.id)
    }
}
