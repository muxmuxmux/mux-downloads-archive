package io.most.shared

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.Shadow
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.scale
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.graphics.layer.GraphicsLayer
import androidx.compose.ui.graphics.layer.drawLayer
import androidx.compose.ui.graphics.rememberGraphicsLayer
import androidx.compose.ui.graphics.vector.rememberVectorPainter
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.launch
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt

// Sharing a picture of the Graph page or the Map (graph.md "Sharing a picture"): a framing mode
// over the live view, then exactly the framed area, with the mux mark in the bottom right corner,
// to the phone's share sheet.

/** Shares a picture: one cache file, overwritten each time, handed over as a content:// link. */
@Composable
expect fun rememberImageSharer(onError: (String) -> Unit): (image: ImageBitmap, title: String) -> Unit

/** Records what a view draws into [layer], so it can be turned into a picture. */
fun Modifier.recordInto(layer: GraphicsLayer): Modifier = drawWithContent {
    layer.record { this@drawWithContent.drawContent() }
    drawLayer(layer)
}

/** The branding's words. */
object ShareBrand {
    const val Wordmark = MuxName
    const val MapAttribution = "© OpenStreetMap contributors"
}

/** The share frame, in the view's pixels. */
data class FrameRect(val left: Float, val top: Float, val width: Float, val height: Float) {
    val right: Float get() = left + width
    val bottom: Float get() = top + height
    val centerX: Float get() = left + width / 2
}

/**
 * Where the share frame sits (graph.md "Sharing a picture"): square, as wide as the view allows
 * within [margin], centred between [topReserve] and the controls' [bottomReserve]. Dragging either
 * edge moves both, so the frame stays centred; its height goes from a third of its width up to the
 * space available.
 */
object ShareFrameGeometry {
    fun initial(viewW: Float, viewH: Float, margin: Float, topReserve: Float, bottomReserve: Float): FrameRect {
        val availTop = topReserve
        val availH = max(1f, viewH - bottomReserve - availTop)
        val side = max(1f, min(viewW - 2 * margin, availH))
        return FrameRect((viewW - side) / 2, availTop + (availH - side) / 2, side, side)
    }

    fun minHeight(f: FrameRect): Float = f.width / 3

    /**
     * The frame after dragging its top ([topEdge]) or bottom edge by [dy]: the other edge moves the
     * opposite way, so the centre stays put.
     */
    fun dragEdge(f: FrameRect, topEdge: Boolean, dy: Float, viewH: Float, topReserve: Float, bottomReserve: Float): FrameRect {
        val centre = f.top + f.height / 2
        val maxH = max(0f, 2 * min(centre - topReserve, viewH - bottomReserve - centre))
        val minH = min(minHeight(f), maxH)
        val grow = if (topEdge) -dy else dy
        val h = (f.height + 2 * grow).coerceIn(minH, max(minH, maxH))
        return f.copy(top = centre - h / 2, height = h)
    }
}

/** A crop in a picture's pixels. */
data class PixelCrop(val left: Int, val top: Int, val width: Int, val height: Int)

/** The part of a [viewW] by [viewH] view the frame covers, in whole pixels, kept inside the view. */
fun exportCrop(frame: FrameRect, viewW: Float, viewH: Float): PixelCrop {
    val l = frame.left.coerceIn(0f, viewW).roundToInt()
    val t = frame.top.coerceIn(0f, viewH).roundToInt()
    val r = frame.right.coerceIn(0f, viewW).roundToInt()
    val b = frame.bottom.coerceIn(0f, viewH).roundToInt()
    return PixelCrop(l, t, max(1, r - l), max(1, b - t))
}

/** How much larger than on screen the picture is drawn: up to twice, at most 2048 pixels on its longer side. */
fun exportScale(crop: PixelCrop): Float = (2048f / max(crop.width, crop.height)).coerceIn(1f, 2f)

/** The size of the mux mark on a [w] by [h] picture: a fifteenth of its shorter side, 32 to 160 pixels. */
fun brandMarkSize(w: Float, h: Float): Float = (min(w, h) / 15f).coerceIn(32f, 160f)

/** Where the mark and the wordmark go on a picture: the mark's square and the wordmark's top left. */
data class BrandLayout(val mark: Rect, val textLeft: Float, val textTop: Float)

