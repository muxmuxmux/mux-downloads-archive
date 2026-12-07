package io.most.shared

import java.awt.image.BufferedImage
import java.nio.file.Files
import javax.imageio.ImageIO
import kotlin.test.Test
import kotlin.test.assertContentEquals
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class GalleryStoreTest {
    @Test
    fun exportsSyntheticImagesAndSkipsUnchangedRepeat() {
        val root = Files.createTempDirectory("mux-gallery-test").toFile()
        try {
            val source = root.resolve("synthetic")
            val destination = root.resolve("Pictures/Mux")
            val image = BufferedImage(2, 2, BufferedImage.TYPE_INT_RGB)
            assertTrue(ImageIO.write(image, "png", source))
            val export = GalleryExport(source.path, "image/png", "../../photo.png", 0)
            assertEquals(GallerySave.Saved, saveToPictures(destination, export))
            assertEquals(GallerySave.AlreadySaved, saveToPictures(destination, export))
            val saved = destination.listFiles()!!.single()
            assertEquals("png", saved.extension)
            assertContentEquals(source.readBytes(), saved.readBytes())

            image.setRGB(0, 0, 0xffffff)
            assertTrue(ImageIO.write(image, "png", source))
            assertEquals(GallerySave.Saved, saveToPictures(destination, export))
            assertEquals(2, destination.listFiles()!!.size)
        } finally {
            root.deleteRecursively()
        }
    }

    @Test
    fun emptyOrMissingSourcesLeaveNoExport() {
        val root = Files.createTempDirectory("mux-gallery-test").toFile()
        try {
            val source = root.resolve("synthetic")
            val destination = root.resolve("Pictures/Mux")
            val export = GalleryExport(source.path, "video/mp4", "video.mp4", 0)
            assertEquals(GallerySave.Unavailable, saveToPictures(destination, export))
            source.createNewFile()
            assertEquals(GallerySave.Failed, saveToPictures(destination, export))
            assertTrue(destination.listFiles().orEmpty().isEmpty())
        } finally {
            root.deleteRecursively()
        }
    }
}
