package io.most.shared

import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.LuminanceSource
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader
import kotlin.test.Test
import kotlin.test.assertEquals

/** The codes the app draws decode back to their content (views.md "Connect"). */
class QrEncodeTest {
    private class MatrixSource(private val m: QrMatrix, private val scale: Int, private val quiet: Int) :
        LuminanceSource((m.size + 2 * quiet) * scale, (m.size + 2 * quiet) * scale) {
        private fun dark(x: Int, y: Int): Boolean {
            val mx = x / scale - quiet
            val my = y / scale - quiet
            return mx in 0 until m.size && my in 0 until m.size && m[mx, my]
        }
        override fun getRow(y: Int, row: ByteArray?): ByteArray {
            val r = if (row == null || row.size < width) ByteArray(width) else row
            for (x in 0 until width) r[x] = if (dark(x, y)) 0 else 255.toByte()
            return r
        }
        override fun getMatrix(): ByteArray = ByteArray(width * height).also { out ->
            for (y in 0 until height) for (x in 0 until width) out[y * width + x] = if (dark(x, y)) 0 else 255.toByte()
        }
    }

    private fun roundTrip(text: String): String {
        val m = encodeQr(text) ?: error("not encoded")
        val bitmap = BinaryBitmap(HybridBinarizer(MatrixSource(m, 4, 4)))
        return QRCodeReader().decode(bitmap, mapOf(DecodeHintType.PURE_BARCODE to true)).text
    }

    @Test
    fun linksAndUnicodeDecode() {
        for (t in listOf("https://wa.me/15145550100", "https://signal.me/#p/+15145550100", "mailto:n@example.com",
            "Nádjá Bell · https://t.me/nadjab")) {
            assertEquals(t, roundTrip(t))
        }
    }
}
