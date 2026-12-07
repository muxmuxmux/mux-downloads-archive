package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** When the app hands the Wi-Fi link to Bonjour chat (xmpp.md "Bonjour chat"). */
class LanTest {
    private val open = LanStatus(want = true, always = false, networks = listOf("bonjour"))
    private val always = open.copy(always = true)

    @Test
    fun onlyWhileOpenByDefault() {
        assertTrue(lanWanted(open, appVisible = true, onWifi = true))
        assertFalse(lanWanted(open, appVisible = false, onWifi = true))
    }

    @Test
    fun alwaysKeepsItInTheBackground() {
        assertTrue(lanWanted(always, appVisible = false, onWifi = true))
    }

    @Test
    fun neverOffWifiOrWithoutAnAccount() {
        assertFalse(lanWanted(always, appVisible = true, onWifi = false))
        assertFalse(lanWanted(LanStatus(), appVisible = true, onWifi = true))
    }

    @Test
    fun decodesTheCoreAnswer() {
        val st = MostJson.decodeFromString(LanStatus.serializer(), """{"want":true,"always":false,"networks":["bonjour"]}""")
        assertEquals(open, st)
    }
}
