package io.most.shared

import org.owasp.html.AttributePolicy
import org.owasp.html.CssSchema
import org.owasp.html.ElementPolicy
import org.owasp.html.HtmlPolicyBuilder
import org.owasp.html.PolicyFactory
import java.net.URI

/**
 * The email HTML sanitizer (email.md, Rendering), built on the OWASP Java HTML Sanitizer. It was
 * chosen over jsoup because it sanitizes inline CSS property by property: emails depend on inline
 * styles for their layout, and jsoup's safelist can only keep or drop a whole style attribute,
 * which would let url(), expression() or fixed positioning through.
 */
object EmailSanitizer {
    /** Hosts that serve only open-tracking pixels and beacons. */
    val trackerHosts = setOf(
        "mailtrack.io", "mailfoogae.appspot.com", "t.yesware.com", "track.hubspot.com", "t.hubspotemail.net",
        "t.sidekickopen.com", "pixel.mailchimp.com", "list-manage.com", "mandrillapp.com", "sendgrid.net",
        "ct.sendgrid.net", "email.mg.mailgun.net", "open.convertkit-mail.com", "trk.klclick.com",
        "click.mailerlite.com", "pixel.watch", "mailstat.us", "bananatag.com", "getnotify.com",
        "app.streak.com", "mixmax.com", "track.customer.io", "e.customeriomail.com", "links.iterable.com",
        "pixel.app.returnpath.net", "email-analytics.morningbrew.com", "beacon.krxd.net", "pixel.wp.com",
    )

    private val textTags = listOf(
        "a", "abbr", "address", "b", "big", "blockquote", "br", "caption", "center", "cite", "code", "col",
        "colgroup", "dd", "del", "div", "dl", "dt", "em", "figcaption", "figure", "font", "h1", "h2", "h3", "h4",
        "h5", "h6", "hr", "i", "img", "ins", "kbd", "li", "mark", "ol", "p", "pre", "q", "s", "samp", "small",
        "span", "strike", "strong", "sub", "sup", "table", "tbody", "td", "tfoot", "th", "thead", "tr", "tt",
        "u", "ul", "section", "article", "header", "footer", "main", "nav", "aside", "picture",
    )
    private val tableTags = arrayOf("table", "tbody", "thead", "tfoot", "tr", "td", "th", "col", "colgroup", "caption")

    // Layout properties emails rely on, beyond the OWASP default set (which already covers fonts,
    // colours, margins, padding, borders, widths and text alignment). Positioning is not among them.
    // Properties the OWASP CSS table does not know are skipped rather than failing the policy.
    private val extraCss = CssSchema.withProperties(listOf(
        "display", "max-width", "min-width", "max-height", "min-height", "border-collapse", "border-spacing",
        "table-layout", "vertical-align", "white-space", "word-break", "overflow-wrap", "word-wrap",
        "border-radius", "text-transform", "letter-spacing", "line-height", "box-sizing",
    ).filter { runCatching { CssSchema.withProperties(listOf(it)) }.isSuccess })

    private val imgPolicy = ElementPolicy { name, attrs ->
        var src = ""
        var w: String? = null
        var h: String? = null
        var style = ""
        var i = 0
        while (i + 1 < attrs.size) {
            when (attrs[i].lowercase()) {
                "src" -> src = attrs[i + 1]
                "width" -> w = attrs[i + 1]
                "height" -> h = attrs[i + 1]
                "style" -> style = attrs[i + 1]
            }
            i += 2
        }
        if (src.isBlank() || isTrackingPixel(src, w, h, style)) null else name
    }

    val policy: PolicyFactory = HtmlPolicyBuilder()
        .allowElements(*textTags.toTypedArray())
        .allowUrlProtocols("http", "https", "mailto", "tel", "data")
        .allowAttributes("href").matching(AttributePolicy { _, _, v -> v.takeIf { linkOk(it) } }).onElements("a")
        .allowAttributes("src").matching(AttributePolicy { _, _, v -> v.takeIf { imageOk(it) } }).onElements("img")
        .allowAttributes("alt", "width", "height", "border", "align", "hspace", "vspace").onElements("img")
        .allowAttributes("align", "valign", "width", "height", "bgcolor", "border", "cellpadding", "cellspacing",
            "colspan", "rowspan", "nowrap", "span").onElements(*tableTags)
        .allowAttributes("color", "face", "size").onElements("font")
        .allowAttributes("title", "dir", "lang", "align").globally()
        .allowElements(imgPolicy, "img")
        .allowStyling(CssSchema.union(CssSchema.DEFAULT, extraCss))
        .toFactory()

    private fun scheme(url: String) = url.trim().substringBefore(':', "").lowercase()

    fun linkOk(url: String): Boolean = scheme(url) in setOf("http", "https", "mailto", "tel")

    /** Remote images (http/https) and embedded raster images; never data:image/svg+xml, which can script. */
    fun imageOk(url: String): Boolean {
        val u = url.trim().lowercase()
        if (u.startsWith("data:")) {
            return listOf("data:image/png", "data:image/jpeg", "data:image/jpg", "data:image/gif", "data:image/webp").any { u.startsWith(it) }
        }
        return scheme(url) in setOf("http", "https")
    }

    private val pxRe = Regex("""^\s*(\d+(?:\.\d+)?)\s*(px)?\s*$""")

    private fun tiny(v: String?): Boolean = v != null && pxRe.matchEntire(v)?.groupValues?.get(1)?.toDoubleOrNull()?.let { it <= 1.0 } == true

    private fun styleSize(style: String, prop: String): String? =
        Regex("""(?:^|;)\s*$prop\s*:\s*([^;]+)""", RegexOption.IGNORE_CASE).find(style)?.groupValues?.get(1)

    /** A 1×1 (or smaller) image, an invisible one, or one from a known tracker host. */
    fun isTrackingPixel(src: String, width: String?, height: String?, style: String): Boolean {
        val w = width ?: styleSize(style, "width")
        val h = height ?: styleSize(style, "height")
        if (tiny(w) && tiny(h)) return true
        if (Regex("""(?:^|;)\s*(display\s*:\s*none|visibility\s*:\s*hidden)""", RegexOption.IGNORE_CASE).containsMatchIn(style)) return true
        val host = runCatching { URI(src.trim()).host?.lowercase() }.getOrNull() ?: return false
        return trackerHosts.any { host == it || host.endsWith(".$it") }
    }

    fun sanitize(html: String): String = policy.sanitize(html)
}

actual fun sanitizeEmailHtml(html: String): String = EmailSanitizer.sanitize(html)
