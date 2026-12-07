package io.most.shared

import android.annotation.SuppressLint
import android.content.Context
import android.graphics.Color
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.view.MotionEvent
import android.view.View
import android.view.ViewGroup
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Box
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.viewinterop.AndroidView
import java.io.ByteArrayInputStream
import kotlin.math.ceil

/** What a pooled WebView currently shows and whom it reports to. */
private class EmailViewState {
    var document: String? = null
    @Volatile var allowRemote = false
    var zoom = 1f
    var fitPasses = 0
    var scale = 1f
    var inline = true
    var onHeight: (Int) -> Unit = {}
    var onLink: (String) -> Unit = {}
    var onLinkLongPress: (String) -> Unit = {}
    var onZoom: (Float) -> Unit = {}
}

/** A WebView that tells how wide its content is, to fit it to the view (email.md, Fit to width). */
private class FitWebView(context: Context) : WebView(context) {
    val email = EmailViewState()
    private var loadId = 0L
    private var page: String? = null
    var visiblePage: String? = null
        private set
    private var waitingForFrame = false
    private var reportedHeight = 0

    private val readSize = Runnable {
        if (visiblePage != null && email.inline) fitAndMeasure()
    }

    fun showEmail(document: String, allowRemote: Boolean, zoom: Float) {
        stopLoading()
        email.document = document
        email.allowRemote = allowRemote
        email.zoom = zoom
        email.fitPasses = 0
        settings.blockNetworkLoads = !allowRemote
        alpha = 0f
        loadEmail()
    }

    private fun loadEmail() {
        val document = email.document ?: return
        visiblePage = null
        waitingForFrame = false
        reportedHeight = 0
        removeCallbacks(readSize)
        // A local URL distinguishes callbacks even when a recycled view has another load in flight.
        val url = "about:blank#most-email-${++loadId}"
        page = url
        val html = if (email.inline) withZoom(document, email.zoom) else document
        loadDataWithBaseURL(url, html, "text/html", "utf-8", null)
    }

    fun forgetEmail() {
        page = null
        visiblePage = null
        removeCallbacks(readSize)
        email.document = null
        email.allowRemote = false
        settings.blockNetworkLoads = true
        alpha = 0f
        stopLoading()
    }

    fun pageCommitted(url: String) {
        if (url != page) return
        visiblePage = url
        alpha = 1f
        if (!email.inline) return
        readAfterFrame()
        // Embedded or approved remote images can change the layout after the first frame.
        postDelayed(readSize, 300)
        postDelayed(readSize, 1200)
    }

    fun pageFinished(url: String?) {
        if (url != null && url == visiblePage && email.inline) readAfterFrame()
    }

    private fun readAfterFrame() {
        if (waitingForFrame) return
        waitingForFrame = true
        postVisualStateCallback(loadId, object : VisualStateCallback() {
            override fun onComplete(requestId: Long) {
                if (requestId != loadId || visiblePage == null) return
                waitingForFrame = false
                readSize.run()
            }
        })
    }

    private fun fitAndMeasure() {
        val contentWidth = computeHorizontalScrollRange()
        if (width > 0 && contentWidth > width + 1 && email.fitPasses < 2) {
            email.fitPasses++
            email.zoom = (email.zoom * width / contentWidth).coerceIn(0.2f, 1f)
            email.onZoom(email.zoom)
            loadEmail()
            return
        }
        val measuredHeight = ceil(contentHeight * email.scale).toInt()
        if (measuredHeight > 0 && measuredHeight != reportedHeight) {
            reportedHeight = measuredHeight
            email.onHeight(measuredHeight)
        }
    }

    // Inline views never scroll: the page is fitted, and the timeline owns all drags.
    var noScroll = true

    override fun scrollTo(x: Int, y: Int) {
        if (noScroll) super.scrollTo(0, 0) else super.scrollTo(x, y)
    }

    override fun overScrollBy(
        deltaX: Int, deltaY: Int, scrollX: Int, scrollY: Int, scrollRangeX: Int, scrollRangeY: Int,
        maxOverScrollX: Int, maxOverScrollY: Int, isTouchEvent: Boolean,
    ): Boolean = if (noScroll) false else
        super.overScrollBy(deltaX, deltaY, scrollX, scrollY, scrollRangeX, scrollRangeY, maxOverScrollX, maxOverScrollY, isTouchEvent)
}

