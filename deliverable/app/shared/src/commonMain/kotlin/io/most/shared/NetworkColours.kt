package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.requiredSize
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.graphics.lerp
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlin.math.abs
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch

/**
 * The one switch between the colour network icons and the one-colour ones (views.md "Network
 * branding"). [DEFAULT] is the look a fresh install has; Settings → Appearance changes [colour] and
 * stores the choice in the core's prefs.
 */
object NetworkLogos {
    const val DEFAULT = true
    const val PREF = "appearance.network_icons"
    var colour by mutableStateOf(DEFAULT)

    /** Reads the stored choice ("colour" or "mono"); an unset pref keeps [DEFAULT]. */
    suspend fun load(api: Api) {
        try { colour = colourFromPref(api.prefs()[PREF]) } catch (e: Exception) { e.rethrowCancellation() }
    }

    suspend fun observe(api: Api) = coroutineScope {
        launch(start = CoroutineStart.UNDISPATCHED) {
            api.client.events.collect { event ->
                event.exchangedPreference(PREF)?.let { colour = colourFromPref(it) }
            }
        }
        load(api)
    }

    suspend fun set(api: Api, on: Boolean) {
        colour = on
        try { api.setPref(0, PREF, if (on) "colour" else "mono") } catch (e: Exception) { e.rethrowCancellation() }
    }

    fun colourFromPref(value: String?): Boolean = when (value) {
        "colour" -> true
        "mono" -> false
        else -> DEFAULT
    }
}

/** What fills a colour network icon's shape (views.md "Network branding"). */
enum class Backdrop {
    /** The brand colour. */
    Brand,
    /** White, for the multi-colour marks and the marks drawn in their brand colour. */
    White,
    /** Instagram's official 2016 gradient. */
    Instagram,
    /** Telegram's official blue gradient. */
    Telegram,
}

/**
 * How a network's icon is coloured while the colour icons are on: [background] is the brand colour
 * and [backdrop] what fills the shape. The icon is [official], drawn in its own colours, when the
 * brand has an official multi-colour mark (OfficialMarks.kt); otherwise the network's mark tinted
 * [mark]. [markScale] sizes the mark against the shape instead of the caller's fraction. An
 * [encircled] mark is itself a filled disc (GitHub's Octocat): in a circle it fills the whole shape.
 */
data class NetworkColours(
    val background: Color,
    val mark: Color = Color.White,
    val backdrop: Backdrop = Backdrop.Brand,
    val official: ImageVector? = null,
    val markScale: Float? = null,
    val encircled: Boolean = false,
    /**
     * The name of a bundled bitmap mark ([bundledMark]) drawn unaltered on the backdrop, for a brand
     * whose owner-supplied mark is a bitmap rather than vector paths; null for the others.
     */
    val bitmapMark: String? = null,
)

/** The Simple Icons slug of a network that has a real mark, or null. */
fun simpleIconsSlug(network: String): String? = when (network) {
    "gmessages" -> "googlemessages"
    "igexport" -> "instagram"
    "whatsapp", "telegram", "messenger", "instagram", "signal", "discord", "reddit", "x", "line", "googlechat", "github", "gmail", "matrix", "xmpp", "localsend", "steam" -> network
    else -> null
}

/**
 * A network's colours (views.md "Network branding"): the brand colour from Simple Icons where the mark
 * comes from there, the official mark and backdrop where the brand has a multi-colour logo or a
 * gradient, a chosen colour for the app's own glyphs, and null for the generic glyph, which stays
 * neutral.
 */
