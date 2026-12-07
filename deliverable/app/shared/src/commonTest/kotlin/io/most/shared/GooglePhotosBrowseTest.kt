package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

class GooglePhotosBrowseTest {
    private val alice = GPhotosPhotoPerson(1, "Alice Ford")
    private val bob = GPhotosPhotoPerson(2, "Bob Roe")
    private val carol = GPhotosPhotoPerson(3, "Carol Diaz")

    @Test
    fun groupsByDayNewestFirst() {
        // Noon UTC, so the day holds in any zone from UTC−11 to UTC+11.
        val aug3 = 1785758400000L // 3 Aug 2026 12:00 UTC
        val aug1 = aug3 - 2 * 86_400_000L
        val photos = listOf(
            GPhotosPersonPhoto(uri = "a", taken = aug3 + 60_000, city = "Vienna", people = listOf(alice, bob)),
            GPhotosPersonPhoto(uri = "b", taken = aug3, city = "Vienna", people = listOf(alice, carol)),
            GPhotosPersonPhoto(uri = "", taken = aug3 - 60_000, city = "Graz", people = listOf(alice)),
            GPhotosPersonPhoto(uri = "c", taken = aug1, city = "", people = listOf(alice)),
        )
        val days = groupByDay(photos, personId = 1)
        assertEquals(2, days.size)
        assertEquals("Vienna · 3 Aug 2026", days[0].label)
        assertEquals(3, days[0].photos.size)
        assertEquals(listOf(2L, 3L), days[0].others.map { it.id })
        assertEquals("1 Aug 2026", days[1].label)
        assertTrue(days[1].others.isEmpty())
    }

    @Test
    fun rowLine() {
        val r = GPhotosPersonRow(personId = 1, name = "Alice Ford", photos = 34, first = 1426334400000L, last = 1785758400000L, topPlace = "Vienna")
        assertEquals("34 photos · Mar 2015 – Aug 2026 · Vienna", personRowLine(r))
        assertEquals("1 photo · Aug 2026", personRowLine(r.copy(photos = 1, first = 1785758400000L, topPlace = "")))
    }

    @Test
    fun railEntryFollowsThePeople() {
        assertTrue(RailView.Photos !in railViews(RailViewState()))
        assertTrue(RailView.Photos in railViews(RailViewState(photos = true)))
    }

    @Test
    fun photosSelectsTheHubWithAGalleryIconAndNoChatFilter() {
        val view = RailView.Photos
        assertEquals("Photos", view.label)
        assertEquals(Glyphs.Gallery, railViewIcon(view))
        assertEquals(PhotosChannel, view.channel())
        assertEquals(view.layoutKey, PhotosChannel.key)
        val filter = HubFilter(unreadOnly = true)
        assertEquals(filter, PhotosChannel.apply(filter))
        assertNull(railSearchFilter(PhotosChannel))
        assertEquals(HubBack.ToInbox, hubBack(false, false, PhotosChannel))
    }
}
