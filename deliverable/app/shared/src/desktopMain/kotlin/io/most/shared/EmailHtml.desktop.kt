package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.Orientation
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.rememberScrollableState
import androidx.compose.foundation.gestures.scrollable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.boundsInWindow
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.IntSize
import java.awt.Rectangle
import java.awt.Window
import javax.swing.RootPaneContainer
import java.nio.file.Path
import kotlin.math.roundToInt
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext

val LocalMacEmailWindow = staticCompositionLocalOf<Window?> { null }

internal object MacEmailNative {
    val available by lazy {
        val launcher = System.getProperty("jpackage.app-path")
        launcher != null && runCatching {
            System.load(Path.of(launcher).resolveSibling("libmux-email-webkit.dylib").toString())
        }.isSuccess
    }

    val jawt: String = Path.of(System.getProperty("java.home"), "lib", "libjawt.dylib").toString()

    external fun create(html: String, allowRemote: Boolean, inlinePreview: Boolean): Long
    external fun attach(handle: Long, window: Window, jawt: String): Boolean
    external fun place(handle: Long, x: Int, y: Int, width: Int, height: Int, visible: Boolean): Boolean
    external fun takeActivatedLink(handle: Long, context: Boolean): String?
    external fun close(handle: Long)
    external fun capture(handle: Long, width: Int, height: Int, scroll: Int, pixels: Int): Boolean
    external fun takeImage(handle: Long, dimensions: IntArray): ByteArray?
    external fun lookupLink(handle: Long, x: Int, y: Int)
    external fun takeLink(handle: Long): String?
}

private data class EmailPlacement(val origin: Offset, val size: IntSize, val visibleBounds: Rect) {
    val fullyVisible: Boolean
        get() = visibleBounds.width >= size.width - 1 && visibleBounds.height >= size.height - 1

    fun overlapsPopup(owner: Window, density: Float): Boolean {
        val content = (owner as? RootPaneContainer)?.contentPane ?: return false
        if (!content.isShowing) return false
        val popups = owner.ownedWindows.filter { it.isShowing }
        if (popups.isEmpty()) return false
        val location = content.locationOnScreen
        val email = Rectangle(
            location.x + (origin.x / density).roundToInt(), location.y + (origin.y / density).roundToInt(),
            (size.width / density).roundToInt(), (size.height / density).roundToInt(),
        )
        return popups.any { it.bounds.intersects(email) }
    }
}

private fun isEmailLink(address: String) =
    address.substringBefore(':').lowercase() in setOf("http", "https", "mailto", "tel")

private data class EmailClick(val location: Offset, val longPress: Boolean)

