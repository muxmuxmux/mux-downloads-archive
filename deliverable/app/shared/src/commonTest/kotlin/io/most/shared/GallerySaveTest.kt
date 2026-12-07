package io.most.shared

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith

class GallerySaveTest {
    @Test
    fun mixedAlbumReportsEveryOutcomeAndContinuesAfterFailure() = runTest {
        val items = listOf(
            ViewerMedia("photo", blobRef = "photo", mime = "image/png", name = "photo.png", ts = 1000),
            ViewerMedia("missing", blobRef = "missing"),
            ViewerMedia("failed", blobRef = "failed"),
            ViewerMedia("video", blobRef = "video", mime = "video/mp4", name = "video.mp4", ts = 2000),
            ViewerMedia("earlier", path = "earlier"),
        )
        val exports = mutableListOf<GalleryExport>()
        val report = saveGalleryBatch(items, resolve = { it.takeUnless { ref -> ref == "missing" } }) {
            exports += it
            when (it.path) {
                "failed" -> error("synthetic write failure")
                "earlier" -> GallerySave.AlreadySaved
                else -> GallerySave.Saved
            }
        }
        assertEquals("Saved 2 · 1 already saved · 1 unavailable · 1 failed", report)
        assertEquals(listOf("photo", "failed", "video", "earlier"), exports.map { it.path })
        assertEquals(GalleryExport("video", "video/mp4", "video.mp4", 2000), exports[2])
    }

    @Test
    fun cancellationStopsTheBatch() = runTest {
        assertFailsWith<CancellationException> {
            saveGalleryBatch(listOf(ViewerMedia("cancel", blobRef = "cancel")), resolve = {
                throw CancellationException()
            }) { error("unexpected write") }
        }
    }
}
