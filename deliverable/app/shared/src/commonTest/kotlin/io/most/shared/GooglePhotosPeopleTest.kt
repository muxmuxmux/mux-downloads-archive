package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

class GooglePhotosPeopleTest {
    @Test
    fun titles() {
        assertEquals("Photos with Alice · 34", photosTitle("Alice", 34, together = false))
        assertEquals("12 photos together", photosTitle("Alice", 12, together = true))
        assertEquals("1 photo together", photosTitle("Alice", 1, together = true))
    }

    @Test
    fun viewerListAndActions() {
        val alice = GPhotosPhotoPerson(1, "Alice Ford")
        val bob = GPhotosPhotoPerson(2, "Bob Roe")
        val photos = listOf(
            GPhotosPersonPhoto(uri = "content://media/external/images/media/7", taken = 1, city = "Vienna", people = listOf(alice, bob), lat = 48.2, lon = 16.4),
            GPhotosPersonPhoto(uri = "", taken = 2, city = "Lisbon"),
            GPhotosPersonPhoto(uri = "content://media/external/video/media/9", taken = 3),
        )
        val list = viewerPhotos(photos)
        // Only photos on the phone open; a video plays as one.
        assertEquals(2, list.size)
        assertTrue(!list[0].isVideo && list[1].isVideo)
        assertEquals(listOf("share", "open_in", "show_on_map", "set_photo:1", "set_photo:2"), photoActions(photos[0], canShowOnMap = true))
        // No place, or no map: no Show on map; nobody tagged: no Set as photo. Never Delete.
        assertEquals(listOf("share", "open_in"), photoActions(photos[2], canShowOnMap = true))
        assertEquals(listOf("share", "open_in", "set_photo:1", "set_photo:2"), photoActions(photos[0], canShowOnMap = false))
    }

    @Test
    fun galleryDetailsStayAvailableEvenWhenOnlyTheProfileAvatarOpens() {
        val person = GPhotosPersonRow(1, "Alice Example", avatar = "mxc://most.local/avatar", photos = 3)
        val tagged = listOf(GPhotosPhotoPerson(person.personId, person.name))
        val missing = GPhotosPersonPhoto(city = "Vienna", source = "google_photos", id = 11, people = tagged, lat = 48.2, lon = 16.4)
        val unreadable = missing.copy(id = 12, uri = "content://media/external/images/media/1")
        val readable = GPhotosPersonPhoto(uri = "content://media/external/images/media/2", source = "device", people = tagged)
        val list = viewerPhotos(listOf(missing, unreadable, readable), includeUnavailable = true)
        assertTrue(person.avatar.isNotBlank())
        assertEquals(3, list.map { it.key }.distinct().size)
        assertEquals(listOf(missing, unreadable, readable), list.map { it.photo })
        assertEquals("", list.first().path)

        assertEquals(PhotoAvailability.NoLocalMatch, photoAvailability(missing, opened = null))
        assertEquals(PhotoAvailability.Loading, photoAvailability(unreadable, opened = null))
        assertEquals(PhotoAvailability.Unreadable, photoAvailability(unreadable, opened = false))
        assertEquals(PhotoAvailability.PreviewOnly, photoAvailability(unreadable, opened = false, preview = true))
        assertEquals(PhotoAvailability.Available, photoAvailability(readable, opened = true))
        assertEquals(listOf("show_on_map"), photoActions(missing, canShowOnMap = true))
        assertEquals(listOf("show_on_map"), photoActions(unreadable, canShowOnMap = true, canReadMedia = false))
        assertEquals(listOf("share", "open_in", "set_photo:1"), photoActions(readable, canShowOnMap = true))

        assertEquals("Google Photos (Takeout)", photoSourceLabel(missing.source))
        assertEquals("Phone photo library", photoSourceLabel(readable.source))
        assertNull(photoSourceLabel(GPhotosPersonPhoto().source))
        assertNull(photoCaptureDate(GPhotosPersonPhoto().taken))
        assertEquals("Vienna", photoCaption(missing))
        assertEquals("Google Photos (Takeout) · Vienna", photoMetadataLine(missing))
        assertEquals("", photoMetadataLine(GPhotosPersonPhoto()))
        assertEquals(emptyList(), photoActions(missing.copy(lat = 0.0, lon = 0.0), canShowOnMap = true))
        assertEquals(emptyList(), photoActions(missing.copy(city = ""), canShowOnMap = true))

        try {
            MediaViewerState.openList(list, index = 1)
            assertEquals(list, MediaViewerState.list)
            assertEquals(unreadable, MediaViewerState.start?.photo)
        } finally {
            MediaViewerState.close()
        }
    }

    @Test
    fun placeholderCaption() {
        // Noon UTC on 4 Jul 2019 is 4 Jul in any zone from UTC−11 to UTC+11.
        val c = photoCaption(GPhotosPersonPhoto(taken = 1562241600000, city = "Vienna"))
        assertEquals("4 Jul 2019 · Vienna", c)
        assertTrue(!photoCaption(GPhotosPersonPhoto(taken = 1562241600000)).contains("·"))
    }
}
