package io.most.shared

import com.google.zxing.BarcodeFormat
import com.google.zxing.EncodeHintType
import com.google.zxing.MultiFormatWriter

actual fun encodeBarcode(format: String, data: String): BarcodeMatrix? {
    if (data.isEmpty()) return null
    val kind = barcodeKind(format) ?: return null
    val zx = when (kind) {
        BarcodeKind.Qr -> BarcodeFormat.QR_CODE
        BarcodeKind.Aztec -> BarcodeFormat.AZTEC
        BarcodeKind.Pdf417 -> BarcodeFormat.PDF_417
        BarcodeKind.Code128 -> BarcodeFormat.CODE_128
    }
    val hints = buildMap<EncodeHintType, Any> {
        put(EncodeHintType.MARGIN, 0)
        if (kind != BarcodeKind.Code128 && data.any { it.code >= 128 }) put(EncodeHintType.CHARACTER_SET, "UTF-8")
    }
    return try {
        // Width and height 0: the smallest matrix, one pixel per module; the view scales it.
        val m = MultiFormatWriter().encode(data, zx, 0, 0, hints)
        val w = m.width
        val h = m.height
        BarcodeMatrix(w, h, BooleanArray(w * h) { m.get(it % w, it / w) })
    } catch (e: Exception) {
        null // a WriterException or IllegalArgumentException: data the format cannot hold
    }
}
