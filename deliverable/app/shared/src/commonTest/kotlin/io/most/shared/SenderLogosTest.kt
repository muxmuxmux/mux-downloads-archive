package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The picker's sender-logo state (views.md "Choose photo", sender-logos.md). */
class SenderLogosTest {
    @Test
    fun onlyInitialsWithoutOptions() {
        // While the first answer is on its way, and for a person with no logo, only Initials.
        assertEquals(listOf("logo:initials"), personLogoTiles(null).map { it.key })
        assertEquals(listOf("logo:initials"), personLogoTiles(PersonLogoOptions(faviconStatus = "shared")).map { it.key })
        assertFalse(showsWebsiteIconRisk(PersonLogoOptions(faviconStatus = "shared")))
    }

    @Test
    fun verifiedBrandLogoFirst() {
        val tiles = personLogoTiles(PersonLogoOptions(bimi = LogoOption("bank.example", "mxc://x/bimi", verified = true, status = "ok")))
        assertEquals(listOf("logo:bimi", "logo:initials"), tiles.map { it.key })
        assertTrue(tiles[0].verified)
        assertEquals("Brand logo", tiles[0].label)
        // A CMC logo is shown without the tick.
        assertFalse(personLogoTiles(PersonLogoOptions(bimi = LogoOption("bank.example", "mxc://x/bimi", status = "ok")))[0].verified)
    }

    @Test
    fun websiteIconLoadsThenShowsOrSaysNone() {
        val asked = PersonLogoOptions(favicon = LogoOption("shop.example"), faviconStatus = "eligible")
        assertTrue(needsWebsiteIconFetch(asked))
        assertTrue(showsWebsiteIconRisk(asked))
        val loading = personLogoTiles(asked).first { it.key == "logo:favicon" }
        assertEquals("Website icon from shop.example", loading.label)
        assertEquals("loading", loading.state)
        assertFalse(loading.selectable)

        val got = asked.copy(favicon = LogoOption("shop.example", "mxc://x/icon", status = "ok"))
        assertFalse(needsWebsiteIconFetch(got))
        val ready = personLogoTiles(got).first { it.key == "logo:favicon" }
        assertTrue(ready.selectable)
        assertEquals("mxc://x/icon", ready.avatar)

        val none = personLogoTiles(asked.copy(favicon = LogoOption("shop.example", status = "none"))).first { it.key == "logo:favicon" }
        assertEquals("none", none.state)
        assertFalse(none.selectable)
    }

    @Test
    fun pinnedLogoKeys() {
        assertEquals("logo:favicon", photoKey(PhotoChoice(logo = "favicon"), group = false))
        assertEquals("logo:initials", photoKey(PhotoChoice(logo = "initials"), group = false))
        assertEquals("bimi", logoKind("logo:bimi"))
        assertNull(logoKind("whatsapp/1"))
        assertNull(logoKind("logo:"))
    }

    @Test
    fun decodesTheCoreAnswer() {
        val o = MostJson.decodeFromString<PersonLogoOptions>(
            """{"settings":{"bimi":true,"favicon":false},"bimi":{"domain":"bank.example","avatar":"mxc://x/b","verified":true,"status":"ok"},""" +
                """"favicon_status":"conflict","verified":true}""",
        )
        assertTrue(o.bimi!!.verified)
        assertEquals("conflict", o.faviconStatus)
        assertNull(o.favicon)
        assertEquals(LogoSettings(bimi = true, favicon = false), o.settings)
    }
}

class SenderLogoAlternativesTest {
    @Test
    fun brandLogoIsOfferedWithTheWebsiteIconAndInitialsAsAlternatives() {
        val options = PersonLogoOptions(
            settings = LogoSettings(bimi = true, favicon = true),
            bimi = LogoOption("shop.example", "mxc://x/bimi", verified = true, status = "ok"),
            favicon = LogoOption("shop.example", "mxc://x/icon", status = "ok"),
            faviconStatus = "eligible",
        )
        val tiles = personLogoTiles(options)
        kotlin.test.assertEquals(listOf("Brand logo", "Website icon from shop.example", "Initials"), tiles.map { it.label })
        kotlin.test.assertTrue(tiles.all { it.selectable })
        kotlin.test.assertTrue(showsBrandLogoNote(options))
        kotlin.test.assertTrue(BRAND_LOGO_NOTE.startsWith("Brand logo: published by the sender's domain"))
        kotlin.test.assertTrue(!showsBrandLogoNote(options.copy(bimi = null)))
        // Automatic stays among the choices, with the logos before it and Initials after it.
        val keys = choosePhotoOptions(emptyList(), tiles, ownPhoto = false, googlePhotos = emptyList()).map { it.key }
        kotlin.test.assertEquals(listOf(logoKey("bimi"), logoKey("favicon"), "auto", logoKey("initials")), keys)
    }
}
