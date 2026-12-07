package io.most.shared

import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Canvas
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.Paint
import androidx.compose.ui.graphics.toPixelMap
import java.awt.image.BufferedImage
import java.io.ByteArrayOutputStream
import java.net.HttpURLConnection
import java.net.URI
import java.nio.file.Files
import java.nio.file.attribute.FileTime
import javax.imageio.ImageIO
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue
import kotlinx.coroutines.runBlocking

class DesktopMapTilesTest {
    @Test
    fun aVisibleTileLoadsAndAContactPreviewOnlyReadsDisk() = runBlocking {
        val root = Files.createTempDirectory("mux-test-tiles")
        try {
            var requests = 0
            val uri = URI.create("https://tile.openstreetmap.org/0/0/0.png")
            val tile = ByteArrayOutputStream().use {
                ImageIO.write(BufferedImage(256, 256, BufferedImage.TYPE_INT_RGB), "png", it)
                it.toByteArray()
            }
            var body = tile
            var status = 200
            val loader = DesktopMapTiles(root) { requested ->
                assertEquals(uri, requested)
                requests++
                object : HttpURLConnection(requested.toURL()) {
                    override fun getResponseCode(): Int {
                        assertTrue(getRequestProperty("User-Agent").startsWith("mux/"))
                        assertEquals("image/png", getRequestProperty("Accept"))
                        return status
                    }
                    override fun getInputStream() = body.inputStream()
                    override fun disconnect() {}
                    override fun usingProxy() = false
                    override fun connect() {}
                }
            }
            assertNull(loader.tile(0, 0, 0, cachedOnly = true))
            assertNull(loader.tile(0, 1, 0, cachedOnly = false))
            assertEquals(0, requests)

            body = "not a tile".encodeToByteArray()
            assertNull(loader.tile(0, 0, 0, cachedOnly = false))
            val cached = root.resolve("0/0/0.png")
            assertTrue(Files.notExists(cached))

            body = tile
            val image = assertNotNull(loader.tile(0, 0, 0, cachedOnly = false))
            assertEquals(256, image.width)
            assertEquals(256, image.height)
            val rendered = ImageBitmap(256, 256)
            Canvas(rendered).drawImage(image, Offset.Zero, Paint())
            assertEquals(Color.Black, rendered.toPixelMap()[128, 128])
            assertNotNull(loader.tile(0, 0, 0, cachedOnly = true))
            assertNotNull(loader.tile(0, 0, 0, cachedOnly = false))
            assertEquals(2, requests)

            Files.setLastModifiedTime(cached, FileTime.fromMillis(0))
            status = 503
            assertNotNull(loader.tile(0, 0, 0, cachedOnly = false))
            assertEquals(3, requests)
            assertTrue(Files.readAllBytes(cached).contentEquals(tile))
        } finally {
            root.toFile().deleteRecursively()
        }
    }
}
