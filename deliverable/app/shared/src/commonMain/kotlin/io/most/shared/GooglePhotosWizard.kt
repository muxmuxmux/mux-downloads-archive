package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch

// The Setup wizard (google-photos.md "Setup"): what this does, the phone's permissions, then the
// Takeout browser, where most signs in, fills in the export and says Done. The first two steps are
// here; the rest are the browser's panel.

/** The wizard's own steps; the browser carries on with sign-in, the automatic setup and Done. */
enum class WizardStep { Intro, Permissions }

/** The step after [step], or null when the browser opens. */
fun wizardNext(step: WizardStep): WizardStep? = when (step) {
    WizardStep.Intro -> WizardStep.Permissions
    WizardStep.Permissions -> null
}

/** The wizard's "What this does", one point per line. */
val WizardIntro = listOf(
    "mux reads who's in your photos, and where and when they were taken, so it can show photos with people, the places " +
        "you've been together and how long you've known someone.",
    "Google offers this only through Takeout, so mux asks Google for a monthly export.",
    "Only the photo info is kept. Photos and videos are never stored.",
    "With .zip exports mux downloads just the small info files when Google allows it. Otherwise it streams the whole " +
        "export once and discards the photos as it reads.",
)

/** One permission the wizard asks for, with what skipping it limits. */
data class WizardPermission(val title: String, val why: String, val granted: Boolean, val skipped: String)

/** The wizard's permissions, in the order they are asked. */
fun wizardPermissions(location: Boolean, notifications: Boolean): List<WizardPermission> = listOf(
    WizardPermission("Photo locations", "Reads where the photos on this phone were taken, for the Map and places.",
        location, "Without it, the phone's own photos have no place."),
    WizardPermission("Notifications", "Shows the progress while an export downloads.",
        notifications, "Without it, downloads run without a notification."),
)

/** The Done step's text in the browser (also SetupDoneText). */
const val WizardExpect = "The first export can take hours to days."

/** The wizard, from Settings → Google Photos → Set up, or Accounts → Add → Google Photos. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun GPhotosWizard(api: Api, onDismiss: () -> Unit) {
    var step by remember { mutableStateOf(WizardStep.Intro) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val library by GPhotosHook.libraryAccess.collectAsState()
    val location by GPhotosHook.locationAccess.collectAsState()
    val notifications by GPhotosHook.notificationsAccess.collectAsState()
    var asked by remember { mutableStateOf(false) }
    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 20.dp).padding(bottom = 24.dp).verticalScroll(rememberScrollState())) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                NetworkIcon(GPhotosNetwork, 24)
                Spacer(Modifier.width(10.dp))
                Text(if (step == WizardStep.Intro) "Google Photos" else "Permissions", style = MaterialTheme.typography.titleLarge)
            }
            Spacer(Modifier.height(12.dp))
            when (step) {
                WizardStep.Intro -> for (line in WizardIntro) {
                    Text("• $line", style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(vertical = 4.dp))
                }
                WizardStep.Permissions -> {
                    Text("Photos", style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.SemiBold)
                    Text(library.images.label(), style = MaterialTheme.typography.bodyMedium)
                    Text("Videos", style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.SemiBold,
                        modifier = Modifier.padding(top = 8.dp))
                    Text(library.videos.label(), style = MaterialTheme.typography.bodyMedium)
                    Text("Access lets mux find originals on this phone for your Google Photos entries.",
                        style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(top = 8.dp))
                    if (GPhotosHook.requestMediaAccess != null) {
                        Button(onClick = { GPhotosHook.requestMediaAccess?.invoke() },
                            modifier = Modifier.fillMaxWidth().padding(top = 8.dp)) { Text(mediaAccessAction(library)) }
                    }
                    Text("You can continue with limited access and change it later in Google Photos settings.",
                        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                        modifier = Modifier.padding(top = 8.dp))
                    for (p in wizardPermissions(location, notifications)) {
                        Text((if (p.granted) "✓ " else "") + p.title, style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.SemiBold,
                            modifier = Modifier.padding(top = 8.dp))
                        Text(p.why, style = MaterialTheme.typography.bodyMedium)
                        if (asked && !p.granted) Text(p.skipped, style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    if (!asked && GPhotosHook.requestOptionalSetupPermissions != null &&
                        (!notifications || (library.images != MediaScope.Unavailable && !location))) {
                        TextButton(onClick = { GPhotosHook.requestOptionalSetupPermissions?.invoke { asked = true } }) {
                            Text("Allow optional permissions")
                        }
                    }
                }
            }
            Row(Modifier.padding(top = 16.dp), verticalAlignment = Alignment.CenterVertically) {
                TextButton(onClick = onDismiss) { Text("Cancel") }
                Spacer(Modifier.weight(1f))
                Button(onClick = {
                    val next = wizardNext(step)
                    if (next != null) step = next
                    else scope.launch {
                        try {
                            gphotosStartSetup(api)
                            onDismiss()
                        } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
                    }
                }) { Text("Continue") }
            }
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
        }
    }
}
