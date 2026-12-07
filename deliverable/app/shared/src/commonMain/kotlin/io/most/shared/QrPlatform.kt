package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

/** A QR code's modules, [size] × [size], true for a dark module. */
class QrMatrix(val size: Int, private val dark: BooleanArray) {
    operator fun get(x: Int, y: Int): Boolean = dark[y * size + x]
}

/** Encodes [text] as a QR code on the device, or null when it does not fit. */
expect fun encodeQr(text: String): QrMatrix?

/**
 * The live camera preview that decodes QR codes on the device (views.md "Connect").
 * [onUnavailable] explains why it can't scan (denied, no
 * camera) and whether asking again could help, or gets null once it can scan. Each change of
 * [askAgain] asks for the permission again, or opens the app's settings when the system no longer
 * asks. Each decoded code goes to [onCode] while not [paused]. Frames are never stored or sent.
 */
@Composable
expect fun QrScanner(
    modifier: Modifier,
    paused: Boolean,
    askAgain: Int,
    onCode: (String) -> Unit,
    onUnavailable: (reason: String?, canAsk: Boolean) -> Unit,
)