fun networkColours(network: String): NetworkColours? {
    simpleIconsSlug(network)?.let { slug ->
        val hex = BrandMarks.hex[slug] ?: return null
        return when (slug) {
            "instagram" -> NetworkColours(hex, backdrop = Backdrop.Instagram)
            "telegram" -> NetworkColours(hex, backdrop = Backdrop.Telegram, official = OfficialMarks.TelegramPlane, markScale = 1f)
            "messenger" -> NetworkColours(hex, backdrop = Backdrop.White, official = OfficialMarks.Messenger)
            "googlemessages" -> NetworkColours(hex, backdrop = Backdrop.White, official = OfficialMarks.GoogleMessages)
            "gmail" -> NetworkColours(hex, backdrop = Backdrop.White, official = OfficialMarks.Gmail)
            "reddit" -> NetworkColours(hex, mark = hex, backdrop = Backdrop.White, markScale = 0.78f)
            "github", "steam" -> NetworkColours(hex, mark = hex, backdrop = Backdrop.White, markScale = 0.78f, encircled = true)
            else -> NetworkColours(hex)
        }
    }
    return when (network) {
        "linkedin" -> NetworkColours(Color(0xFF0A66C2), official = OfficialMarks.LinkedInLetters, markScale = 0.9f)
        "slack" -> NetworkColours(Color(0xFF4A154B), backdrop = Backdrop.White, official = OfficialMarks.Slack)
        // Microsoft's marks are not in Simple Icons and its logo is not bundled: the app's own
        // glyph in white on Outlook blue (email.md, Outlook, Look).
        "outlook" -> NetworkColours(Color(0xFF0078D4))
        // Bitchat's own look: terminal green on black.
        "bitchat" -> NetworkColours(Color(0xFF0B0B0B), mark = Color(0xFF39D353))
        // KDE Connect: the app's own glyph on KDE blue.
        "kdeconnect" -> NetworkColours(Color(0xFF1D99F3))
        // IRC has no brand: most's own teal.
        "irc" -> NetworkColours(Color(0xFF00897B))
        // Bonjour chat: Apple's Bonjour mark, the bitmap the project owner supplied, unaltered on
        // white; amber, clear of Reddit's orange (xmpp.md "Bonjour chat").
        "bonjour" -> NetworkColours(Color(0xFFF57C00), backdrop = Backdrop.White, bitmapMark = "bonjour", markScale = 0.78f)
        "email" -> NetworkColours(Color(0xFFEA4335))
        "imap", "pop3" -> networkSpec(network)?.let { NetworkColours(it.colour) }
        "androidcalllog" -> NetworkColours(Color(0xFF34A853))
        "androidsms" -> NetworkColours(Color(0xFF3F7E7A))
        // The mux assistant wears the mux mark's teal.
        MuxAINetwork -> NetworkColours(MuxTeal)
        "imessage" -> NetworkColours(Color(0xFF248A3D), backdrop = Backdrop.White,
            bitmapMark = "imessage", markScale = 1f)
        "quickshare" -> NetworkColours(Color(0xFF1E88E5))
        // Google Photos: its pinwheel's yellow.
        "gphotos" -> NetworkColours(Color(0xFFFBBC04))
        "macphotos" -> NetworkColours(Color(0xFF8664CF))
        // Tracking has no brand: a parcel's cardboard brown.
        TrackingNetwork -> NetworkColours(Color(0xFF8D6E63))
        "androidcalendar", "maccalendar", "gcal" -> NetworkColours(Color(0xFF4285F4))
        "androidcontacts", "maccontacts", "qrcontacts" -> NetworkColours(Color(0xFF546E7A))
        "marketplace" -> NetworkColours(Color(0xFF0866FF))
        else -> null
    }
}

/** Telegram's official gradient, top to bottom (telegram.org/img/t_logo.svg). */
val TelegramGradient = listOf(Color(0xFF2AABEE), Color(0xFF229ED9))

/**
 * Instagram's official 2016 gradient (commons.wikimedia.org/wiki/File:Instagram_logo_2016.svg, a
 * 132-unit square): an elliptical yellow, orange-red and magenta glow from below the bottom-left corner,
 * under an elliptical blue-violet wash fading out from the top left. Each ellipse is the file's
 * gradientTransform, as a centre, a rotation and two radii.
 */
fun DrawScope.drawInstagramGradient() {
    val sx = size.width / 132f
    val sy = size.height / 132f
    drawRect(Color(0xFFC837AB))
    ellipticalGradient(Offset(34.534f * sx, 140.001f * sy), -90f, 128.83f * sx, 119.85f * sy,
        arrayOf(0f to Color(0xFFFFDD55), 0.1f to Color(0xFFFFDD55), 0.5f to Color(0xFFFF543E), 1f to Color(0xFFC837AB)))
    ellipticalGradient(Offset(-21.78f * sx, 9.364f * sy), 78.677f, 57.59f * sy, 237.44f * sx,
        arrayOf(0f to Color(0xFF3771C8), 0.128f to Color(0xFF3771C8), 1f to Color(0x006600FF)))
}

