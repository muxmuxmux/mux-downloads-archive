package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp

/**
 * The native approval card, in-request prompts and Stop controls for phone tools (phone-tools.md
 * "Consent"). Only a tap here approves a per-use call; nothing the agent writes can.
 */
@Composable
fun PhoneToolsOverlay(host: PhoneToolsHost) {
    val approval by host.approval.collectAsState()
    val prompt by host.prompt.collectAsState()
    val effects by host.effects.collectAsState()

    approval?.let { card ->
        AlertDialog(
            onDismissRequest = { host.decide(false) },
            title = { Text(phoneToolTitle(card.tool)) },
            text = {
                Column {
                    Text("The mux assistant asks to do this once.", style = MaterialTheme.typography.bodyMedium)
                    phoneApprovalDetails(card.tool, card.args).forEach { line ->
                        Spacer(Modifier.height(8.dp))
                        Text(line, style = MaterialTheme.typography.bodyMedium)
                    }
                    card.egress?.let {
                        Spacer(Modifier.height(8.dp))
                        Text("If you send it, it goes to ${it.label}.", style = MaterialTheme.typography.bodyMedium)
                    }
                }
            },
            confirmButton = { TextButton(onClick = { host.decide(true) }) { Text("Allow once") } },
            dismissButton = { TextButton(onClick = { host.decide(false) }) { Text("Deny") } },
        )
    }

    when (val p = prompt) {
        is PhonePrompt.Paste -> {
            var text by remember(p.requestId) { mutableStateOf("") }
            AlertDialog(
                onDismissRequest = { host.answerPaste(null) },
                title = { Text("Paste text") },
                text = {
                    Column {
                        Text("Paste into the field and check it. Next you choose whether to send it.",
                            style = MaterialTheme.typography.bodyMedium)
                        Spacer(Modifier.height(8.dp))
                        OutlinedTextField(
                            value = text,
                            onValueChange = { text = it.take(p.maxChars) },
                            modifier = Modifier.fillMaxWidth(),
                            supportingText = { Text("${text.length} / ${p.maxChars}") },
                        )
                    }
                },
                confirmButton = { TextButton(enabled = text.isNotEmpty(), onClick = { host.answerPaste(text) }) { Text("Use") } },
                dismissButton = { TextButton(onClick = { host.answerPaste(null) }) { Text("Cancel") } },
            )
        }
        is PhonePrompt.Send -> AlertDialog(
            onDismissRequest = { host.answerSend(false) },
            title = { Text(p.title) },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState())) {
                    p.lines.forEach { line ->
                        Text(line, style = MaterialTheme.typography.bodyLarge)
                        Spacer(Modifier.height(4.dp))
                    }
                    p.images.forEach { bytes ->
                        val bitmap = remember(bytes) { decodeImage(bytes) }
                        if (bitmap != null) {
                            Image(bitmap, contentDescription = null, modifier = Modifier.fillMaxWidth().heightIn(max = 240.dp))
                            Spacer(Modifier.height(4.dp))
                        }
                    }
                    Spacer(Modifier.height(8.dp))
                    Text("Send exactly this to ${p.egress.label}?", style = MaterialTheme.typography.bodyMedium)
                }
            },
            confirmButton = { TextButton(onClick = { host.answerSend(true) }) { Text("Send") } },
            dismissButton = { TextButton(onClick = { host.answerSend(false) }) { Text("Don't send") } },
        )
        null -> {}
    }

    effects.firstOrNull()?.let { PhoneEffectIndicator(it) }
}

/**
 * A small non-modal "Speaking… ■" indicator above the composer. It never blocks the screen; only
 * its Stop button takes touches (phone-tools.md "Tool catalog").
 */
@Composable
private fun PhoneEffectIndicator(effect: PhoneEffect) {
    Box(
        Modifier.fillMaxSize().navigationBarsPadding().imePadding().padding(bottom = 88.dp),
        contentAlignment = Alignment.BottomCenter,
    ) {
        Surface(shape = RoundedCornerShape(50), tonalElevation = 3.dp, shadowElevation = 3.dp) {
            Row(Modifier.padding(start = 14.dp, end = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                Text("${effect.title}…", style = MaterialTheme.typography.bodyMedium)
                TextButton(onClick = effect.stop, modifier = Modifier.semantics { contentDescription = "Stop" }) {
                    Text("■")
                }
            }
        }
    }
}
