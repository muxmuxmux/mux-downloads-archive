package io.most.shared

import androidx.camera.core.ImageProxy
import com.google.zxing.BinaryBitmap
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.ReaderException
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader
import java.nio.ByteBuffer

internal class AndroidQrDecoder {
    private val reader = QRCodeReader()

    fun decode(proxy: ImageProxy, onCode: (String) -> Unit) {
        try {
            val plane = proxy.planes.firstOrNull() ?: return
            decodeFrame(plane.buffer, proxy.width, proxy.height, plane.rowStride, plane.pixelStride)?.let(onCode)
        } finally {
            proxy.close()
        }
    }

    fun decodeFrame(luminance: ByteBuffer, width: Int, height: Int, rowStride: Int, pixelStride: Int): String? {
        val buffer = luminance.duplicate()
        val origin = buffer.position()
        val lastPixel = origin + (height - 1) * rowStride + (width - 1) * pixelStride
        if (width <= 0 || height <= 0 || lastPixel >= buffer.limit()) return null

        val data = ByteArray(width * height)
        for (y in 0 until height) {
            buffer.position(origin + y * rowStride)
            if (pixelStride == 1) {
                buffer.get(data, y * width, width)
            } else {
                for (x in 0 until width) {
                    data[y * width + x] = buffer.get(buffer.position() + x * pixelStride)
                }
            }
        }
        val source = PlanarYUVLuminanceSource(data, width, height, 0, 0, width, height, false)
        return try {
            reader.decode(BinaryBitmap(HybridBinarizer(source))).text
        } catch (_: ReaderException) {
            null
        }
    }

    fun close() = Unit
}
