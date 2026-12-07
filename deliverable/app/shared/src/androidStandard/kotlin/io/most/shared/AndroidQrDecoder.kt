package io.most.shared

import androidx.camera.core.ExperimentalGetImage
import androidx.camera.core.ImageProxy
import com.google.mlkit.vision.barcode.BarcodeScannerOptions
import com.google.mlkit.vision.barcode.BarcodeScanning
import com.google.mlkit.vision.barcode.common.Barcode
import com.google.mlkit.vision.common.InputImage

internal class AndroidQrDecoder {
    private val scanner = BarcodeScanning.getClient(
        BarcodeScannerOptions.Builder().setBarcodeFormats(Barcode.FORMAT_QR_CODE).build(),
    )

    @androidx.annotation.OptIn(ExperimentalGetImage::class)
    fun decode(proxy: ImageProxy, onCode: (String) -> Unit) {
        val image = proxy.image
        if (image == null) {
            proxy.close()
            return
        }
        try {
            scanner.process(InputImage.fromMediaImage(image, proxy.imageInfo.rotationDegrees))
                .addOnSuccessListener { codes -> codes.firstNotNullOfOrNull { it.rawValue }?.let(onCode) }
                .addOnCompleteListener { proxy.close() }
        } catch (_: IllegalStateException) {
            proxy.close()
        }
    }

    fun close() = scanner.close()
}
