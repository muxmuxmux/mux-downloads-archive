package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class PhotoTilePreviewTest {
    @Test
    fun linkedVideoRetriesTheVideoLoaderAfterAFailedPreview() {
        val uri = "content://media/external/video/media/42"
        var attempts = 0
        fun load(): String? = loadPhotoTilePreview(uri,
            image = { error("Video used the image loader") },
            video = {
                assertEquals(uri, it)
                if (++attempts == 1) null else "video frame"
            },
        )

        assertNull(load())
        assertEquals("video frame", load())
        assertEquals(2, attempts)
    }

    @Test
    fun onlyLinkedMediaStoreVideoUsesVideoLoader() {
        val picture = "content://media/external/images/media/42"
        assertEquals("picture", loadPhotoTilePreview(picture, image = { "picture" }, video = { error("Image used video loader") }))
        assertEquals("picture", loadPhotoTilePreview("content://example/video/media/42",
            image = { "picture" }, video = { error("Unverified URI used video loader") }))
        assertNull(loadPhotoTilePreview<String>("", image = { error("No link") }, video = { error("No link") }))
    }
}
