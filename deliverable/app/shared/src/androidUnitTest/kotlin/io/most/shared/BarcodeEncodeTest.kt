package io.most.shared

import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.LuminanceSource
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.oned.Code128Reader
import com.google.zxing.qrcode.QRCodeReader
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Ticket barcodes are drawn on the device in every format a ticket token names (tracking.md "Flight"). */
class BarcodeEncodeTest {
    /** The matrix drawn [scale] times larger with a white border; a one-row code is repeated [rows] times as bars. */
    private class MatrixSource(private val m: BarcodeMatrix, private val scale: Int, private val quiet: Int, private val rows: Int) :
        LuminanceSource((m.width + 2 * quiet) * scale, ((if (m.height == 1) rows else m.height) + 2 * quiet) * scale) {
        private fun dark(x: Int, y: Int): Boolean {
            val mx = x / scale - quiet
            val vy = y / scale - quiet
            val h = if (m.height == 1) rows else m.height
            if (mx !in 0 until m.width || vy !in 0 until h) return false
            return m[mx, if (m.height == 1) 0 else vy]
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

    private fun bitmap(m: BarcodeMatrix) = BinaryBitmap(HybridBinarizer(MatrixSource(m, 4, 10, rows = 20)))

    @Test
    fun aQrTicketDecodes() {
        val data = "M1BOB/ALICE EABC123 YYZLHRAC 0848"
        val m = assertNotNull(encodeBarcode("qr", data))
        assertEquals(m.width, m.height)
        assertEquals(data, QRCodeReader().decode(bitmap(m), mapOf(DecodeHintType.PURE_BARCODE to true)).text)
    }

    @Test
    fun aCode128TicketIsOneRowAndDecodes() {
        val m = assertNotNull(encodeBarcode("code128", "1Z999AA10123456784"))
        assertEquals(1, m.height)
        assertEquals("1Z999AA10123456784", Code128Reader().decode(bitmap(m)).text)
    }

    @Test
    fun aztecAndPdf417Encode() {
        val aztec = assertNotNull(encodeBarcode("aztec", "M1BOB/ALICE EABC123"))
        assertEquals(aztec.width, aztec.height)
        val pdf = assertNotNull(encodeBarcode("pdf417", "M1BOB/ALICE EABC123"))
        assertTrue(pdf.width > pdf.height)
    }

    @Test
    fun anUnknownFormatOrNoDataDrawsNothing() {
        assertNull(encodeBarcode("datamatrix", "x"))
        assertNull(encodeBarcode("qr", ""))
    }
}
