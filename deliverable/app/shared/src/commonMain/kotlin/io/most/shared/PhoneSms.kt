package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.MutableStateFlow

const val PhoneSmsNetwork = "androidsms"

enum class PhoneSmsAccess { Unavailable, Off, NeedsAccess, Enabled }

object PhoneSmsHook {
    val access = MutableStateFlow(PhoneSmsAccess.Unavailable)
    var request: (() -> Unit)? = null
    var openAppSettings: (() -> Unit)? = null
}

@Composable
fun PhoneSmsPrompt() {
    val access by PhoneSmsHook.access.collectAsState()
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp)) {
        Text("Read the phone’s sent and received SMS while Google Messages is unavailable. Copies stay on this phone.",
            style = MaterialTheme.typography.bodySmall)
        if (access == PhoneSmsAccess.NeedsAccess) {
            Text("Allow SMS in app permissions. Android may require an installer that allows SMS access for this build.",
                style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 6.dp))
        }
        Row(Modifier.padding(top = 6.dp)) {
            Button(onClick = { PhoneSmsHook.request?.invoke() }) {
                Text(if (access == PhoneSmsAccess.NeedsAccess) "Try again" else "Use phone SMS")
            }
            if (access == PhoneSmsAccess.NeedsAccess) {
                TextButton(onClick = { PhoneSmsHook.openAppSettings?.invoke() }) { Text("App settings") }
            }
        }
    }
}