/**
 * The mux mark and the wordmark (measured [textW] by [textH]) in the bottom right corner of a [w]
 * by [h] picture, the wordmark rightmost, both a half mark's width in from the edges.
 */
fun brandLayout(w: Float, h: Float, textW: Float, textH: Float): BrandLayout {
    val mark = brandMarkSize(w, h)
    val margin = mark / 2
    val textLeft = w - margin - textW
    val markLeft = textLeft - mark * 0.25f - mark
    val markTop = h - margin - mark
    return BrandLayout(Rect(markLeft, markTop, markLeft + mark, markTop + mark), textLeft, markTop + (mark - textH) / 2)
}

/** Sharing a view: whether it is being framed, whether names show, and the frame. */
class ShareState {
    var framing by mutableStateOf(false)
    /** The Names chip: on (checked) shows names, off hides them. */
    var showNames by mutableStateOf(true)
    var frame by mutableStateOf<FrameRect?>(null)

    fun start() { frame = null; framing = true }
    fun stop() { framing = false }
    fun toggleNames() { showNames = !showNames }
    /** Whether the view should leave names out now (only while framing, with Names off). */
    val namesHidden: Boolean get() = framing && !showNames
}

/** Lays a view out so it can be shared: what it draws is recorded into [layer]. */
@Composable
fun ShareFrame(state: ShareState, layer: GraphicsLayer, modifier: Modifier, content: @Composable BoxScope.() -> Unit) {
    Box(modifier.recordInto(layer)) { content() }
}

/**
 * The framing mode over a view (graph.md "Sharing a picture"): the dimmed outside, the frame with
 * its camera badge and edge handles, and Names, Cancel and Share. [layer] records the view;
 * [attribution] is added to the picture's bottom left.
 */
