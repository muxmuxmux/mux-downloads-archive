package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.SegmentedButton
import androidx.compose.material3.SegmentedButtonDefaults
import androidx.compose.material3.SingleChoiceSegmentedButtonRow
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.most.shared.resources.Res
import io.most.shared.resources.localsend_material_icons
import org.jetbrains.compose.resources.Font

internal expect fun localSendFingerprintDigits(combined: String, alphabetSize: Int): List<Int>
internal expect fun localSendFingerprintGlyph(codePoint: Int): String

private val sha256Fingerprint = Regex("[0-9A-F]{64}")

internal fun localSendCombinedFingerprint(local: String, peer: String): String? {
    if (!sha256Fingerprint.matches(local) || !sha256Fingerprint.matches(peer)) return null
    return if (local <= peer) local + peer else peer + local
}

internal fun localSendFingerprintIcons(local: String, peer: String): List<LocalSendFingerprintIcon> =
    localSendCombinedFingerprint(local, peer)?.let { combined ->
        // LocalSend v1.19.0 interprets the first 128 bits as a base-260 value padded to 16 digits.
        localSendFingerprintDigits(combined, localSendIconAlphabet.size).map(localSendIconAlphabet::get)
    }.orEmpty()

private enum class LocalSendFingerprintMode { Icons, Text }

@Composable
internal fun LocalSendFingerprintComparison(local: String, peer: String) {
    val combined = remember(local, peer) { localSendCombinedFingerprint(local, peer) } ?: return
    var mode by remember(local, peer) { mutableStateOf(LocalSendFingerprintMode.Icons) }
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        SingleChoiceSegmentedButtonRow {
            LocalSendFingerprintMode.entries.forEachIndexed { index, entry ->
                SegmentedButton(
                    selected = mode == entry,
                    onClick = { mode = entry },
                    shape = SegmentedButtonDefaults.itemShape(index, LocalSendFingerprintMode.entries.size),
                ) { Text(entry.name) }
            }
        }
        when (mode) {
            LocalSendFingerprintMode.Icons -> {
                val icons = remember(local, peer) { localSendFingerprintIcons(local, peer) }
                val font = FontFamily(Font(Res.font.localsend_material_icons))
                for (row in icons.chunked(4)) {
                    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.Center) {
                        for (icon in row) {
                            Box(Modifier.size(44.dp), contentAlignment = Alignment.Center) {
                                Text(
                                    localSendFingerprintGlyph(icon.codePoint),
                                    modifier = Modifier.clearAndSetSemantics { contentDescription = icon.name },
                                    fontFamily = font,
                                    fontSize = 32.sp,
                                    lineHeight = 40.sp,
                                    maxLines = 1,
                                )
                            }
                        }
                    }
                }
            }
            LocalSendFingerprintMode.Text -> {
                FingerprintValue("Combined fingerprint", combined)
                FingerprintValue("Your device", local)
                FingerprintValue("Their device", peer)
            }
        }
        Text("Open the Mux device’s details in LocalSend and choose Verify.")
        Text("Compare in person or over a channel you already trust.")
    }
}

@Composable
private fun FingerprintValue(label: String, fingerprint: String) {
    Column {
        Text(label, style = MaterialTheme.typography.labelMedium)
        SelectionContainer {
            Text(fingerprint, fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall)
        }
    }
}
