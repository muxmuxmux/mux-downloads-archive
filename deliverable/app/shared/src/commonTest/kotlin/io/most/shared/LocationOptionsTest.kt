package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/** Which choices the one Location entry offers per network capability (views.md "Attachments and emoji"). */
class LocationOptionsTest {
    @Test
    fun telegramOffersAPointAndLive() {
        assertEquals(listOf(LocationOption.Current, LocationOption.Pick, LocationOption.Live),
            locationOptions(MediaFeatures(location = true, liveLocation = true)))
    }

    @Test
    fun aNetworkWithOnlyPointsOffersNoLive() {
        assertEquals(listOf(LocationOption.Current, LocationOption.Pick), locationOptions(MediaFeatures(location = true)))
    }

    @Test
    fun liveAloneOffersOnlyLive() {
        assertEquals(listOf(LocationOption.Live), locationOptions(MediaFeatures(liveLocation = true)))
    }

    @Test
    fun aNetworkWithNeitherHidesTheEntry() {
        assertTrue(locationOptions(MediaFeatures(kinds = mapOf("file" to MediaKind()))).isEmpty())
        assertTrue(locationOptions(null).isEmpty())
    }

    @Test
    fun theCoreFeaturesDecideTheOptions() {
        val m = MostJson.decodeFromString(MediaFeatures.serializer(), """{"kinds":{},"location":true,"live_location":true}""")
        assertEquals(3, locationOptions(m).size)
        val plain = MostJson.decodeFromString(MediaFeatures.serializer(), """{"kinds":{},"location":true}""")
        assertEquals(2, locationOptions(plain).size)
    }

    @Test
    fun thePrimaryButtonSaysWhatItDoes() {
        assertEquals("Send", locationPrimaryLabel(LocationOption.Current, 3600, sending = false))
        assertEquals("Send", locationPrimaryLabel(LocationOption.Pick, 3600, sending = false))
        assertEquals("Share for 1 h", locationPrimaryLabel(LocationOption.Live, 3600, sending = false))
        assertEquals("Share for 15 min", locationPrimaryLabel(LocationOption.Live, 900, sending = false))
        assertEquals("Share for 8 h", locationPrimaryLabel(LocationOption.Live, 28800, sending = false))
        assertEquals("Sharing…", locationPrimaryLabel(LocationOption.Live, 3600, sending = true))
    }
}
