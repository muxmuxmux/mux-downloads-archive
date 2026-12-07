package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

/**
 * A Google Photos person's automatic picture (google-photos.md "Every Google Photos name is a
 * person") and the picker's order of their photos (views.md "Choose photo").
 */
class AutomaticPictureTest {
    private fun near(expected: Float, actual: Float) = assertEquals(expected, actual, 0.001f)
    private val big = FaceBox(0.5f, 0.4f, 0.3f)
    private val small = FaceBox(0.2f, 0.3f, 0.1f)
    private val tiny = FaceBox(0.8f, 0.3f, 0.05f)

    @Test
    fun aSoloPhotoWithAFaceWins() {
        val pick = automaticPicture(listOf(
            FaceSource(1, tagged = 3, taken = 900, faces = listOf(big)),
            FaceSource(2, tagged = 1, taken = 100, faces = listOf(small, tiny)),
        ))
        assertEquals(AutoPicture(2, small), pick)
    }

    @Test
    fun amongSoloPhotosTheLargestFaceThenTheNewest() {
        assertEquals(AutoPicture(1, big), automaticPicture(listOf(
            FaceSource(1, 1, 100, listOf(big)), FaceSource(2, 1, 900, listOf(small)),
        )))
        assertEquals(AutoPicture(2, small), automaticPicture(listOf(
            FaceSource(1, 1, 100, listOf(small)), FaceSource(2, 1, 900, listOf(small)),
        )))
    }

    @Test
    fun otherwiseTheFewestPeoplePhotoWithASingleFace() {
        val pick = automaticPicture(listOf(
            FaceSource(1, tagged = 1, taken = 900, faces = emptyList()),
            FaceSource(2, tagged = 3, taken = 800, faces = listOf(big, small)),
            FaceSource(3, tagged = 5, taken = 700, faces = listOf(small)),
            FaceSource(4, tagged = 4, taken = 600, faces = listOf(tiny)),
            FaceSource(5, tagged = 2, taken = 500, faces = listOf(big), claimed = true),
        ))
        // Photo 5 has fewer people, but its face is already someone else's picture.
        assertEquals(AutoPicture(4, tiny), pick)
    }

    @Test
    fun otherwiseTheFewestPeoplePhotoAsAWhole() {
        // Three group photos from one day, several faces found in each: the 3-person one, whole.
        val pick = automaticPicture(listOf(
            FaceSource(1, tagged = 5, taken = 100, faces = listOf(big, small)),
            FaceSource(2, tagged = 13, taken = 100, faces = listOf(big, small, tiny)),
            FaceSource(3, tagged = 3, taken = 100, faces = listOf(small, tiny)),
        ))
        assertEquals(AutoPicture(3, null), pick)
        // Ties go to the largest face, then the newest.
        assertEquals(AutoPicture(2, null), automaticPicture(listOf(
            FaceSource(1, 3, 900, listOf(small, tiny)), FaceSource(2, 3, 100, listOf(big, small)),
        )))
        assertEquals(AutoPicture(2, null), automaticPicture(listOf(
            FaceSource(1, 3, 100, emptyList()), FaceSource(2, 3, 900, emptyList()),
        )))
        // A solo photo with no face found is still the fewest people.
        assertEquals(AutoPicture(7, null), automaticPicture(listOf(
            FaceSource(6, 2, 900, listOf(big, small)), FaceSource(7, 1, 100, emptyList()),
        )))
        assertNull(automaticPicture(emptyList()))
    }

    @Test
    fun theWholeGroupCropIsTheLargestSquareCentredOnTheFaces() {
        // 3000×2000: a 2000 px square, centred between faces at x 0.2 and 0.6.
        val r = groupCrop(3000, 2000, listOf(FaceBox(0.2f, 0.5f, 0.1f), FaceBox(0.6f, 0.4f, 0.1f)))
        near(2000f / 3000f, r.width); near(1f, r.height); near(0.4f - 1f / 3f, r.left); near(0f, r.top)
        // A face at the edge: as far as the image allows. No faces: the middle.
        near(1f - 2f / 3f, groupCrop(3000, 2000, listOf(FaceBox(0.95f, 0.5f, 0.1f))).left)
        near(1f / 6f, groupCrop(3000, 2000, emptyList()).left)
        // Portrait: a full-width square.
        val p = groupCrop(1000, 2000, listOf(FaceBox(0.5f, 0.2f, 0.1f)))
        near(1f, p.width); near(0.5f, p.height); near(0f, p.top)
    }

    @Test
    fun theAutomaticTileShowsWhatAutomaticGives() {
        val ids = listOf(
            IdentityInfo(id = 1, network = "gphotos", nativeId = "alice ford", avatar = "mxc://face"),
            IdentityInfo(id = 2, network = "telegram", nativeId = "2", avatar = "mxc://tg"),
            IdentityInfo(id = 3, network = "whatsapp", nativeId = "3", avatar = ""),
        )
        assertEquals("mxc://current", automaticAvatar("mxc://current", chosen = false, identities = ids))
        assertEquals("mxc://tg", automaticAvatar("mxc://own", chosen = true, identities = ids))
        assertEquals("mxc://face", automaticAvatar("mxc://own", chosen = true, identities = ids.take(1)))
        assertEquals("", automaticAvatar("mxc://own", chosen = true, identities = emptyList()))
    }

    @Test
    fun thePickerListsGroupPhotosByFewestPeople() {
        val photos = listOf(
            GPhotosLocalPhoto(uri = "content://media/5", taken = 300, tagged = 5),
            GPhotosLocalPhoto(uri = "content://media/13", taken = 200, tagged = 13),
            GPhotosLocalPhoto(uri = "content://media/3", taken = 100, tagged = 3),
            GPhotosLocalPhoto(uri = "content://media/3b", taken = 400, tagged = 3),
            GPhotosLocalPhoto(uri = "content://media/1", taken = 50, tagged = 1),
        )
        val uris = choosePhotoOptions(emptyList(), emptyList(), false, photos)
            .filterIsInstance<PhotoOption.GooglePhoto>().map { it.photo.uri }
        assertEquals(listOf("content://media/1", "content://media/3b", "content://media/3", "content://media/5", "content://media/13"), uris)
    }
}
