package io.most.shared

import com.google.zxing.BarcodeFormat
import com.google.zxing.qrcode.QRCodeWriter
import java.nio.ByteBuffer
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class AndroidQrDecoderTest {
    @Test
    fun readsRotatedQrCodeWithPaddedRowsAndStridedPixels() {
        val text = "mux QR test"
        val size = 128
        val rowStride = size * 2 + 8
        val qr = QRCodeWriter().encode(text, BarcodeFormat.QR_CODE, size, size)
        val luminance = ByteBuffer.allocate(rowStride * size)
        for (y in 0 until size) {
            for (x in 0 until size) {
                luminance.put(y * rowStride + x * 2, if (qr[y, size - 1 - x]) 0 else 0xFF.toByte())
            }
        }
        assertEquals(text, AndroidQrDecoder().decodeFrame(luminance, size, size, rowStride, 2))
    }

    @Test
    fun skipsTruncatedFrames() {
        assertNull(AndroidQrDecoder().decodeFrame(ByteBuffer.allocate(4), 4, 4, 4, 1))
    }
}
