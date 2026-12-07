package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch

/** The Safe Browsing switch's privacy note (links.md "Settings"). */
const val SAFE_BROWSING_NOTE =
    "Only a short piece of a scrambled fingerprint of each link is sent to Google, never the link. " +
        "Google still sees your IP address. Needs your own API key."

/** Settings → Privacy & security's Links section (links.md "Settings"). */
@Composable
fun LinkSettingsSection(api: Api) {
    var s by remember { mutableStateOf<LinkSettings?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var keyField by remember { mutableStateOf("") }
    var editingKey by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api) {
        s = try { api.linkSettings() } catch (e: Exception) { e.rethrowCancellation(); null }
    }
    fun set(warn: Boolean? = null, openIn: String? = null, unwrap: Boolean? = null, safeBrowsing: Boolean? = null, key: String? = null) {
        scope.launch {
            try {
                s = api.setLinkSettings(warn, openIn, unwrap, safeBrowsing, key)
                error = null
            } catch (e: Exception) {
                e.rethrowCancellation(); error = e.message
            }
        }
    }
    val v = s ?: LinkSettings()
    val ready = s != null
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp)) {
        Text("Links", style = MaterialTheme.typography.titleSmall, color = MaterialTheme.colorScheme.primary)
        Spacer(Modifier.size(6.dp))
        LinkSwitchRow("Warn about suspicious links",
            "Shows a warning before opening a link whose text and address differ, or that uses other tricks. Checked on this phone.",
            v.warn, ready) { set(warn = it) }
        Text("Open links in", style = MaterialTheme.typography.bodyLarge, modifier = Modifier.padding(top = 6.dp))
        for ((value, label, note) in listOf(
            Triple("custom_tab", "In-app browser", "Chrome Custom Tabs, with Chrome's own Safe Browsing protection and your browser's sign-ins"),
            Triple("browser", "Browser app", "Your default browser, outside mux"),
        )) {
            Row(Modifier.fillMaxWidth().clickable(enabled = ready) { set(openIn = value) }.padding(vertical = 2.dp),
                verticalAlignment = Alignment.CenterVertically) {
                RadioButton(selected = v.openIn == value, onClick = { set(openIn = value) }, enabled = ready)
                Column {
                    Text(label)
                    Text(note, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
        }
        Text("Links that an app on this phone is the official handler for open in that app.",
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        LinkSwitchRow("Check links with Google Safe Browsing", SAFE_BROWSING_NOTE, v.safeBrowsing, ready) { set(safeBrowsing = it) }
        if (v.safeBrowsing || v.hasKey) {
            if (editingKey) {
                OutlinedTextField(keyField, { keyField = it }, label = { Text("Safe Browsing key") }, singleLine = true,
                    visualTransformation = PasswordVisualTransformation(), modifier = Modifier.fillMaxWidth())
                Row {
                    TextButton(onClick = { set(key = keyField); keyField = ""; editingKey = false }) { Text("Save") }
                    TextButton(onClick = { keyField = ""; editingKey = false }) { Text("Cancel") }
                }
            } else {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(if (v.hasKey) "Safe Browsing key added" else "No Safe Browsing key yet: the check is skipped",
                        style = MaterialTheme.typography.bodySmall, modifier = Modifier.weight(1f))
                    TextButton(onClick = { editingKey = true }) { Text(if (v.hasKey) "Change" else "Add key") }
                    if (v.hasKey) TextButton(onClick = { set(key = "") }) { Text("Remove") }
                }
                Text("Create the key yourself in the Google Cloud console: enable the Safe Browsing API and create an API key for it.",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
        LinkSwitchRow("Unwrap tracking redirects when showing the link",
            "Shows where Google, Outlook and other redirect links really lead, read from the link itself with no request",
            v.unwrap, ready) { set(unwrap = it) }
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
    }
}

@Composable
private fun LinkSwitchRow(title: String, summary: String, checked: Boolean, enabled: Boolean, onChange: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Text(title, style = MaterialTheme.typography.bodyLarge)
            Text(summary, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Spacer(Modifier.width(12.dp))
        Switch(checked = checked, enabled = enabled, onCheckedChange = onChange)
    }
}