/**
 * The email in a sandboxed WebView (email.md, Rendering): JavaScript, file and content access and
 * storage are off; network loads are blocked unless remote images were allowed; links are never
 * followed inside. Inline views lay out at their own width, are scaled by CSS zoom when the content is
 * wider, report their height, take no touch of their own (a Compose layer above forwards taps and turns
 * a pinch into [onPinch], so drags always scroll the list), and are reused by the list (onReset).
 */
@SuppressLint("SetJavaScriptEnabled")
@Composable
actual fun EmailWebView(
    document: String,
    allowRemote: Boolean,
    inline: Boolean,
    heightPx: Int,
    onHeight: (Int) -> Unit,
    onLink: (String) -> Unit,
    modifier: Modifier,
    zoom: Float,
    onZoom: (Float) -> Unit,
    onPinch: () -> Unit,
    onLinkLongPress: (String) -> Unit,
    onBodyLongPress: () -> Unit,
) {
    val heightCb = rememberUpdatedState(onHeight)
    val linkCb = rememberUpdatedState(onLink)
    val longLinkCb = rememberUpdatedState(onLinkLongPress)
    val zoomCb = rememberUpdatedState(onZoom)
    val pinchCb = rememberUpdatedState(onPinch)
    val bodyLongCb = rememberUpdatedState(onBodyLongPress)
    var view by remember { mutableStateOf<FitWebView?>(null) }
    Box(modifier) {
        AndroidView(
            modifier = Modifier.matchParentSize(),
            factory = { ctx ->
                FitWebView(ctx).apply {
                    val state = email
                    state.inline = inline
                    noScroll = inline
                    setBackgroundColor(Color.WHITE)
                    layoutParams = ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT)
                    isVerticalScrollBarEnabled = !inline
                    isHorizontalScrollBarEnabled = !inline
                    overScrollMode = View.OVER_SCROLL_NEVER
                    if (inline) {
                        isFocusable = false
                        isFocusableInTouchMode = false
                    }
                    settings.apply {
                        javaScriptEnabled = false
                        javaScriptCanOpenWindowsAutomatically = false
                        allowFileAccess = false
                        allowContentAccess = false
                        domStorageEnabled = false
                        blockNetworkLoads = true
                        setGeolocationEnabled(false)
                        textZoom = 100
                        if (inline) {
                            // Lay out at the view's own width; CSS zoom fits wider content.
                            useWideViewPort = false
                            loadWithOverviewMode = false
                            setSupportZoom(false)
                            builtInZoomControls = false
                        } else {
                            useWideViewPort = true
                            loadWithOverviewMode = true
                            setSupportZoom(true)
                            builtInZoomControls = true
                            displayZoomControls = false
                        }
                    }
                    state.scale = resources.displayMetrics.density
                    // The full-screen view takes touches itself: a long-press on a link shows the link sheet.
                    if (!inline) setOnLongClickListener {
                        val current = visiblePage ?: return@setOnLongClickListener false
                        linkUnderTouch(this) { if (visiblePage == current) state.onLinkLongPress(it) }
                    }
                    webViewClient = object : WebViewClient() {
                        override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                            if (visiblePage != null) state.onLink(request.url.toString())
                            return true
                        }

                        override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? {
                            // Defence in depth behind the CSP and blockNetworkLoads.
                            val scheme = request.url.scheme?.lowercase()
                            val tracker = request.url.host?.lowercase()?.let { h -> EmailSanitizer.trackerHosts.any { h == it || h.endsWith(".$it") } } == true
                            return if ((scheme == "http" || scheme == "https") && (!state.allowRemote || tracker)) {
                                WebResourceResponse("text/plain", "utf-8", ByteArrayInputStream(ByteArray(0)))
                            } else {
                                null
                            }
                        }

                        override fun onPageCommitVisible(view: WebView, url: String) = pageCommitted(url)

                        override fun onPageFinished(view: WebView, url: String?) = pageFinished(url)

                        override fun onScaleChanged(view: WebView, oldScale: Float, newScale: Float) {
                            // Remember the scale only: a measure here could run before the fit to width
                            // and report the page's unscaled height (email.md, Measuring).
                            state.scale = newScale
                        }
                    }
                }
            },
            onReset = { v -> v.forgetEmail() },
            onRelease = { v ->
                v.forgetEmail()
                v.destroy()
            },
            update = { v ->
                view = v
                val state = v.email
                state.onHeight = { heightCb.value(it) }
                state.onLink = { linkCb.value(it) }
                state.onLinkLongPress = { longLinkCb.value(it) }
                state.onZoom = { zoomCb.value(it) }
                if (state.document != document || state.allowRemote != allowRemote || (inline && state.zoom != zoom)) {
                    v.showEmail(document, allowRemote, zoom)
                }
            },
        )
        if (inline) {
            // The inline web view takes no gestures: one-finger drags fall through to the timeline,
            // a tap is handed to the page (links), and a pinch opens the full-screen viewer.
            Box(
                Modifier.matchParentSize()
                    .pointerInput(Unit) {
                        detectTapGestures(
                            onTap = { at -> view?.takeIf { it.visiblePage != null }?.let { tap(it, at.x, at.y) } },
                            onLongPress = { at ->
                                val v = view
                                if (v == null) bodyLongCb.value()
                                else longPress(v, at.x, at.y, { longLinkCb.value(it) }, { bodyLongCb.value() })
                            },
                        )
                    }
                    .pointerInput(Unit) {
                        awaitEachGesture {
                            awaitFirstDown(requireUnconsumed = false)
                            var scale = 1f
                            while (true) {
                                val event = awaitPointerEvent()
                                if (event.changes.count { it.pressed } >= 2) {
                                    scale *= event.calculateZoom()
                                    if (scale > 1.08f || scale < 0.92f) {
                                        event.changes.forEach { it.consume() }
                                        pinchCb.value()
                                        break
                                    }
                                }
                                if (event.changes.none { it.pressed }) break
                            }
                        }
                    },
            )
        }
    }
}

