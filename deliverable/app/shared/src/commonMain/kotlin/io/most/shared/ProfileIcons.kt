package io.most.shared

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.PathBuilder
import androidx.compose.ui.graphics.vector.path
import androidx.compose.ui.unit.dp

// The fixed icon set of profiles (views.md "Global, custom profiles and All"): simple line
// glyphs in the app's glyph style, on a 24×24 viewport, tinted by the caller.

private fun profileGlyph(name: String, block: PathBuilder.() -> Unit): ImageVector =
    ImageVector.Builder(name = "profile_$name", defaultWidth = 24.dp, defaultHeight = 24.dp, viewportWidth = 24f, viewportHeight = 24f)
        .apply {
            path(fill = null, stroke = SolidColor(Color.Black), strokeLineWidth = 2f, strokeLineCap = StrokeCap.Round,
                strokeLineJoin = StrokeJoin.Round, pathBuilder = block)
        }.build()

private fun PathBuilder.circle(cx: Float, cy: Float, r: Float) {
    moveTo(cx - r, cy)
    arcTo(r, r, 0f, true, true, cx + r, cy)
    arcTo(r, r, 0f, true, true, cx - r, cy)
    close()
}

object ProfileIcons {
    val Global = profileGlyph("global") {
        circle(12f, 12f, 9f)
        moveTo(3f, 12f); lineTo(21f, 12f)
        moveTo(12f, 3f); arcTo(14f, 14f, 0f, false, true, 12f, 21f)
        moveTo(12f, 3f); arcTo(14f, 14f, 0f, false, false, 12f, 21f)
    }
    val Everything = profileGlyph("everything") {
        moveTo(12f, 3f); lineTo(21f, 8f); lineTo(12f, 13f); lineTo(3f, 8f); close()
        moveTo(3f, 12.5f); lineTo(12f, 17.5f); lineTo(21f, 12.5f)
        moveTo(3f, 16.5f); lineTo(12f, 21.5f); lineTo(21f, 16.5f)
    }
    val Briefcase = profileGlyph("briefcase") {
        moveTo(4f, 7f); lineTo(20f, 7f); lineTo(20f, 20f); lineTo(4f, 20f); close()
        moveTo(9f, 7f); lineTo(9f, 4f); lineTo(15f, 4f); lineTo(15f, 7f)
        moveTo(4f, 13f); lineTo(20f, 13f)
    }
    val Home = profileGlyph("home") {
        moveTo(3f, 11f); lineTo(12f, 3.5f); lineTo(21f, 11f)
        moveTo(5.5f, 9f); lineTo(5.5f, 20f); lineTo(18.5f, 20f); lineTo(18.5f, 9f)
        moveTo(10f, 20f); lineTo(10f, 14f); lineTo(14f, 14f); lineTo(14f, 20f)
    }
    val Heart = profileGlyph("heart") {
        moveTo(12f, 20f)
        curveTo(5f, 15f, 3f, 11.5f, 3f, 8.5f)
        curveTo(3f, 5.5f, 5.3f, 4f, 7.5f, 4f)
        curveTo(9.5f, 4f, 11f, 5.2f, 12f, 7f)
        curveTo(13f, 5.2f, 14.5f, 4f, 16.5f, 4f)
        curveTo(18.7f, 4f, 21f, 5.5f, 21f, 8.5f)
        curveTo(21f, 11.5f, 19f, 15f, 12f, 20f)
        close()
    }
    val Star = profileGlyph("star") {
        moveTo(12f, 3f); lineTo(14.6f, 8.6f); lineTo(20.6f, 9.2f); lineTo(16f, 13.3f); lineTo(17.3f, 19.3f)
        lineTo(12f, 16.2f); lineTo(6.7f, 19.3f); lineTo(8f, 13.3f); lineTo(3.4f, 9.2f); lineTo(9.4f, 8.6f); close()
    }
    val People = profileGlyph("people") {
        circle(9f, 8f, 3.5f)
        moveTo(2.5f, 20f); curveTo(2.5f, 15.5f, 5.5f, 13.5f, 9f, 13.5f); curveTo(12.5f, 13.5f, 15.5f, 15.5f, 15.5f, 20f)
        moveTo(15.5f, 4.8f); curveTo(17.5f, 5.2f, 18.5f, 6.5f, 18.5f, 8f); curveTo(18.5f, 9.5f, 17.5f, 10.8f, 15.5f, 11.2f)
        moveTo(17.5f, 14f); curveTo(20f, 14.8f, 21.5f, 16.8f, 21.5f, 20f)
    }
    val Book = profileGlyph("book") {
        moveTo(12f, 6f); curveTo(10f, 4.5f, 6f, 4f, 3f, 5f); lineTo(3f, 19f); curveTo(6f, 18f, 10f, 18.5f, 12f, 20f)
        curveTo(14f, 18.5f, 18f, 18f, 21f, 19f); lineTo(21f, 5f); curveTo(18f, 4f, 14f, 4.5f, 12f, 6f); close()
        moveTo(12f, 6f); lineTo(12f, 20f)
    }
    val Moon = profileGlyph("moon") {
        moveTo(20f, 14.5f)
        arcTo(8.5f, 8.5f, 0f, true, true, 9.5f, 4f)
        arcTo(7f, 7f, 0f, false, false, 20f, 14.5f)
        close()
    }
    val Code = profileGlyph("code") {
        moveTo(8f, 7f); lineTo(3f, 12f); lineTo(8f, 17f)
        moveTo(16f, 7f); lineTo(21f, 12f); lineTo(16f, 17f)
        moveTo(14f, 4f); lineTo(10f, 20f)
    }
    val Ball = profileGlyph("ball") {
        circle(12f, 12f, 9f)
        moveTo(5.6f, 5.6f); curveTo(9f, 9f, 9f, 15f, 5.6f, 18.4f)
        moveTo(18.4f, 5.6f); curveTo(15f, 9f, 15f, 15f, 18.4f, 18.4f)
    }
    val Plane = profileGlyph("plane") {
        moveTo(21f, 4f); lineTo(3f, 11f); lineTo(10f, 13f); lineTo(12f, 20f); close()
        moveTo(10f, 13f); lineTo(21f, 4f)
    }

    /** The icons a custom profile can take, by stored name, in the picker's order. */
    val choices: List<Pair<String, ImageVector>> = listOf(
        "briefcase" to Briefcase, "home" to Home, "heart" to Heart, "people" to People, "star" to Star,
        "book" to Book, "code" to Code, "ball" to Ball, "plane" to Plane, "moon" to Moon, GlobalProfileId to Global,
    )

    fun of(name: String): ImageVector = when (name) {
        GlobalProfileId -> Global
        EverythingProfileId -> Everything
        else -> choices.firstOrNull { it.first == name }?.second ?: Star
    }
}
