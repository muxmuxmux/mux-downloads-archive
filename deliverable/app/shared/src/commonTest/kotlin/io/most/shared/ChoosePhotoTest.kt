package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The crop and the candidates of Choose photo (views.md "Choose photo"). */
class ChoosePhotoTest {
    private fun near(expected: Float, actual: Float) = assertEquals(expected, actual, 0.001f)

    @Test
    fun centredCropOfALandscapePhoto() {
        // 2000×1000 in a 500 px viewport: the middle 1000×1000 square.
        val r = cropRect(2000, 1000, 500f, 1f, 0f, 0f)
        near(0.25f, r.left); near(0f, r.top); near(0.5f, r.width); near(1f, r.height)
    }

    @Test
    fun zoomAndMoveStayInside() {
        // Zoomed 2×, a 500×500 square; moved far right, it stops at the left edge of the image.
        val r = cropRect(2000, 1000, 500f, 2f, 10_000f, 0f)
        near(0f, r.left); near(0.25f, r.width); near(0.25f, r.top)
    }

    @Test
    fun candidatesOncePerPicture() {
        val ids = listOf(
            IdentityInfo(id = 1, network = "whatsapp", nativeId = "1", avatar = "mxc://a"),
            IdentityInfo(id = 2, network = "telegram", nativeId = "2", avatar = "mxc://a"),
            IdentityInfo(id = 3, network = "signal", nativeId = "3", avatar = ""),
            IdentityInfo(id = 4, network = "messenger", nativeId = "4", avatar = "mxc://b"),
        )
        assertEquals(listOf("whatsapp/1", "messenger/4"), personPhotoCandidates(ids).map { it.key })
        assertEquals("", photoKey(null, group = false))
        assertEquals(null, photoKey(PhotoChoice(blob = "mxc://own"), group = false))
        assertEquals("telegram/2", photoKey(PhotoChoice(identity = "telegram/2"), group = false))
    }

    private val solo = GPhotosLocalPhoto(uri = "content://media/1", taken = 1_000, city = "Lisbon", tagged = 1)
    private val olderSolo = GPhotosLocalPhoto(uri = "content://media/2", taken = 500, tagged = 1)
    private val group = GPhotosLocalPhoto(uri = "content://media/3", taken = 2_000, city = "Vienna", tagged = 4)

    @Test
    fun mergedContactOffersNetworkPicturesThenAutomaticAndInitialsThenGooglePhotos() {
        val candidates = listOf(
            PhotoCandidate("whatsapp/1", "mxc://a", "whatsapp", "Alice"),
            PhotoCandidate("telegram/2", "mxc://b", "telegram", "Alice Ford"),
        )
        val logos = personLogoTiles(PersonLogoOptions(bimi = LogoOption(avatar = "mxc://bimi")))
        val keys = choosePhotoOptions(candidates, logos, ownPhoto = false, googlePhotos = listOf(group, olderSolo, solo)).map { it.key }
        assertEquals(listOf("whatsapp/1", "telegram/2", "logo:bimi", "auto", "logo:initials", "gphotos-header",
            "gp:content://media/1", "gp:content://media/2", "gp:content://media/3"), keys)
    }

    @Test
    fun googlePhotosOnlyPersonGetsTheirPhotosRightAfterAutomaticAndInitials() {
        val keys = choosePhotoOptions(emptyList(), personLogoTiles(PersonLogoOptions()), ownPhoto = false,
            googlePhotos = listOf(group, solo)).map { it.key }
        assertEquals(listOf("auto", "logo:initials", "gphotos-header", "gp:content://media/1", "gp:content://media/3"), keys)
    }

    @Test
    fun ownPhotoSitsBeforeAutomaticAndNoGooglePhotosMeansNoSection() {
        val keys = choosePhotoOptions(listOf(PhotoCandidate("signal/3", "mxc://c", "signal", "Bob")), emptyList(), ownPhoto = true,
            googlePhotos = emptyList()).map { it.key }
        assertEquals(listOf("signal/3", "own", "auto"), keys)
    }

    @Test
    fun manyGooglePhotosShowTwelveThenShowAll() {
        val photos = (1..20).map { GPhotosLocalPhoto(uri = "content://media/$it", taken = it.toLong(), tagged = 2) }
        val first = choosePhotoOptions(emptyList(), emptyList(), false, photos)
        assertEquals(GPHOTOS_SHOWN, first.count { it is PhotoOption.GooglePhoto })
        assertEquals(PhotoOption.ShowAll(20), first.last())
        // Newest first.
        assertEquals("gp:content://media/20", first.first { it is PhotoOption.GooglePhoto }.key)
        val all = choosePhotoOptions(emptyList(), emptyList(), false, photos, showAll = true)
        assertEquals(20, all.count { it is PhotoOption.GooglePhoto })
        assertTrue(all.none { it is PhotoOption.ShowAll })
    }

    // A 3000×2000 group photo with three faces: the user picks which one is the person.
    private val faces = listOf(
        FaceBox(0.2f, 0.4f, 0.12f),
        FaceBox(0.5f, 0.35f, 0.10f),
        FaceBox(0.85f, 0.5f, 0.08f),
    )

    @Test
    fun theChosenFaceOfAGroupPhotoGivesASquareCropAroundIt() {
        for (i in faces.indices) {
            val r = assertNotNull(faceCrop(3000, 2000, faces, i))
            val f = faces[i]
            // Square in pixels, inside the image, holding the chosen face's centre and no wider than the face with its margin.
            near(r.width * 3000, r.height * 2000)
            assertTrue(r.left >= 0f && r.top >= 0f && r.left + r.width <= 1.0001f && r.top + r.height <= 1.0001f)
            assertTrue(f.cx in r.left..(r.left + r.width) && f.cy in r.top..(r.top + r.height), "face $i outside $r")
            near(f.size * 2.2f * 2000, r.width * 3000)
            // The other faces' centres are left out.
            for (j in faces.indices) if (j != i) {
                val o = faces[j]
                assertTrue(!(o.cx in r.left..(r.left + r.width) && o.cy in r.top..(r.top + r.height)), "face $j inside crop of $i")
            }
        }
        assertNull(faceCrop(3000, 2000, faces, 3))
        assertNull(faceCrop(3000, 2000, emptyList(), 0))
    }

    @Test
    fun aFaceAtTheEdgeIsCroppedAsNearAsTheImageAllows() {
        val r = assertNotNull(faceCrop(3000, 2000, listOf(FaceBox(0.99f, 0.02f, 0.1f)), 0))
        near(1f, r.left + r.width); near(0f, r.top)
    }

    @Test
    fun tappingARingPicksThatFace() {
        // Unzoomed, centred, in a 1000 px viewport: the image is 1500×1000 px on screen, its left 250 px off screen.
        val view = 1000f
        val ring = faceRing(3000, 2000, view, 1f, 0f, 0f, faces[1])
        near(500f, ring.x); near(350f, ring.y)
        assertEquals(1, faceAt(3000, 2000, view, 1f, 0f, 0f, faces, ring.x + ring.r / 2, ring.y))
        assertEquals(0, faceAt(3000, 2000, view, 1f, 0f, 0f, faces, -250f + 0.2f * 1500f, 400f))
        assertNull(faceAt(3000, 2000, view, 1f, 0f, 0f, faces, 500f, 950f))
        // Framed on the chosen face, its ring sits in the middle of the crop.
        val (z, x, y) = faceFraming(3000, 2000, view, faces[1])
        val framed = faceRing(3000, 2000, view, z, x, y, faces[1])
        near(500f, framed.x); near(500f, framed.y)
    }
}
