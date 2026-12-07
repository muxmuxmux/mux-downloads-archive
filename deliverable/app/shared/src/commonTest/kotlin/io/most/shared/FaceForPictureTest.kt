package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

/** Which face becomes a Google Photos person's picture (google-photos.md "Every Google Photos name is a person"). */
class FaceForPictureTest {
    private val big = FaceBox(0.5f, 0.4f, 0.3f)
    private val small = FaceBox(0.2f, 0.3f, 0.1f)

    @Test
    fun aSoloPhotoGivesItsLargestFace() {
        assertEquals(big, faceForPicture(1, listOf(big, small)))
        assertNull(faceForPicture(1, emptyList()))
    }

    @Test
    fun aGroupPhotoGivesAFaceOnlyWhenDetectionFindsOne() {
        // The others are out of the frame: the one face found is theirs.
        assertEquals(small, faceForPicture(3, listOf(small)))
        // As many faces as people tagged, or any other count above one: no guessing.
        assertNull(faceForPicture(2, listOf(big, small)))
        assertNull(faceForPicture(3, listOf(big, small)))
        assertNull(faceForPicture(2, emptyList()))
    }
}
