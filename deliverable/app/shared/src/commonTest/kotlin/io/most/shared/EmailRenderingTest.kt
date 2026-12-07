package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertSame
import kotlin.test.assertTrue

class EmailRenderingTest {
    @Test
    fun linksAreFoundInPlainText() {
        val links = findLinks("See https://example.com/a?b=1, or www.most.example. Not a link: foo.bar")
        assertEquals(listOf("https://example.com/a?b=1", "https://www.most.example"), links.map { it.second })
    }

    @Test
    fun linkifyKeepsTheTextAndAddsLinks() {
        val text = linkify("Go to https://example.com now")
        assertEquals("Go to https://example.com now", text.text)
        // Links are LinkText's own annotations, so a long-press can show the link sheet (links.md).
        val links = text.getStringAnnotations(LINK_TAG, 0, text.length)
        assertEquals(1, links.size)
        assertEquals("https://example.com", links[0].item)
    }

    @Test
    fun documentCarriesTheCspAndALightCard() {
        val doc = buildEmailDocument("<p>Hi</p>", "default-src 'none'; img-src data:")
        assertTrue(doc.contains("http-equiv=\"Content-Security-Policy\" content=\"default-src 'none'; img-src data:\""), doc)
        assertTrue(doc.contains("width=device-width"), doc)
        assertTrue(doc.contains("background:#ffffff"), doc)
        assertTrue(doc.contains("<body><p>Hi</p></body>"), doc)
    }

    @Test
    fun theCspCannotBeBrokenOutOf() {
        val doc = buildEmailDocument("", "a\"><script>x</script>")
        assertTrue(!doc.contains("<script>"), doc)
    }

    @Test
    fun preparedEmailsKeepSanitizedHtmlAndQuotedHistoryAndAreCached() = kotlinx.coroutines.test.runTest {
        val fake = RenderFake()
        val api = Api(fake)
        val p = prepareEmail(api, 4242L, false)
        assertTrue(platformCapabilities.htmlMail)
        assertFalse(p.response.rendered.plain)
        assertTrue(p.response.rendered.remoteImages)
        assertTrue(p.response.remoteAllowed)
        assertTrue(p.response.alwaysRemote)
        assertTrue(p.body.contains("<p>Hi</p>") && !p.body.contains("script") && !p.body.contains("onclick"), p.body)
        assertTrue(p.quoted!!.contains("Old"), p.quoted)
        assertFalse(p.body.contains("Old"), p.body)
        assertSame(p, prepareEmail(api, 4242L, false))
        assertEquals(1, fake.calls)
    }
}

// Fixed-width newsletters, wide tables and long URLs (email.md, Fit to width).
class EmailFitTest {
    private val newsletter = buildEmailDocument(
        "<table width=\"600\" style=\"width:600px\"><tr><td><img src=\"data:image/png;base64,AA==\" width=\"600\"></td></tr>" +
            "<tr><td>Read https://example.com/a/very/long/path/that/never/breaks/naturally?with=query&and=more</td></tr></table>",
        "default-src 'none'",
    )

    @Test
    fun theDocumentWrapsLongWordsAndShrinksImages() {
        assertTrue(newsletter.contains("overflow-wrap:anywhere"), newsletter)
        assertTrue(newsletter.contains("img{max-width:100%;height:auto;}"), newsletter)
        assertTrue(newsletter.contains("td,th,a{overflow-wrap:anywhere;word-break:break-word;}"), newsletter)
    }

    @Test
    fun aWidePageIsScaledToFitAndClipped() {
        // A 600 px table in a 360 px bubble: zoom 0.6, applied in the head, sideways overflow clipped.
        val fitted = withZoom(newsletter, 360f / 600f)
        assertTrue(fitted.contains("<style>html{zoom:0.6;}html,body{overflow-x:hidden;}</style></head>"), fitted)
        assertTrue(fitted.indexOf("zoom:0.6") < fitted.indexOf("<body>"), fitted)
        // The CSP stays first in the head.
        assertTrue(fitted.indexOf("Content-Security-Policy") < fitted.indexOf("zoom:0.6"), fitted)
    }

    @Test
    fun aPageThatFitsIsLeftAlone() {
        assertEquals(newsletter, withZoom(newsletter, 1f))
        assertEquals(newsletter, withZoom(newsletter, 0.9995f))
    }
}

private class RenderFake : CoreClient {
    var calls = 0
    override val events: SharedFlow<JsonObject> = MutableSharedFlow()
    override suspend fun call(method: String, params: JsonObject): JsonElement {
        check(method == "email.html") { method }
        calls++
        return MostJson.parseToJsonElement(
            """{"rendered":{"html":"<p onclick=\"x()\">Hi</p><script>alert(1)</script>","quoted":"<blockquote>Old</blockquote>","text":"Hi","quoted_text":"Old","csp":"default-src 'none'","remote_images":true},"remote_allowed":true,"always_remote":true}""",
        )
    }
}

class EmailHeightTest {
    @Test
    fun theInlineCapIsSixtyPercentAtMost480() {
        assertEquals(480f, inlineEmailCapDp(900f))
        assertEquals(360f, inlineEmailCapDp(600f))
        assertEquals(160f, inlineEmailCapDp(200f))
    }

    @Test
    fun storedHeightsAreVersioned() {
        assertEquals("v2:main/false", viewHeightKey("main", false))
        // Heights stored before the fix (unversioned keys) are never read.
        assertTrue(viewHeightKey("main", false) != "main/false")
    }

    @Test
    fun thePageIsNeverAsTallAsTheView() {
        val doc = buildEmailDocument("<div>x</div>", "default-src 'none'")
        assertTrue(doc.contains("height:auto!important;min-height:0!important"), doc)
    }

    @Test
    fun autoReplyFlagDecodes() {
        val flagged = MostJson.decodeFromJsonElement<EmailPayload>(MostJson.parseToJsonElement(
            """{"subject":"Automatic reply: Lunch","from":{"addr":"alice@example.com"},"auto_reply":true}"""))
        assertTrue(flagged.autoReply)
        val plain = MostJson.decodeFromJsonElement<EmailPayload>(MostJson.parseToJsonElement("""{"subject":"Lunch"}"""))
        assertFalse(plain.autoReply)
    }
}