@Composable
actual fun EmailWebView(
    document: String, allowRemote: Boolean, inline: Boolean, heightPx: Int, onHeight: (Int) -> Unit,
    onLink: (String) -> Unit, modifier: Modifier, zoom: Float, onZoom: (Float) -> Unit,
    onPinch: () -> Unit, onLinkLongPress: (String) -> Unit, onBodyLongPress: () -> Unit,
) {
    var placement by remember { mutableStateOf<EmailPlacement?>(null) }
    val size = placement?.size ?: IntSize.Zero
    val owner = LocalMacEmailWindow.current
    val covered = LocalEmailWebViewCovered.current
    val overlayCoversEmail by rememberUpdatedState(covered)
    var live by remember(document, allowRemote, zoom, size, owner) { mutableStateOf(false) }
    var contentHeight by remember(document) { mutableIntStateOf(0) }
    var scroll by remember(document) { mutableFloatStateOf(0f) }
    var image by remember(document, allowRemote, zoom, size) { mutableStateOf<ImageBitmap?>(null) }
    var click by remember(document, allowRemote, zoom, size) { mutableStateOf<EmailClick?>(null) }
    val density = LocalDensity.current.density
    val reportHeight by rememberUpdatedState(onHeight)
    val reportZoom by rememberUpdatedState(onZoom)
    val tapLink by rememberUpdatedState(onLink)
    val holdLink by rememberUpdatedState(onLinkLongPress)
    val holdBody by rememberUpdatedState(onBodyLongPress)
    val scrollState = rememberScrollableState { delta ->
        val next = (scroll - delta).coerceIn(0f, (contentHeight - size.height).coerceAtLeast(0).toFloat())
        val consumed = scroll - next
        scroll = next
        consumed
    }

    LaunchedEffect(document, allowRemote, zoom, size, density, inline, owner) {
        if (!MacEmailNative.available || size.width < 1 || size.height < 1) return@LaunchedEffect
        val width = (size.width / density).roundToInt().coerceAtLeast(1)
        val height = (size.height / density).roundToInt().coerceAtLeast(1)
        val handle = MacEmailNative.create(withZoom(document, zoom), allowRemote, inline)
        if (handle == 0L) return@LaunchedEffect
        try {
            val dimensions = IntArray(3)
            var capturedAt: Int? = null
            var shownAt: Int? = null
            var waitingForLink: EmailClick? = null
            var attached = false
            var lastPlacement: EmailPlacement? = null
            var lastScroll = 0
            var captureRequested = false
            var captureNativeScroll = false
            while (true) {
                val geometry = placement
                if (!attached && owner?.isDisplayable == true) {
                    attached = MacEmailNative.attach(handle, owner, MacEmailNative.jawt)
                }
                val wantsLive = attached && !overlayCoversEmail && image != null && geometry?.fullyVisible == true &&
                    owner != null && !geometry.overlapsPopup(owner, density)
                if (live && !wantsLive) {
                    MacEmailNative.place(handle, 0, 0, 0, 0, false)
                    live = false
                    lastPlacement = null
                    captureRequested = true
                }
                if (wantsLive && (!live || geometry != lastPlacement)) {
                    val position = checkNotNull(geometry).origin
                    live = MacEmailNative.place(handle, (position.x / density).roundToInt(),
                        (position.y / density).roundToInt(), width, height, true)
                    if (live) {
                        lastPlacement = geometry
                        click = null
                    }
                }
                MacEmailNative.takeActivatedLink(handle, false)?.takeIf(::isEmailLink)?.let(tapLink)
                MacEmailNative.takeActivatedLink(handle, true)?.let { address ->
                    if (isEmailLink(address)) holdLink(address)
                    else if (inline) holdBody()
                }
                val target = if (inline) 0 else (scroll / density).roundToInt()
                if (!live && target != lastScroll) {
                    lastScroll = target
                    captureRequested = false
                }
                val bytes = MacEmailNative.takeImage(handle, dimensions)
                if (bytes != null) {
                    if (captureNativeScroll) {
                        lastScroll = dimensions[2]
                        capturedAt = lastScroll
                        scroll = lastScroll * density
                        captureNativeScroll = false
                    }
                    contentHeight = (dimensions[1] * density).roundToInt()
                    reportHeight(contentHeight)
                    val fitted = (zoom * width / dimensions[0].coerceAtLeast(width)).coerceAtLeast(0.1f)
                    if (inline && zoom - fitted > 0.005f) {
                        reportZoom(fitted)
                        break
                    }
                    image = withContext(Dispatchers.Default) { decodeImage(bytes) }
                    shownAt = capturedAt
                }
                val pending = click
                if (pending != null && waitingForLink == null && shownAt == capturedAt && shownAt != null) {
                    click = null
                    waitingForLink = pending
                    MacEmailNative.lookupLink(handle, (pending.location.x / density).toInt(),
                        (pending.location.y / density).toInt())
                }
                val address = if (waitingForLink != null) MacEmailNative.takeLink(handle) else null
                if (address != null) {
                    val longPress = waitingForLink?.longPress == true
                    waitingForLink = null
                    val trustedScheme = isEmailLink(address)
                    if (trustedScheme && longPress) holdLink(address)
                    else if (trustedScheme) tapLink(address)
                    else if (longPress && inline) holdBody()
                }
                if (!live && waitingForLink == null && (target != capturedAt || captureRequested) &&
                    MacEmailNative.capture(handle, width, height, if (captureRequested) -1 else target, size.width)) {
                    capturedAt = target
                    captureNativeScroll = captureRequested
                    captureRequested = false
                }
                delay(if (live) 16 else if (target == shownAt && waitingForLink == null) 50 else 20)
            }
        } finally {
            MacEmailNative.close(handle)
        }
    }

    Box(modifier.onGloballyPositioned {
        val origin = it.positionInWindow()
        if (origin.x.isFinite() && origin.y.isFinite()) {
            placement = EmailPlacement(origin, it.size, it.boundsInWindow())
        }
    }.background(Color.White)
        .scrollable(scrollState, Orientation.Vertical, enabled = !inline && !live)
        .pointerInput(document, allowRemote, zoom, size) {
            detectTapGestures(
                onTap = { click = EmailClick(it, false) },
                onLongPress = { click = EmailClick(it, true) },
            )
        }) {
        image?.let { Image(it, contentDescription = null, Modifier.fillMaxSize(), contentScale = ContentScale.FillBounds) }
    }
}
