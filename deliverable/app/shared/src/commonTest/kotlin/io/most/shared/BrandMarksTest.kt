package io.most.shared

import androidx.compose.ui.graphics.vector.VectorPath
import kotlin.test.Test
import kotlin.test.assertSame
import kotlin.test.assertTrue

/** The real network marks (apps.md "Network marks") parse, and the networks use them. */
class BrandMarksTest {
    private val brands = mapOf(
        "whatsapp" to BrandMarks.WhatsApp, "telegram" to BrandMarks.Telegram, "messenger" to BrandMarks.Messenger,
        "instagram" to BrandMarks.Instagram, "gmessages" to BrandMarks.GoogleMessages, "signal" to BrandMarks.Signal,
        "discord" to BrandMarks.Discord, "reddit" to BrandMarks.Reddit, "x" to BrandMarks.X,
        "github" to BrandMarks.GitHub, "gmail" to BrandMarks.Gmail, "line" to BrandMarks.Line, "matrix" to BrandMarks.Matrix, "xmpp" to BrandMarks.XMPP, "localsend" to BrandMarks.LocalSend,
        "googlechat" to BrandMarks.GoogleChat, "steam" to BrandMarks.Steam,
        "gphotos" to BrandMarks.GooglePhotos, "gcal" to BrandMarks.GoogleCalendar,
    )

    @Test
    fun everyMarkParses() {
        for ((network, mark) in brands) {
            val path = mark.root.firstOrNull() as? VectorPath
            assertTrue(path != null && path.pathData.size > 3, "$network has no path")
            assertSame(mark, networkGlyph(network), "$network does not use its real mark")
        }
    }

    @Test
    fun officialAndDerivedMarksUseTheirOwnVectors() {
        assertSame(OfficialMarks.LinkedInMonochrome, networkGlyph("linkedin"))
        assertSame(OfficialMarks.Slack, networkGlyph("slack"))
        assertSame(Glyphs.Bitchat, networkGlyph("bitchat"))
        assertSame(OfficialMarks.QuickShare, networkGlyph("quickshare"))
    }

    @Test
    fun networksWithFunctionalGlyphsKeepThem() {
        assertSame(Glyphs.Irc, networkGlyph("irc"))
        assertSame(Glyphs.AppleMessages, networkGlyph("imessage"))
        assertSame(Glyphs.Gallery, networkGlyph("macphotos"))
        assertSame(Glyphs.Bonjour, networkGlyph("bonjour"))
        assertSame(Glyphs.Mail, networkGlyph("imap"))
    }
}
