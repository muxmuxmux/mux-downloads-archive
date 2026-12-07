package io.most.shared

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.VectorGroup
import androidx.compose.ui.graphics.vector.VectorPath
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertSame
import kotlin.test.assertTrue

/** The colour network icons and the hub's avatar badge (views.md "Network branding", "Hub list"). */
class NetworkColoursTest {
    @Test
    fun brandsTakeSimpleIconsColours() {
        val expected = mapOf(
            "whatsapp" to 0xFF25D366, "telegram" to 0xFF26A5E4, "messenger" to 0xFF0866FF, "instagram" to 0xFFFF0069,
            "gmessages" to 0xFF1A73E8, "signal" to 0xFF3B45FD, "discord" to 0xFF5865F2, "reddit" to 0xFFFF4500,
            "x" to 0xFF000000, "github" to 0xFF181717, "gmail" to 0xFFEA4335, "matrix" to 0xFF000000, "xmpp" to 0xFF002B5C,
            "steam" to 0xFF000000,
        )
        for ((network, argb) in expected) assertEquals(Color(argb), networkColours(network)?.background, network)
        for (network in listOf("whatsapp", "signal", "discord", "x", "instagram", "matrix")) {
            assertEquals(Color.White, networkColours(network)?.mark, network)
            assertNull(networkColours(network)?.official, network)
        }
        assertEquals(Backdrop.Instagram, networkColours("instagram")!!.backdrop)
        assertTrue(networkColours("github")!!.encircled)
        assertTrue(networkColours("steam")!!.encircled)
        assertFalse(networkColours("whatsapp")!!.encircled)
    }

    @Test
    fun multiColourMarksSitOnWhite() {
        val expected = mapOf(
            "gmail" to OfficialMarks.Gmail, "slack" to OfficialMarks.Slack,
            "gmessages" to OfficialMarks.GoogleMessages, "messenger" to OfficialMarks.Messenger,
        )
        for ((network, mark) in expected) {
            val c = networkColours(network)!!
            assertSame(mark, c.official, network)
            assertEquals(Backdrop.White, c.backdrop, network)
        }
        // These one-colour marks are drawn in the brand colour on white.
        for (network in listOf("reddit", "github", "steam")) {
            val c = networkColours(network)!!
            assertEquals(Backdrop.White, c.backdrop, network)
            assertEquals(c.background, c.mark, network)
        }
    }

    @Test
    fun whiteOfficialMarksSitOnTheBrand() {
        val telegram = networkColours("telegram")!!
        assertSame(OfficialMarks.TelegramPlane, telegram.official)
        assertEquals(Backdrop.Telegram, telegram.backdrop)
        assertEquals(listOf(Color(0xFF2AABEE), Color(0xFF229ED9)), TelegramGradient)
        val linkedin = networkColours("linkedin")!!
        assertSame(OfficialMarks.LinkedInLetters, linkedin.official)
        assertEquals(Backdrop.Brand, linkedin.backdrop)
    }

    @Test
    fun officialMarksParse() {
        val marks = listOf(OfficialMarks.Gmail, OfficialMarks.Slack, OfficialMarks.GoogleMessages,
            OfficialMarks.Messenger, OfficialMarks.TelegramPlane, OfficialMarks.LinkedInLetters)
        for (mark in marks) {
            val group = mark.root.firstOrNull() as? VectorGroup
            val paths = group?.filterIsInstance<VectorPath>().orEmpty()
            assertTrue(paths.isNotEmpty() && paths.all { it.pathData.size > 3 && it.fill != null }, mark.name)
        }
        assertEquals(5, (OfficialMarks.Gmail.root.first() as VectorGroup).size)
        assertEquals(4, (OfficialMarks.Slack.root.first() as VectorGroup).size)
    }

    @Test
    fun oneColourIconsKeepTheOneColourMarks() {
        assertSame(BrandMarks.Gmail, networkGlyph("gmail"))
        assertSame(OfficialMarks.Slack, networkGlyph("slack"))
    }

    @Test
    fun ownGlyphsAndNonBrandsHaveColours() {
        assertEquals(Color(0xFF0A66C2), networkColours("linkedin")?.background)
        assertEquals(Color(0xFF4A154B), networkColours("slack")?.background)
        assertEquals(Color(0xFFEA4335), networkColours("imap")?.background)
        assertEquals(Color(0xFF34A853), networkColours("androidcalllog")?.background)
        assertEquals(Color(0xFF4285F4), networkColours("gcal")?.background)
        // IRC has no brand mark: its own glyph, white on most's teal.
        assertNull(simpleIconsSlug("irc"))
        assertEquals(Color(0xFF00897B), networkColours("irc")?.background)
        assertEquals(Color.White, networkColours("irc")?.mark)
        // Bonjour: the supplied bitmap mark on white in colour mode, amber (clear of Reddit's
        // #FF4500); the one-colour icons keep the app's own glyph.
        val bonjour = networkColours("bonjour")!!
        assertEquals(Color(0xFFF57C00), bonjour.background)
        assertEquals(Backdrop.White, bonjour.backdrop)
        assertEquals("bonjour", bonjour.bitmapMark)
        assertNull(bonjour.official)
        assertNull(simpleIconsSlug("bonjour"))
        assertNotEquals(networkColours("reddit")?.background, bonjour.background)
        for (n in listOf("bitchat", "bonjour", "email", "androidcontacts", "maccalendar", "marketplace")) assertNotNull(networkColours(n), n)
        // The generic glyph has no brand and stays neutral.
        assertNull(networkColours("somethingelse"))
        assertNull(networkColours(""))
    }

    @Test
    fun nearBlackBrandsLiftOnlyOnDark() {
        val x = networkColours("x")!!.background
        assertEquals(x, brandBackgroundOn(x, darkTheme = false))
        assertNotEquals(x, brandBackgroundOn(x, darkTheme = true))
        val wa = networkColours("whatsapp")!!.background
        assertEquals(wa, brandBackgroundOn(wa, darkTheme = true))
    }

    @Test
    fun theSwitchReadsItsPref() {
        assertTrue(NetworkLogos.DEFAULT)
        assertEquals(NetworkLogos.DEFAULT, NetworkLogos.colourFromPref(null))
        assertTrue(NetworkLogos.colourFromPref("colour"))
        assertFalse(NetworkLogos.colourFromPref("mono"))
    }

    @Test
    fun connectChipsTakeACallOrContactColour() {
        assertEquals("androidcalllog", chipColourNetwork("phone"))
        assertEquals("androidcontacts", chipColourNetwork("contact"))
        assertEquals("telegram", chipColourNetwork("telegram"))
    }
}
