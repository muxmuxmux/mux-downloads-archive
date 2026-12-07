package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class GooglePhotosNearTest {
    @Test
    fun asksForPhotoLocationOnlyWhenItMatters() {
        val none = GPhotosDeviceStats(total = 13065, withPlace = 0)
        assertTrue(needsPhotoLocation(none, locationAccess = false))
        assertTrue(!needsPhotoLocation(none, locationAccess = true))
        assertTrue(!needsPhotoLocation(none.copy(withPlace = 12), locationAccess = false))
        assertTrue(!needsPhotoLocation(GPhotosDeviceStats(), locationAccess = false))
        val st = MostJson.decodeFromString<GPhotosStatus>("""{"device":{"total":5,"with_place":0,"place_unread":5}}""")
        assertEquals(5, st.device.placeUnread)
    }

    @Test
    fun suggestionsAndInferredHomesDecode() {
        val s = MostJson.decodeFromString<List<GPhotosSuggestion>>("""[{"photo":{"uri":"content://media/external/images/media/1",
            "taken":1562267701000,"city":"Vienna","lat":48.21,"lon":16.37,"people":[]},"person_id":1,"name":"Alice Ford",
            "reason":"Alice may be in this photo · you were both in Vienna on 4 Jul"}]""")
        assertEquals("Vienna", s[0].photo.city)
        assertEquals(1L, s[0].personId)
        // A phone photo nobody is tagged in opens in the viewer like the others.
        assertEquals(1, viewerPhotos(s.map { it.photo }).size)
        val p = MostJson.decodeFromString<GraphMapPerson>("""{"id":3,"name":"Dan Ito","city":"Vienna","inferred":true}""")
        assertTrue(p.inferred)
        assertTrue(!MostJson.decodeFromString<GraphMapPerson>("""{"id":4}""").inferred)
    }
}
