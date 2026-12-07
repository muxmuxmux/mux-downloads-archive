package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotEquals

/** X in the app (chat-networks.md "X"): its label, own glyph, colour and its place among identities. */
class XTest {
    @Test
    fun branding() {
        assertEquals("X", networkLabel("x"))
        assertEquals(BrandMarks.X, networkGlyph("x"))
        assertNotEquals(Glyphs.Generic, networkGlyph("x"))
        assertNotEquals(networkColor("unknown"), networkColor("x"))
    }

    @Test
    fun identityRowsAfterDiscord() {
        val rows = identityRows(listOf(
            IdentityInfo(id = 1, network = "x", nativeId = "1"),
            IdentityInfo(id = 2, network = "discord", nativeId = "2"),
        ))
        assertEquals(listOf("discord", "x"), rows.map { it.network })
    }
}
