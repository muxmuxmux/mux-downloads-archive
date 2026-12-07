package io.most.shared

import android.media.ExifInterface
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull

class OutgoingPhotoOrientationTest {
    @Test fun jpegOrientationMapsPixelsAndDimensions() {
        val expected = mapOf(
            ExifInterface.ORIENTATION_FLIP_HORIZONTAL to listOf("CBA", "FED"),
            ExifInterface.ORIENTATION_ROTATE_180 to listOf("FED", "CBA"),
            ExifInterface.ORIENTATION_FLIP_VERTICAL to listOf("DEF", "ABC"),
            ExifInterface.ORIENTATION_TRANSPOSE to listOf("AD", "BE", "CF"),
            ExifInterface.ORIENTATION_ROTATE_90 to listOf("DA", "EB", "FC"),
            ExifInterface.ORIENTATION_TRANSVERSE to listOf("FC", "EB", "DA"),
            ExifInterface.ORIENTATION_ROTATE_270 to listOf("CF", "BE", "AD"),
        )
        for ((orientation, rows) in expected) {
            val matrix = assertNotNull(outgoingJpegTransform(orientation))
            val pixels = "ABCDEF".mapIndexed { index, pixel ->
                val x = index % 3
                val y = index / 3
                Triple((matrix[0] * x + matrix[1] * y).toInt(), (matrix[3] * x + matrix[4] * y).toInt(), pixel)
            }
            val left = pixels.minOf { it.first }
            val top = pixels.minOf { it.second }
            val width = pixels.maxOf { it.first } - left + 1
            val height = pixels.maxOf { it.second } - top + 1
            val upright = List(height) { CharArray(width) }
            for ((x, y, pixel) in pixels) upright[y - top][x - left] = pixel
            assertEquals(rows, upright.map { it.concatToString() }, "EXIF orientation $orientation")
        }
        assertNull(outgoingJpegTransform(ExifInterface.ORIENTATION_NORMAL))
        assertNull(outgoingJpegTransform(ExifInterface.ORIENTATION_UNDEFINED))
    }

    @Test fun jpegSamplingKeepsNormalPhotosAndBoundsLargeOnes() {
        assertEquals(1, outgoingJpegSample(4032, 3024, 16_000_000))
        assertEquals(2, outgoingJpegSample(8000, 6000, 16_000_000))
        assertEquals(4, outgoingJpegSample(8001, 6001, 12_000_000))
        assertEquals(4, outgoingJpegSample(65535, 65535, 300_000_000))
    }
}
