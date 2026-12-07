package io.most.shared

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTransformGestures
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.launch
import kotlin.math.PI
import kotlin.math.atan
import kotlin.math.floor
import kotlin.math.ln
import kotlin.math.roundToInt
import kotlin.math.tan

// A small map over OpenStreetMap raster tiles (chat-networks.md "Maps"): the location picker and
// location previews. Tiles load only for what is on screen and are cached by DeviceServices.

const val MinZoom = 3
const val MaxZoom = 19

/** A point in Web Mercator "world" units, where the whole world is 1 by 1. */
private fun worldX(lng: Double) = (lng + 180.0) / 360.0
private fun worldY(lat: Double): Double {
    val r = lat.coerceIn(-85.05, 85.05) * PI / 180.0
    return (1.0 - ln(tan(r) + 1.0 / kotlin.math.cos(r)) / PI) / 2.0
}
private fun lngOf(x: Double) = x * 360.0 - 180.0
private fun latOf(y: Double) = atan(kotlin.math.sinh(PI * (1 - 2 * y))) * 180.0 / PI

/** The map's centre and zoom. */
data class MapCamera(val lat: Double, val lng: Double, val zoom: Int)

/**
 * Draws the map around [camera]. When [onMove] is set, the user pans with a drag and zooms with a
 * pinch; the pin stays in the centre either way.
 */
@Composable
fun MapView(camera: MapCamera, services: DeviceServices, modifier: Modifier = Modifier, onMove: ((MapCamera) -> Unit)? = null) {
    val tiles = remember { mutableStateMapOf<String, ImageBitmap?>() }
    val tileDp = 256.dp
    val tilePx = with(LocalDensity.current) { tileDp.toPx() }
    BoxWithConstraints(modifier.background(MaterialTheme.colorScheme.surfaceVariant)) {
        val w = with(LocalDensity.current) { maxWidth.toPx() }
        val h = with(LocalDensity.current) { maxHeight.toPx() }
        val z = camera.zoom.coerceIn(MinZoom, MaxZoom)
        val n = 1 shl z
        val cx = worldX(camera.lng) * n * tilePx
        val cy = worldY(camera.lat) * n * tilePx
        val left = cx - w / 2
        val top = cy - h / 2
        val needed = buildList {
            for (tx in floor(left / tilePx).toInt()..floor((left + w) / tilePx).toInt()) {
                for (ty in floor(top / tilePx).toInt()..floor((top + h) / tilePx).toInt()) {
                    if (ty in 0 until n) add(Triple(z, tx.mod(n), ty) to (tx to ty))
                }
            }
        }
        LaunchedEffect(needed.map { it.first }) {
            for ((t, _) in needed) {
                val key = "${t.first}/${t.second}/${t.third}"
                if (tiles.containsKey(key)) continue
                tiles[key] = null
                launch { tiles[key] = services.mapTile(t.first, t.second, t.third) }
            }
        }
        val latest = rememberUpdatedState(camera)
        val gesture = if (onMove == null) Modifier else Modifier.pointerInput(Unit) {
            var scale = 1f
            detectTransformGestures { _, pan, zoomBy, _ ->
                // Each step starts from the camera as it is now (a search may have moved it).
                val cam = latest.value
                val world = (1 shl cam.zoom) * tilePx.toDouble()
                val x = worldX(cam.lng) * world - pan.x
                val y = worldY(cam.lat) * world - pan.y
                scale *= zoomBy
                var zoom = cam.zoom
                if (scale > 1.6f && zoom < MaxZoom) { zoom++; scale = 1f }
                if (scale < 0.6f && zoom > MinZoom) { zoom--; scale = 1f }
                onMove(MapCamera(latOf((y / world).coerceIn(0.0, 1.0)), lngOf(((x / world) % 1.0 + 1.0) % 1.0), zoom))
            }
        }
        val pin = MaterialTheme.colorScheme.error
        Canvas(Modifier.fillMaxSize().then(gesture)) {
            for ((t, pos) in needed) {
                val img = tiles["${t.first}/${t.second}/${t.third}"] ?: continue
                val dx = (pos.first * tilePx - left).roundToInt()
                val dy = (pos.second * tilePx - top).roundToInt()
                drawImage(img, srcOffset = IntOffset.Zero, srcSize = IntSize(img.width, img.height),
                    dstOffset = IntOffset(dx, dy), dstSize = IntSize(tilePx.roundToInt() + 1, tilePx.roundToInt() + 1))
            }
            // The pin: its point on the centre.
            val c = Offset(size.width / 2, size.height / 2)
            val r = 9.dp.toPx()
            drawLine(pin, c, c.copy(y = c.y - 2.2f * r), strokeWidth = 3.dp.toPx(), cap = StrokeCap.Round)
            drawCircle(pin, r, c.copy(y = c.y - 2.4f * r))
            drawCircle(Color.White, r * 0.38f, c.copy(y = c.y - 2.4f * r))
        }
        // Required by the tile usage policy.
        Text("© OpenStreetMap contributors", fontSize = 9.sp, color = Color.Black,
            modifier = Modifier.align(Alignment.BottomEnd).background(Color.White.copy(alpha = 0.7f)).padding(horizontal = 3.dp))
    }
}

/** Reads latitude and longitude from a geo: URI ("geo:48.1,17.1;u=35"), or null. */
fun parseGeoUri(uri: String): Pair<Double, Double>? {
    val m = Regex("^geo:(-?\\d+(?:\\.\\d+)?),(-?\\d+(?:\\.\\d+)?)").find(uri.trim()) ?: return null
    val lat = m.groupValues[1].toDoubleOrNull() ?: return null
    val lng = m.groupValues[2].toDoubleOrNull() ?: return null
    return if (lat in -90.0..90.0 && lng in -180.0..180.0) lat to lng else null
}

/** The map link that opens a point in the phone's maps app. */
fun geoLink(lat: Double, lng: Double, label: String): String {
    val q = label.replace(Regex("[()]"), " ").trim()
    return "geo:$lat,$lng?q=$lat,$lng" + if (q.isNotEmpty()) "(${q.replace(" ", "+")})" else ""
}
