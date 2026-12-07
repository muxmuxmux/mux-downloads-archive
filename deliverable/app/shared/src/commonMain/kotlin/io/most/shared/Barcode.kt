package io.most.shared

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp

// Boarding passes and tickets (tracking.md "Flight"): the barcode is drawn on the device from the
// booking's ticket token, never fetched.

/** The barcode formats a ticket token can carry. */
enum class BarcodeKind(val key: String) {
    Qr("qr"), Aztec("aztec"), Pdf417("pdf417"), Code128("code128");

    /** Whether it is a one-row code drawn as bars, rather than a grid of modules. */
    val linear: Boolean get() = this == Code128
}

/** The format the core names ("qr", "aztec", "pdf417", "code128"), or null for one it cannot draw. */
fun barcodeKind(format: String): BarcodeKind? = BarcodeKind.entries.firstOrNull { it.key == format.trim().lowercase() }

/** A barcode's modules, [width] × [height], true for a dark module. A linear code has one row. */
class BarcodeMatrix(val width: Int, val height: Int, private val dark: BooleanArray) {
    operator fun get(x: Int, y: Int): Boolean = dark[y * width + x]
}

/**
 * Encodes [data] as a [format] barcode on the device, without a quiet zone; null when the format is
 * unknown or the data does not fit it.
 */
expect fun encodeBarcode(format: String, data: String): BarcodeMatrix?

/** A ticket's barcode, dark on white with a quiet zone, so scanners read it in dark mode too. */
@Composable
fun BarcodeView(format: String, data: String, modifier: Modifier = Modifier) {
    val kind = barcodeKind(format) ?: return
    val m = remember(format, data) { runCatching { encodeBarcode(format, data) }.getOrNull() } ?: return
    // A square code is drawn square; PDF417 keeps its modules' shape; Code 128 is a strip of bars.
    val w = if (kind.linear || kind == BarcodeKind.Pdf417) 280.dp else 200.dp
    val h = if (kind.linear) 72.dp else w * (m.height.toFloat() / m.width.coerceAtLeast(1))
    Box(modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
        Box(
            Modifier.clip(RoundedCornerShape(8.dp)).background(Color.White).padding(if (kind.linear) 12.dp else 16.dp)
                .semantics { contentDescription = "Barcode" },
        ) {
            Canvas(Modifier.width(w).height(h)) {
                val cw = size.width / m.width
                val ch = size.height / m.height
                for (y in 0 until m.height) {
                    var x = 0
                    while (x < m.width) {
                        if (!m[x, y]) { x++; continue }
                        val start = x
                        while (x < m.width && m[x, y]) x++
                        // One rectangle per dark run, overlapping a little so no hairlines show between modules.
                        drawRect(Color.Black, Offset(start * cw, y * ch), Size((x - start) * cw + 0.5f, ch + 0.5f))
                    }
                }
            }
        }
    }
}
