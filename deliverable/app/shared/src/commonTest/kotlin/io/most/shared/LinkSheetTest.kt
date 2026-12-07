package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

// links.md "Tap and long-press", "Warning sheet": what a tap and a long-press do, with fictional links.
class LinkSheetTest {
    private val mismatch = LinkReason("text_mismatch", "The link text says bank.example, but the link opens evil.example.", danger = true)

    private fun check(url: String, vararg reasons: LinkReason, blocked: Boolean = false, warn: Boolean = true, final: String = "", unwrap: Boolean = true) =
        LinkCheck(url = url, kind = if (blocked) "blocked" else "web", blocked = blocked, reasons = reasons.toList(), final = final,
            settings = LinkSettings(warn = warn, unwrap = unwrap))

    @Test
    fun aSafeTapOpensAtOnce() {
        val st = LinkSheetState()
        val a = st.checked(LinkRequest("https://example.com/"), check("https://example.com/"))
        assertEquals(LinkAction.Open("https://example.com/", LinkOpenHow.Default), a)
        assertNull(st.sheet)
    }

    @Test
    fun aSuspiciousTapShowsTheWarningAndGoBackOpensNothing() {
        val st = LinkSheetState()
        val r = LinkRequest("https://evil.example/", text = "https://bank.example")
        assertNull(st.checked(r, check("https://evil.example/", mismatch)))
        val s = st.sheet!!
        assertTrue(s.warning)
        assertEquals("text_mismatch", s.check!!.reasons.single().code)
        st.dismiss()
        assertNull(st.sheet)
    }

    @Test
    fun openAnywayOpensAndClosesTheSheet() {
        val st = LinkSheetState()
        st.checked(LinkRequest("https://evil.example/"), check("https://evil.example/", mismatch))
        val a = st.act(LinkAction.Open("https://evil.example/", LinkOpenHow.Default))
        assertEquals(LinkAction.Open("https://evil.example/", LinkOpenHow.Default), a)
        assertNull(st.sheet)
    }

    @Test
    fun withWarningsOffASuspiciousTapOpens() {
        val st = LinkSheetState()
        val a = st.checked(LinkRequest("https://evil.example/"), check("https://evil.example/", mismatch, warn = false))
        assertTrue(a is LinkAction.Open)
        assertNull(st.sheet)
    }

    @Test
    fun aBlockedLinkNeverOpensEvenWithWarningsOff() {
        val st = LinkSheetState()
        val blocked = LinkReason("blocked_scheme", "blocked", true)
        assertNull(st.checked(LinkRequest("javascript:alert(1)"), check("javascript:alert(1)", blocked, blocked = true, warn = false)))
        assertTrue(st.sheet!!.warning)
        assertNull(st.act(LinkAction.Open("javascript:alert(1)", LinkOpenHow.Default)))
        assertEquals(LinkAction.Copy("javascript:alert(1)"), st.act(LinkAction.Copy("javascript:alert(1)")))
    }

    @Test
    fun withoutTheCoreABlockedSchemeIsStillBlocked() {
        val st = LinkSheetState()
        assertNull(st.checked(LinkRequest(" JavaScript:alert(1)"), null))
        assertTrue(st.sheet!!.check!!.blocked)
        assertEquals(LinkAction.Open("https://example.com/", LinkOpenHow.Default), LinkSheetState().checked(LinkRequest("https://example.com/"), null))
    }

    @Test
    fun aLongPressShowsTheLinkSheetWithTheReasons() {
        val st = LinkSheetState()
        assertNull(st.checked(LinkRequest("https://evil.example/", longPress = true), check("https://evil.example/", mismatch)))
        val s = st.sheet!!
        assertFalse(s.warning)
        assertEquals(1, s.check!!.reasons.size)
        assertEquals(LinkAction.Share("https://evil.example/"), st.act(LinkAction.Share("https://evil.example/")))
        // Copy and Share keep the sheet open; Open closes it.
        assertTrue(st.sheet != null)
        st.act(LinkAction.Open("https://evil.example/", LinkOpenHow.BrowserApp))
        assertNull(st.sheet)
    }

    @Test
    fun theUnwrappedTargetShowsOnlyWithTheSetting() {
        val wrapped = "https://eur01.safelinks.protection.outlook.com/?url=https%3A%2F%2Fshop.example%2F"
        assertEquals("https://shop.example/", shownTarget(check(wrapped, final = "https://shop.example/")))
        assertNull(shownTarget(check(wrapped, final = "https://shop.example/", unwrap = false)))
        assertNull(shownTarget(check("https://shop.example/")))
    }

    @Test
    fun theRegistrableDomainIsEmphasised() {
        val url = "https://login.bank.example.co.uk/path?x=example.co.uk"
        val r = domainRange(url, "example.co.uk")!!
        assertEquals("example.co.uk", url.substring(r))
        assertEquals(url.indexOf("example.co.uk"), r.first)
        // A user name before an @ is not the host.
        val trick = "https://bank.example@evil.example/"
        assertEquals("evil.example", trick.substring(domainRange(trick, "evil.example")!!))
        assertNull(domainRange("https://other.example/", "evil.example"))
        assertEquals(1, emphasised(url, "example.co.uk").spanStyles.size)
    }
}