@Composable
fun BoxScope.ShareFraming(state: ShareState, layer: GraphicsLayer, title: String, attribution: String? = null, onError: (String) -> Unit) {
    // Remembered whether or not framing shows: the sharer's work (writing the file, opening the
    // share sheet) runs on a scope that must outlive the framing mode it ends.
    val share = rememberImageSharer(onError)
    val density = LocalDensity.current
    val layoutDirection = LocalLayoutDirection.current
    val measurer = rememberTextMeasurer()
    val logo = rememberVectorPainter(MuxLogo)
    val exportLayer = rememberGraphicsLayer()
    val scope = rememberCoroutineScope()
    var busy by remember { mutableStateOf(false) }
    if (!state.framing) return
    PlatformBackHandler(enabled = true) { state.stop() }
    BoxWithConstraints(Modifier.matchParentSize()) {
        val w = with(density) { maxWidth.toPx() }
        val h = with(density) { maxHeight.toPx() }
        val margin = with(density) { 16.dp.toPx() }
        val topReserve = with(density) { 16.dp.toPx() }
        val bottomReserve = with(density) { 84.dp.toPx() }
        val initial = ShareFrameGeometry.initial(w, h, margin, topReserve, bottomReserve)
        // A new frame each time framing starts, and when the view changes size.
        androidx.compose.runtime.LaunchedEffect(w, h) { state.frame = initial }
        val f = state.frame ?: initial
        // Dim outside the frame; the view underneath stays live for pan and zoom.
        Canvas(Modifier.fillMaxSize()) {
            val dim = Color.Black.copy(alpha = 0.38f)
            drawRect(dim, Offset.Zero, Size(size.width, f.top))
            drawRect(dim, Offset(0f, f.bottom), Size(size.width, size.height - f.bottom))
            drawRect(dim, Offset(0f, f.top), Size(f.left, f.height))
            drawRect(dim, Offset(f.right, f.top), Size(size.width - f.right, f.height))
            drawRect(Color.Black.copy(alpha = 0.35f), Offset(f.left - 1.5f, f.top - 1.5f), Size(f.width + 3f, f.height + 3f), style = Stroke(1.5f))
            drawRect(Color.White, Offset(f.left, f.top), Size(f.width, f.height), style = Stroke(2.dp.toPx()))
        }
        // The camera badge on the frame's top left corner.
        val badge = 32.dp
        val badgePx = with(density) { badge.toPx() }
        Surface(shape = CircleShape, color = MaterialTheme.colorScheme.surface, shadowElevation = 3.dp,
            modifier = Modifier.offset { IntOffset((f.left - badgePx / 2).roundToInt(), (f.top - badgePx / 2).roundToInt()) }.size(badge)) {
            Box(contentAlignment = Alignment.Center) { Icon(Glyphs.Camera, contentDescription = "Shared area", modifier = Modifier.size(18.dp)) }
        }
        // Handles on the top and bottom edges change the frame's height.
        for (topEdge in listOf(true, false)) {
            val hw = with(density) { 64.dp.toPx() }
            val hh = with(density) { 28.dp.toPx() }
            val y = if (topEdge) f.top else f.bottom
            Box(Modifier.offset { IntOffset((f.centerX - hw / 2).roundToInt(), (y - hh / 2).roundToInt()) }.size(64.dp, 28.dp)
                .pointerInput(topEdge, w, h) {
                    detectVerticalDragGestures { ch, dy ->
                        ch.consume()
                        state.frame = ShareFrameGeometry.dragEdge(state.frame ?: f, topEdge, dy, h, topReserve, bottomReserve)
                    }
                }, contentAlignment = Alignment.Center) {
                Box(Modifier.size(40.dp, 6.dp).background(Color.White, RoundedCornerShape(3.dp)))
            }
        }
        Row(Modifier.align(Alignment.BottomCenter).padding(12.dp)
            .background(MaterialTheme.colorScheme.surface.copy(alpha = 0.94f), RoundedCornerShape(28.dp)).padding(horizontal = 10.dp, vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            // Names: checked shows them, unchecked hides them (people's names on the Graph, place names on the Map).
            FilterChip(selected = state.showNames, onClick = { state.toggleNames() }, label = { Text("Names") },
                leadingIcon = if (state.showNames) { { Icon(Glyphs.Check, contentDescription = null, modifier = Modifier.size(16.dp)) } } else null)
            TextButton(onClick = { state.stop() }) { Text("Cancel") }
            Button(enabled = !busy, onClick = {
                busy = true
                scope.launch {
                    try {
                        val crop = exportCrop(state.frame ?: f, w, h)
                        val k = exportScale(crop)
                        val outW = (crop.width * k).roundToInt()
                        val outH = (crop.height * k).roundToInt()
                        val mark = brandMarkSize(outW.toFloat(), outH.toFloat())
                        val shadow = Shadow(Color.Black.copy(alpha = 0.6f), Offset(0f, mark * 0.04f), blurRadius = mark * 0.18f)
                        val word = measurer.measure(ShareBrand.Wordmark, TextStyle(color = Color.White, fontWeight = FontWeight.SemiBold,
                            fontSize = with(density) { (mark * 0.62f).toSp() }, shadow = shadow))
                        val place = brandLayout(outW.toFloat(), outH.toFloat(), word.size.width.toFloat(), word.size.height.toFloat())
                        val credit = attribution?.let {
                            measurer.measure(it, TextStyle(color = Color.Black.copy(alpha = 0.8f), fontSize = with(density) { max(22f, mark * 0.26f).toSp() },
                                shadow = Shadow(Color.White, Offset.Zero, blurRadius = mark * 0.08f)))
                        }
                        exportLayer.record(density, layoutDirection, IntSize(outW, outH)) {
                            scale(k, k, pivot = Offset.Zero) { translate(-crop.left.toFloat(), -crop.top.toFloat()) { drawLayer(layer) } }
                            // A soft shade behind the mark keeps it readable on any picture.
                            val m = place.mark
                            drawCircle(Brush.radialGradient(listOf(Color.Black.copy(alpha = 0.32f), Color.Transparent), m.center, m.width * 0.75f),
                                m.width * 0.75f, m.center)
                            translate(m.left, m.top) { with(logo) { draw(Size(m.width, m.height)) } }
                            drawText(word, topLeft = Offset(place.textLeft, place.textTop))
                            credit?.let { drawText(it, topLeft = Offset(mark / 2, outH - mark / 2 - it.size.height)) }
                        }
                        share(exportLayer.toImageBitmap(), title)
                        state.stop()
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        onError("The picture could not be made")
                    } finally {
                        busy = false
                    }
                }
            }) { Text("Share") }
        }
    }
}
