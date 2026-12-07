package io.most.shared

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

/** Bitchat in the app (bitchat.md): its branding and the state the core pushes. */
class BitchatTest {
    @Test
    fun branding() {
        assertEquals("Bitchat", networkLabel("bitchat"))
        assertEquals(Glyphs.Bitchat, networkGlyph("bitchat"))
    }

    @Test
    fun stateEvent() {
        val evt = Json.parseToJsonElement(
            """{"type":"bitchat.state","state":{"enabled":true,"mode":"always","nickname":"Matus","peer_id":"0011223344556677","nearby":3,"links":2,"running":true}}""",
        ).jsonObject
        val st = bitchatStateOf(evt)!!
        assertEquals(true, st.enabled)
        assertEquals("always", st.mode)
        assertEquals(3, st.nearby)
        assertNull(bitchatStateOf(Json.parseToJsonElement("""{"type":"item.added"}""").jsonObject))
    }

    @Test
    fun nearby() {
        assertEquals("No one nearby", nearbyLabel(0))
        assertEquals("2 nearby", nearbyLabel(2))
    }
}
