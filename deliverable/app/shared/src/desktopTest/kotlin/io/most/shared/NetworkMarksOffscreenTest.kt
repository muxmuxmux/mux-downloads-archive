package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.size
import androidx.compose.material3.Icon
import androidx.compose.ui.Alignment
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import java.io.ByteArrayInputStream
import javax.imageio.ImageIO
import kotlin.test.Test
import kotlin.test.assertTrue

@OptIn(ExperimentalComposeUiApi::class)
class NetworkMarksOffscreenTest {
    @Test
    fun everyNetworkMarkRendersWithTheRequestedTint() {
        val cell = 32
        val columns = 8
        val networks = NetworkSpecs.map { it.id }
        val rows = networks.chunked(columns)
        val tint = Color(0xFF5C178A)
        val scene = ImageComposeScene(columns * cell, rows.size * cell, Density(1f)) {
            Column(Modifier.background(Color.White)) {
                for (row in rows) {
                    Row {
                        for (network in row) {
                            Box(Modifier.size(cell.dp), contentAlignment = Alignment.Center) {
                                Icon(
                                    networkGlyph(network), contentDescription = null, tint = tint,
                                    modifier = Modifier.size(24.dp),
                                )
                            }
                        }
                    }
                }
            }
        }
        try {
            scene.render(0).use { frame ->
                val png = checkNotNull(frame.encodeToData()).use { it.bytes }
                val sheet = ImageIO.read(ByteArrayInputStream(png))
                for ((index, network) in networks.withIndex()) {
                    val left = index % columns * cell
                    val top = index / columns * cell
                    val pixels = sheet.getRGB(left, top, cell, cell, null, 0, cell)
                    assertTrue(pixels.any { pixel ->
                        // Thin strokes may be antialiased at every pixel.
                        val red = pixel ushr 16 and 0xFF
                        val green = pixel ushr 8 and 0xFF
                        val blue = pixel and 0xFF
                        blue > red && red > green
                    }, "$network did not render in the test tint")
                    assertTrue(pixels.any { it == -1 }, "$network filled its entire cell")
                }
            }
        } finally {
            scene.close()
        }
    }
}
