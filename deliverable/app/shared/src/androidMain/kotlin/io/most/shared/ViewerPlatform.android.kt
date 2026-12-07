package io.most.shared

import android.graphics.Bitmap
import android.graphics.ImageDecoder
import android.graphics.drawable.AnimatedImageDrawable
import android.graphics.pdf.PdfRenderer
import android.net.Uri
import android.os.ParcelFileDescriptor
import android.widget.ImageView
import android.widget.VideoView
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.DialogWindowProvider
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import java.io.File

@Composable
actual fun ViewerDialog(
    edgeToEdge: Boolean,
    hideSystemBars: Boolean,
    onDismiss: () -> Unit,
    content: @Composable () -> Unit,
) {
    Dialog(onDismissRequest = onDismiss, properties = DialogProperties(
        usePlatformDefaultWidth = false, decorFitsSystemWindows = !edgeToEdge,
    )) {
        if (edgeToEdge) {
            val view = LocalView.current
            val window = (view.parent as? DialogWindowProvider)?.window
            DisposableEffect(window) {
                val controller = window?.let { WindowCompat.getInsetsController(it, it.decorView) }
                val lightStatus = controller?.isAppearanceLightStatusBars
                val lightNav = controller?.isAppearanceLightNavigationBars
                controller?.isAppearanceLightStatusBars = false
                controller?.isAppearanceLightNavigationBars = false
                onDispose {
                    if (lightStatus != null) controller.isAppearanceLightStatusBars = lightStatus
                    if (lightNav != null) controller.isAppearanceLightNavigationBars = lightNav
                }
            }
            if (hideSystemBars) DisposableEffect(window) {
                val controller = window?.let { WindowCompat.getInsetsController(it, it.decorView) }
                val bars = WindowInsetsCompat.Type.systemBars()
                val behavior = controller?.systemBarsBehavior
                controller?.systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
                controller?.hide(bars)
                onDispose {
                    controller?.show(bars)
                    if (behavior != null) controller.systemBarsBehavior = behavior
                }
            }
        }
        content()
    }
}

@Composable
actual fun AnimatedMedia(path: String, isVideo: Boolean, modifier: Modifier) {
    if (isVideo) {
        AndroidView(modifier = modifier, factory = { ctx ->
            VideoView(ctx).apply {
                setVideoURI(Uri.fromFile(File(path)))
                setOnPreparedListener { mp -> mp.isLooping = true; mp.setVolume(0f, 0f); start() }
            }
        })
        return
    }
    AndroidView(modifier = modifier, factory = { ctx ->
        ImageView(ctx).apply {
            scaleType = ImageView.ScaleType.FIT_CENTER
            runCatching {
                val drawable = ImageDecoder.decodeDrawable(ImageDecoder.createSource(File(path)))
                setImageDrawable(drawable)
                (drawable as? AnimatedImageDrawable)?.start()
            }
        }
    })
}

@Composable
internal actual fun VideoPlayer(
    path: String, modifier: Modifier, onPlayback: ((Boolean) -> Unit)?, photoPlayback: PhotoVideoPlayback?,
    waitForFirstFrame: Boolean,
    onPresented: (() -> Unit)?,
    playing: Boolean,
    onPlayerError: ((Int, Int) -> Unit)?,
    onProgress: ((Long, Long) -> Unit)?,
    onEnded: (() -> Unit)?,
) {
    TrackVideoPlayback(playing) // a shake while a video plays does not open feedback
    if (waitForFirstFrame) {
        StoryTextureVideo(path, modifier, playing, photoPlayback, onPlayback, onPresented, onPlayerError, onProgress, onEnded)
        return
    }
    val playback by androidx.compose.runtime.rememberUpdatedState(onPlayback)
    val playerError by androidx.compose.runtime.rememberUpdatedState(onPlayerError)
    val presented by androidx.compose.runtime.rememberUpdatedState(onPresented)
    val playWhenReady by androidx.compose.runtime.rememberUpdatedState(playing)
    androidx.compose.runtime.key(path.takeIf { photoPlayback != null }, photoPlayback) {
        val lease = androidx.compose.runtime.remember { arrayOfNulls<PhotoVideoPlayback.Lease>(1) }
        val playbackRequest = androidx.compose.runtime.remember { booleanArrayOf(playing) }
        AndroidView(
            modifier = modifier,
            factory = { ctx ->
                VideoView(ctx).apply {
                    val controller = android.widget.MediaController(ctx).also { it.setAnchorView(this) }
                    val ownership = photoPlayback?.acquire {
                        setOnPreparedListener(null)
                        setOnErrorListener(null)
                        setOnInfoListener(null)
                        controller.hide()
                        setMediaController(null)
                        stopPlayback()
                    }
                    lease[0] = ownership
                    setMediaController(controller)
                    // Some devices never report the first rendered frame for a playing video, so an
                    // advancing position also counts as shown (graph.md "Stories and statuses").
                    var shown = false
                    fun markShown() {
                        if (shown || ownership?.active == false) return
                        shown = true
                        playback?.invoke(true)
                        if (playWhenReady) presented?.invoke()
                    }
                    val progress = object : Runnable {
                        override fun run() {
                            if (shown || ownership?.active == false || !isAttachedToWindow) return
                            if (isPlaying && currentPosition > 0) markShown() else postDelayed(this, 250)
                        }
                    }
                    setOnPreparedListener {
                        if (ownership?.active != false) {
                            if (!waitForFirstFrame) playback?.invoke(true)
                            if (playWhenReady) start()
                            if (waitForFirstFrame) postDelayed(progress, 250)
                        }
                    }
                    if (waitForFirstFrame) setOnInfoListener { _, info, _ ->
                        val rendered = info == android.media.MediaPlayer.MEDIA_INFO_VIDEO_RENDERING_START
                        if (rendered) markShown()
                        rendered
                    }
                    setOnErrorListener { _, what, extra ->
                        if (ownership?.active == false) true
                        else {
                            playerError?.invoke(what, extra)
                            val callback = playback
                            callback?.invoke(false)
                            callback != null
                        }
                    }
                    setVideoURI(if (isContentUri(path)) Uri.parse(path) else Uri.fromFile(File(path)))
                }
            },
            update = { view ->
                if (playing != playbackRequest[0]) {
                    playbackRequest[0] = playing
                    if (playing) view.start() else view.pause()
                }
            },
            onReset = null,
            onRelease = { lease[0]?.close() },
        )
    }
}

actual fun pdfPageCount(path: String): Int = runCatching {
    ParcelFileDescriptor.open(File(path), ParcelFileDescriptor.MODE_READ_ONLY).use { fd -> PdfRenderer(fd).use { it.pageCount } }
}.getOrDefault(0)

actual fun renderPdfPage(path: String, index: Int, width: Int): ImageBitmap? = runCatching {
    ParcelFileDescriptor.open(File(path), ParcelFileDescriptor.MODE_READ_ONLY).use { fd ->
        PdfRenderer(fd).use { renderer ->
            if (index !in 0 until renderer.pageCount) return@runCatching null
            renderer.openPage(index).use { page ->
                val w = width.coerceIn(64, 2400)
                val h = maxOf(1, (page.height.toLong() * w / maxOf(1, page.width)).toInt())
                val bmp = Bitmap.createBitmap(w, h, Bitmap.Config.ARGB_8888)
                bmp.eraseColor(android.graphics.Color.WHITE)
                page.render(bmp, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
                bmp.asImageBitmap()
            }
        }
    }
}.getOrNull()

actual fun fileSizeOf(path: String): Long = runCatching { File(path).length() }.getOrDefault(0)