/** Hands a tap to the page, so links work while the view itself takes no touches. */
private fun tap(v: WebView, x: Float, y: Float) {
    val t = SystemClock.uptimeMillis()
    val down = MotionEvent.obtain(t, t, MotionEvent.ACTION_DOWN, x, y, 0)
    val up = MotionEvent.obtain(t, t + 40, MotionEvent.ACTION_UP, x, y, 0)
    v.dispatchTouchEvent(down)
    v.dispatchTouchEvent(up)
    down.recycle()
    up.recycle()
}

/**
 * A long-press on the inline view: a touch is put down where the finger is, so the page reports the
 * link under it, then cancelled, so nothing opens.
 */
private fun longPress(v: FitWebView, x: Float, y: Float, onLink: (String) -> Unit, onBody: () -> Unit) {
    val current = v.visiblePage ?: return onBody()
    val t = SystemClock.uptimeMillis()
    val down = MotionEvent.obtain(t, t, MotionEvent.ACTION_DOWN, x, y, 0)
    v.dispatchTouchEvent(down)
    down.recycle()
    v.postDelayed({
        if (v.visiblePage != current) return@postDelayed
        val hitLink = linkUnderTouch(v) { if (v.visiblePage == current) onLink(it) }
        val now = SystemClock.uptimeMillis()
        val cancel = MotionEvent.obtain(t, now, MotionEvent.ACTION_CANCEL, x, y, 0)
        v.dispatchTouchEvent(cancel)
        cancel.recycle()
        if (!hitLink) onBody()
    }, 120)
}

/** Reports the link under the last touch, if any; true when there was one. */
private fun linkUnderTouch(v: WebView, onLink: (String) -> Unit): Boolean {
    val hit = v.hitTestResult
    return when (hit.type) {
        WebView.HitTestResult.SRC_ANCHOR_TYPE -> {
            hit.extra?.takeIf { it.isNotBlank() }?.let(onLink)
            hit.extra != null
        }
        WebView.HitTestResult.SRC_IMAGE_ANCHOR_TYPE -> {
            // The extra is the image; the link's address comes from the focused node.
            val msg = Handler(Looper.getMainLooper()) { m ->
                m.data.getString("url")?.takeIf { it.isNotBlank() }?.let(onLink)
                true
            }.obtainMessage()
            v.requestFocusNodeHref(msg)
            true
        }
        else -> false
    }
}
