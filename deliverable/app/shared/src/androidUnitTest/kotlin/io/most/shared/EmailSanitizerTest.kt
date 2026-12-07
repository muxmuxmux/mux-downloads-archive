package io.most.shared

import kotlin.test.Test
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** Malicious and real-world samples against the email sanitizer (email.md, Rendering). */
class EmailSanitizerTest {
    private fun clean(html: String) = EmailSanitizer.sanitize(html)

    /** The sanitizer escapes characters such as = and @ as numeric entities; compare decoded text. */
    private fun decoded(html: String) = Regex("&#(\\d+);").replace(clean(html)) { it.groupValues[1].toInt().toChar().toString() }

    private fun assertGone(html: String, vararg forbidden: String) {
        val out = clean(html).lowercase()
        for (f in forbidden) assertFalse(out.contains(f.lowercase()), "\"$f\" survived in: $out")
    }

    @Test
    fun scriptsAreRemoved() {
        assertGone("<p>Hi</p><script>alert(1)</script>", "<script", "alert")
        assertGone("<SCRIPT SRC=//evil.example/x.js></SCRIPT>", "script", "evil.example")
        assertGone("<scr<script>ipt>alert(1)</script>", "<script")
        assertGone("<svg onload=alert(1)><circle/></svg>", "<svg", "onload")
        assertGone("<math><mtext><script>alert(1)</script></mtext></math>", "<script")
        // The payload survives only as escaped attribute text, never as an element.
        assertGone("<noscript><p title=\"</noscript><img src=x onerror=alert(1)>\"></noscript>", "<img", "<noscript")
    }

    @Test
    fun eventHandlersAreRemoved() {
        assertGone("<img src=\"https://ok.example/a.png\" onerror=\"alert(1)\">", "onerror", "alert")
        assertGone("<div onclick=\"steal()\" onmouseover='x()'>x</div>", "onclick", "onmouseover", "steal")
        assertGone("<body onload=alert(1)>x</body>", "onload")
        assertGone("<a href=\"https://ok.example\" onfocus=alert(1) autofocus>x</a>", "onfocus")
    }

    @Test
    fun dangerousUrlsAreRemoved() {
        assertGone("<a href=\"javascript:alert(1)\">x</a>", "javascript")
        assertGone("<a href=\"JaVaScRiPt:alert(1)\">x</a>", "javascript")
        assertGone("<a href=\"java&#x09;script:alert(1)\">x</a>", "script:")
        assertGone("<a href=\"&#106;avascript:alert(1)\">x</a>", "avascript")
        assertGone("<a href=\"vbscript:msgbox(1)\">x</a>", "vbscript")
        assertGone("<a href=\"data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==\">x</a>", "data:")
        assertGone("<img src=\"data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=\">", "svg")
        assertGone("<img src=\"javascript:alert(1)\">", "javascript")
        assertGone("<a href=\"file:///etc/passwd\">x</a>", "file:")
    }

    @Test
    fun formsFramesAndEmbedsAreRemoved() {
        assertGone("<form action=\"https://phish.example\"><input name=pw type=password><button>Go</button></form>",
            "<form", "<input", "<button", "phish.example")
        assertGone("<iframe src=\"https://evil.example\"></iframe>", "iframe", "evil.example")
        assertGone("<object data=\"x.swf\"></object><embed src=\"x.swf\">", "<object", "<embed", "swf")
        assertGone("<meta http-equiv=\"refresh\" content=\"0;url=https://evil.example\">", "<meta", "refresh")
        assertGone("<base href=\"https://evil.example/\">", "<base", "evil.example")
        assertGone("<link rel=stylesheet href=\"https://evil.example/x.css\">", "<link", "evil.example")
        assertGone("<style>body{background:url(https://evil.example/t.gif)}</style>", "<style", "evil.example")
    }

    @Test
    fun dangerousCssIsRemoved() {
        assertGone("<div style=\"background-image:url(https://track.example/p.gif)\">x</div>", "url(", "track.example")
        assertGone("<div style=\"width:expression(alert(1))\">x</div>", "expression")
        assertGone("<div style=\"position:fixed;top:0;left:0;width:100%;height:100%\">Fake login</div>", "position", "fixed")
        assertGone("<div style=\"behavior:url(x.htc)\">x</div>", "behavior")
        assertGone("<div style=\"-moz-binding:url(x.xml#xss)\">x</div>", "binding")
    }

    @Test
    fun layoutTablesAndInlineStylesSurvive() {
        val out = decoded("""<table width="600" cellpadding="0" cellspacing="0" border="0" align="center" bgcolor="#f4f4f4">
            <tr><td valign="top" style="padding:16px;color:#333333;font-family:Arial,sans-serif;font-size:14px;text-align:center">
            <h1 style="margin:0;font-weight:bold">Weekly deals</h1><p>Save <b>20%</b> today. <a href="https://shop.example/deals">Shop now</a></p>
            <img src="https://cdn.shop.example/hero.jpg" width="600" height="300" alt="Hero"></td></tr></table>""")
        for (kept in listOf("<table", "width=\"600\"", "cellpadding=\"0\"", "bgcolor=\"#f4f4f4\"", "valign=\"top\"", "padding:16px",
            "color:#333333", "text-align:center", "<h1", "<b>", "href=\"https://shop.example/deals\"", "hero.jpg")) {
            assertTrue(out.contains(kept), "\"$kept\" was dropped from: $out")
        }
    }

    @Test
    fun inlineImagesAndLinksSurvive() {
        val out = decoded("<p><img src=\"data:image/png;base64,iVBORw0KGgo=\" alt=\"logo\"> <a href=\"mailto:a@example.com\">mail</a> <a href=\"tel:+16135550123\">call</a></p>")
        assertTrue(out.contains("data:image/png;base64,iVBORw0KGgo="), out)
        assertTrue(out.contains("mailto:a@example.com") && out.contains("tel:+16135550123"), out)
    }

    @Test
    fun trackingPixelsAreRemoved() {
        assertGone("<img src=\"https://shop.example/open?id=1\" width=\"1\" height=\"1\">", "shop.example")
        assertGone("<img src=\"https://shop.example/o.gif\" style=\"width:1px;height:1px\">", "shop.example")
        assertGone("<img src=\"https://shop.example/o.gif\" width=\"0\" height=\"0\" border=\"0\">", "shop.example")
        assertGone("<img src=\"https://u123.ct.sendgrid.net/wf/open?upn=x\" width=\"600\">", "sendgrid")
        assertGone("<img src=\"https://mailtrack.io/trace/mail/abc.png\">", "mailtrack")
        val kept = clean("<img src=\"https://cdn.shop.example/logo.png\" width=\"120\" height=\"40\">")
        assertTrue(kept.contains("logo.png"), kept)
    }
}

class EmailSanitizerLayoutTest {
    @Test
    fun fixedWidthNewsletterKeepsItsWidthsForFitting() {
        val out = EmailSanitizer.sanitize("""<table width="640" style="width:640px;table-layout:fixed"><tr><td width="320">A</td><td width="320">B</td></tr></table>""")
        assertTrue(out.contains("width=\"640\"") && out.contains("width:640px") && out.contains("table-layout:fixed"), out)
    }
}
