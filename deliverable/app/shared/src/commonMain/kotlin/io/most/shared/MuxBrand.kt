package io.most.shared

import androidx.compose.foundation.layout.size
import androidx.compose.material3.Icon
import androidx.compose.material3.LocalContentColor
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.addPathNodes
import androidx.compose.ui.unit.dp

internal const val MuxName = "mux"

// Path geometry from deliverable/brand/mux-mark.svg and mux-wordmark.svg.
internal val muxMarkPath = addPathNodes(
    "M56 239h59c13 0 23-10 24-24C147 94 246 0 370 0c73 0 136 30 178 84C592 30 654 0 727 " +
    "0c125 0 227 102 227 228v237c0 35-29 64-64 64s-65-29-65-64V235c0-61-45-111-103-111s-105 " +
    "50-105 111v222c0 40-32 72-72 72s-71-32-71-72V235c0-61-47-111-105-111s-104 50-104 " +
    "111v230c0 35-29 64-64 64s-63-29-63-64v-90c0-13-10-23-23-23H56C25 352 0 327 0 296s25-57 " +
    "56-57Z",
)

internal val MuxTeal = Color(0xFF17645A)

internal val MuxNetworkMark = glyph("mux mark") {
    // Balance the filled area's centroid within the square, including the left tail.
    val scale = 24f / 954f
    addGroup(scaleX = scale, scaleY = scale,
        translationX = -42.81f * scale, translationY = 235.14f * scale)
    addPath(muxMarkPath, fill = Fill)
    clearGroup()
}

internal val MuxLogo = ImageVector.Builder(
    name = "mux mark", defaultWidth = 24.dp, defaultHeight = 24.dp,
    viewportWidth = 1024f, viewportHeight = 1024f,
).addPath(
    addPathNodes("M228 0H796Q1024 0 1024 228V796Q1024 1024 796 1024H228Q0 1024 0 796V228Q0 0 228 0Z"),
    fill = SolidColor(MuxTeal),
).addGroup(scaleX = 0.67011564f, scaleY = 0.67011564f, translationX = 145.78180f, translationY = 334.75441f)
    .addPath(muxMarkPath, fill = SolidColor(Color.White))
    .clearGroup()
    .build()

private val MuxWordmark = ImageVector.Builder(
    name = MuxName, defaultWidth = 76.dp, defaultHeight = 20.dp,
    viewportWidth = 2024f, viewportHeight = 529f,
).addPath(muxMarkPath, fill = Fill)
    .addPath(addPathNodes("M1070 67v219a176 176 0 0 0 352 0V67m175 0 360 395m0-395-360 395"), stroke = Fill,
        strokeLineWidth = 134f, strokeLineCap = StrokeCap.Round)
    .build()

/** The Inbox top bar's brand label. */
@Composable
fun Wordmark() {
    Icon(MuxWordmark, contentDescription = MuxName, tint = LocalContentColor.current,
        modifier = Modifier.size(76.dp, 20.dp))
}
