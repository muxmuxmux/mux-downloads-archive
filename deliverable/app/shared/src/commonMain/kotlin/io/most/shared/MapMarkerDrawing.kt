package io.most.shared

import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.sp
import kotlin.math.roundToInt

internal class MapPhotoVisual(val group: MapPhotoGroup, val size: Float, val density: Float, rest: Offset) {
    val photoUris = mapPhotoPreviews(group.photos)
    private val radius = size * (0.65f + (photoUris.size - 1).coerceAtLeast(0) * 0.21f)
    val body = MapMarkerBody(group.key, rest, radius, anchor = group.anchor)

    fun hit(at: Offset, tap: Offset): Boolean = (tap - at).getDistance() <= radius + 6f * density
}

internal fun DrawScope.drawMapAnchor(start: Offset, anchor: Offset, density: Float, color: Color, alpha: Float) {
    if ((anchor - start).getDistance() <= 4f * density) return
    drawLine(color.copy(alpha = 0.29f * alpha), start, anchor, strokeWidth = density)
    drawCircle(color.copy(alpha = 0.43f * alpha), 1.3f * density, anchor)
}

internal fun DrawScope.drawMapPerson(marker: PlacedMapPerson, at: Offset, face: Float, picture: ImageBitmap?,
    initials: MutableMap<String, TextLayoutResult>, density: Density, measurer: TextMeasurer, accent: Color,
    onSurface: Color, opacity: Float = 1f) {
    val d = density.density
    val radius = face / 2f
    val baseStyle = faceStyle(marker.person.tier)
    val style = baseStyle.copy(alpha = baseStyle.alpha * opacity)
    if (marker.exact) {
        val base = at + Offset(0f, radius - 1.5f * d)
        val tip = if ((marker.anchor - base).getDistance() <= 11f * d) marker.anchor else base + Offset(0f, 7f * d)
        drawPath(Path().apply {
            moveTo(base.x - face * 0.22f, base.y)
            lineTo(base.x + face * 0.22f, base.y)
            lineTo(tip.x, tip.y)
            close()
        }, Color.White.copy(alpha = style.alpha))
        if (tip != marker.anchor) drawMapAnchor(tip, marker.anchor, d, onSurface, style.alpha)
    } else {
        drawMapAnchor(at, marker.anchor, d, onSurface, style.alpha)
    }
    if (style.halo) {
        val halo = face * 0.94f
        drawCircle(Brush.radialGradient(listOf(accent.copy(alpha = 0.35f * opacity), accent.copy(alpha = 0f)), at, halo), halo, at)
    }
    drawCircle(Color.Black.copy(alpha = 0.15f * style.alpha), radius + 1.6f * d, at + Offset(0f, d))
    drawCircle(Color.White.copy(alpha = style.alpha), radius + d, at)
    if (style.dashed) drawCircle(accent.copy(alpha = opacity), radius + 2.1f * d, at,
        style = Stroke(width = 1.2f * d, pathEffect = PathEffect.dashPathEffect(floatArrayOf(3.5f * d, 3f * d))))
    if (picture != null) {
        drawMapMarkerImage(picture, at - Offset(radius, radius), face, style.alpha)
    } else {
        drawCircle(forceGroupColour(marker.person.id).copy(alpha = style.alpha), radius, at)
        val letter = avatarLetter(marker.person.name)
        val px = face.roundToInt().coerceAtLeast(1)
        val text = initials.getOrPut("$letter/$px") {
            val em = if (letter.length > 1) 0.26f else 0.45f
            measurer.measure(letter, TextStyle(color = Color.White,
                fontSize = (px * em / d / density.fontScale).sp, fontWeight = FontWeight.Bold))
        }
        drawText(text, topLeft = Offset(at.x - text.size.width / 2f, at.y - text.size.height / 2f), alpha = style.alpha)
    }
}

internal fun DrawScope.drawMapPhotos(marker: MapPhotoVisual, at: Offset, thumbs: Map<String, ImageBitmap>,
    surface: Color, onSurface: Color, placeholder: Color, measurer: TextMeasurer, alpha: Float,
    outline: Color = surface, outlineWidth: Float = 1f,
) {
    val size = marker.size
    val corner = CornerRadius(size * 0.22f)
    val cards = marker.photoUris.size.coerceAtLeast(1)
    val step = Offset(size * 0.32f, -size * 0.19f)
    val start = at - Offset(size / 2, size / 2) - step * ((cards - 1) / 2f)
    drawMapAnchor(at, marker.group.anchor, marker.density, onSurface, alpha)
    for (i in cards - 1 downTo 0) {
        val top = start + step * i.toFloat()
        val img = marker.photoUris.getOrNull(i)?.let { thumbs[it] }
        drawRoundRect(Color.Black.copy(alpha = 0.12f * alpha), top + Offset(0f, marker.density), Size(size, size), corner)
        if (img == null) drawRoundRect(placeholder.copy(alpha = alpha), top, Size(size, size), corner)
        else drawMapMarkerImage(img, top, size, alpha)
        drawRoundRect(outline.copy(alpha = alpha), top, Size(size, size), corner, style = Stroke(width = outlineWidth))
    }
    if (marker.group.count > 1) {
        val badge = at + Offset(size * 0.36f, size * 0.49f)
        drawMapMarkerCount(badge, marker.group.count, marker.density, measurer, surface, onSurface, alpha)
    }
}

private fun DrawScope.drawMapMarkerCount(at: Offset, count: Int, density: Float, measurer: TextMeasurer,
    surface: Color, onSurface: Color, alpha: Float) {
    val text = measurer.measure(count.toString(), TextStyle(color = onSurface, fontSize = 9.sp, fontWeight = FontWeight.Bold))
    val padding = 3.5f * density
    val width = text.size.width + padding * 2f
    val height = text.size.height.toFloat()
    val top = at - Offset(width / 2f, height / 2f)
    drawRoundRect(surface.copy(alpha = 0.94f * alpha), top, Size(width, height), CornerRadius(height / 2f))
    drawText(text, topLeft = top + Offset(padding, 0f), alpha = alpha)
}

private fun DrawScope.drawMapMarkerImage(img: ImageBitmap, top: Offset, size: Float, alpha: Float) {
    val px = size.roundToInt().coerceAtLeast(1)
    drawImage(img, srcOffset = IntOffset.Zero, srcSize = IntSize(img.width, img.height),
        dstOffset = IntOffset(top.x.roundToInt(), top.y.roundToInt()), dstSize = IntSize(px, px), alpha = alpha)
}
