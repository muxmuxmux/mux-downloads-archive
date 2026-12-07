package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotEquals
import kotlin.test.assertTrue

/** LINE in the app (chat-networks.md "LINE"): label, real mark, colour, identity order, QR link. */
class LineTest {
    @Test
    fun branding() {
        assertEquals("LINE", networkLabel("line"))
        assertEquals(BrandMarks.Line, networkGlyph("line"))
        assertNotEquals(Glyphs.Generic, networkGlyph("line"))
        assertNotEquals(networkColor("unknown"), networkColor("line"))
        assertEquals("line", simpleIconsSlug("line"))
        assertEquals(androidx.compose.ui.graphics.Color(0xFF00C300), networkColours("line")?.background)
    }

    @Test
    fun identityRowsAfterX() {
        val rows = identityRows(listOf(
            IdentityInfo(id = 1, network = "line", nativeId = "u1"),
            IdentityInfo(id = 2, network = "x", nativeId = "2"),
        ))
        assertEquals(listOf("x", "line"), rows.map { it.network })
    }

    @Test
    fun qrLinkOpensLine() {
        assertTrue(isLineAppLink("https://line.me/R/au/lgn/sq/abc?secret=x&e2eeVersion=1"))
        assertFalse(isLineAppLink("tg://login?token=abc"))
        assertFalse(isLineAppLink("https://discord.com/ra/abc"))
    }
}