/** A radial gradient stretched into an ellipse of radii [rx], [ry] turned by [degrees] about [centre]. */
private fun DrawScope.ellipticalGradient(centre: Offset, degrees: Float, rx: Float, ry: Float, stops: Array<Pair<Float, Color>>) {
    // Far enough, in the unit circle's coordinates, to cover the whole shape from the centre.
    val reach = (abs(centre.x) + abs(centre.y) + size.width + size.height) / minOf(rx, ry) + 1f
    withTransform({
        translate(centre.x, centre.y)
        rotate(degrees, pivot = Offset.Zero)
        scale(rx, ry, pivot = Offset.Zero)
    }) {
        drawRect(Brush.radialGradient(*stops, center = Offset.Zero, radius = 1f),
            topLeft = Offset(-reach, -reach), size = Size(2 * reach, 2 * reach))
    }
}

/**
 * The background a brand colour gets on the current theme: near-black brands (X, Bitchat) are lifted
 * a little on a dark theme, so the tile does not vanish into the surface.
 */
fun brandBackgroundOn(brand: Color, darkTheme: Boolean): Color =
    if (darkTheme && brand.luminance() < 0.03f) lerp(brand, Color.White, 0.2f) else brand

internal fun networkTileMarkSize(size: Dp, fraction: Float, limit: Dp?): Dp {
    val artwork = size * fraction
    return if (limit == null) artwork else minOf(artwork, limit)
}

/**
 * A network's icon as a filled [shape] of [size]: the brand's own logo (see [networkColours]). The
 * generic glyph has no brand and sits in the neutral surface colour. [maxMarkSize] limits the
 * artwork without shrinking its tile.
 */
@Composable
fun NetworkTile(network: String, size: Dp, shape: Shape = CircleShape, markFraction: Float = 0.6f,
    selected: Boolean = false, contentDescription: String? = networkLabel(network), maxMarkSize: Dp? = null) {
    val colours = networkColours(network)
    fun markSize(fraction: Float) = networkTileMarkSize(size, fraction, maxMarkSize)
    val dark = MaterialTheme.colorScheme.surface.luminance() < 0.5f
    var mod = Modifier.size(size).clip(shape)
    mod = if (colours == null) mod.background(MaterialTheme.colorScheme.surfaceVariant) else when (colours.backdrop) {
        Backdrop.White -> mod.background(Color.White)
        Backdrop.Telegram -> mod.background(Brush.verticalGradient(TelegramGradient))
        Backdrop.Instagram -> mod.drawBehind { drawInstagramGradient() }
        Backdrop.Brand -> mod.background(brandBackgroundOn(colours.background, dark))
    }
    // Selected: an accent ring with a thin surface gap inside it, visible on any brand colour.
    if (selected) mod = mod.border(2.dp, MaterialTheme.colorScheme.primary, shape).padding(2.dp)
        .border(1.5.dp, MaterialTheme.colorScheme.surface, shape)
    if (contentDescription != null) mod = mod.semantics { this.contentDescription = contentDescription }
    Box(mod, contentAlignment = Alignment.Center) {
        when {
            colours == null -> Icon(networkGlyph(network), contentDescription = null, tint = MaterialTheme.colorScheme.onSurface,
                modifier = Modifier.size(markSize(markFraction)))
            // A multi-colour mark on white sits a little larger than a white mark on a filled shape.
            colours.bitmapMark != null -> {
                val bitmap = remember(colours.bitmapMark) { bundledMark(colours.bitmapMark) }
                if (bitmap != null) {
                    Image(bitmap, contentDescription = null, contentScale = ContentScale.Fit,
                        modifier = Modifier.size(markSize(colours.markScale ?: (markFraction + 0.1f))))
                } else {
                    Icon(networkGlyph(network), contentDescription = null, tint = colours.background,
                        modifier = Modifier.size(markSize(markFraction)))
                }
            }
            colours.official != null -> Icon(colours.official, contentDescription = null, tint = Color.Unspecified,
                modifier = Modifier.size(markSize(colours.markScale ?: (markFraction + 0.1f))))
            // The whole disc in the brand colour, a hair larger than the clip so no white edge shows.
            colours.encircled && shape == CircleShape -> Icon(networkGlyph(network), contentDescription = null,
                tint = colours.mark, modifier = Modifier.requiredSize(markSize(1.06f)))
            else -> Icon(networkGlyph(network), contentDescription = null, tint = colours.mark,
                modifier = Modifier.size(markSize(colours.markScale ?: markFraction)))
        }
    }
}
