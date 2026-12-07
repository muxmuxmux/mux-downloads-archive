package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse

class PhotoVideoPlaybackTest {
    @Test
    fun swipeAndExitStopThePreviousPlayerAndIgnoreLateCallbacks() {
        val playback = PhotoVideoPlayback()
        val events = mutableListOf<String>()
        val first = playback.acquire { events += "stop first" }
        if (first.active) events += "play first"

        val second = playback.acquire { events += "stop second" }
        if (first.active) events += "late first"
        first.close()
        if (second.active) events += "play second"

        playback.close()
        if (second.active) events += "late second"
        second.close()

        assertFalse(first.active)
        assertFalse(second.active)
        assertEquals(listOf("play first", "stop first", "play second", "stop second"), events)
    }
}
