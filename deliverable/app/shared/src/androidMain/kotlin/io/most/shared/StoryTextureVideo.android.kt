package io.most.shared

import android.graphics.Matrix
import android.graphics.SurfaceTexture
import android.media.MediaPlayer
import android.net.Uri
import android.view.Surface
import android.view.TextureView
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Modifier
import androidx.compose.ui.viewinterop.AndroidView
import java.io.File
import java.io.FileInputStream

/**
 * The story viewer's video (graph.md "Stories and statuses"). A TextureView is part of the normal
 * view tree, so it gets its surface in the viewer's dialog window as soon as it is laid out; the
 * player starts only once both the surface and the media are ready, and plays while [playing].
 * A first rendered frame or an advancing position counts as shown.
 */
@Composable
internal fun StoryTextureVideo(
    path: String, modifier: Modifier, playing: Boolean, photoPlayback: PhotoVideoPlayback?,
    onPlayback: ((Boolean) -> Unit)?, onPresented: (() -> Unit)?, onPlayerError: ((Int, Int) -> Unit)?,
    onProgress: ((Long, Long) -> Unit)? = null, onEnded: (() -> Unit)? = null,
) {
    val progressed by rememberUpdatedState(onProgress)
    val ended by rememberUpdatedState(onEnded)
    val playback by rememberUpdatedState(onPlayback)
    val presented by rememberUpdatedState(onPresented)
    val playerError by rememberUpdatedState(onPlayerError)
    val playWhenReady by rememberUpdatedState(playing)
    val holder = remember(path) { StoryTextureHolder() }
    AndroidView(
        modifier = modifier,
        factory = { ctx ->
            TextureView(ctx).apply {
                holder.view = this
                holder.lease = photoPlayback?.acquire { holder.release() }
                holder.onShown = {
                    playback?.invoke(true)
                    if (playWhenReady) presented?.invoke()
                }
                holder.onError = { what, extra ->
                    playerError?.invoke(what, extra)
                    playback?.invoke(false)
                }
                holder.wantsPlay = { playWhenReady }
                holder.loop = onEnded == null
                holder.onTick = { position, duration -> progressed?.invoke(position, duration) }
                holder.onEnded = { ended?.invoke() }
                surfaceTextureListener = object : TextureView.SurfaceTextureListener {
                    override fun onSurfaceTextureAvailable(texture: SurfaceTexture, width: Int, height: Int) {
                        holder.open(ctx, path, Surface(texture))
                    }
                    override fun onSurfaceTextureSizeChanged(texture: SurfaceTexture, width: Int, height: Int) = holder.fit()
                    override fun onSurfaceTextureDestroyed(texture: SurfaceTexture): Boolean {
                        holder.release()
                        return true
                    }
                    override fun onSurfaceTextureUpdated(texture: SurfaceTexture) = holder.frame()
                }
            }
        },
        update = { holder.setPlaying(playing) },
        onRelease = {
            holder.release()
            holder.lease?.close()
        },
    )
}

private class StoryTextureHolder {
    var view: TextureView? = null
    var lease: PhotoVideoPlayback.Lease? = null
    var onShown: () -> Unit = {}
    var onError: (Int, Int) -> Unit = { _, _ -> }
    var wantsPlay: () -> Boolean = { true }
    var loop = true
    var onTick: (Long, Long) -> Unit = { _, _ -> }
    var onEnded: () -> Unit = {}
    private var player: MediaPlayer? = null
    private var surface: Surface? = null
    private var prepared = false
    private var shown = false
    private var videoW = 0
    private var videoH = 0
    private val owned get() = lease?.active != false

    // Reports the playback position for the story bar while this player owns playback.
    private val ticker = object : Runnable {
        override fun run() {
            val p = player ?: return
            if (!owned || !prepared) return
            runCatching { onTick(p.currentPosition.toLong(), p.duration.toLong()) }
            view?.postDelayed(this, 100)
        }
    }

    private val progress = object : Runnable {
        override fun run() {
            val p = player ?: return
            if (shown || !owned) return
            if (prepared && p.isPlaying && p.currentPosition > 0) markShown() else view?.postDelayed(this, 250)
        }
    }

    fun open(ctx: android.content.Context, path: String, target: Surface) {
        if (!owned) return
        release()
        surface = target
        val p = MediaPlayer()
        player = p
        try {
            if (isContentUri(path)) p.setDataSource(ctx, Uri.parse(path))
            else FileInputStream(File(path)).use { p.setDataSource(it.fd) }
            p.setSurface(target)
            p.isLooping = loop
            p.setOnCompletionListener {
                if (owned && !loop) {
                    onTick(it.duration.toLong(), it.duration.toLong())
                    onEnded()
                }
            }
            p.setOnVideoSizeChangedListener { _, w, h -> videoW = w; videoH = h; fit() }
            p.setOnInfoListener { _, what, _ ->
                if (what == MediaPlayer.MEDIA_INFO_VIDEO_RENDERING_START) markShown()
                false
            }
            p.setOnErrorListener { _, what, extra ->
                if (owned) onError(what, extra)
                true
            }
            p.setOnPreparedListener {
                prepared = true
                if (owned && wantsPlay()) it.start()
                view?.postDelayed(progress, 250)
                view?.post(ticker)
            }
            p.prepareAsync()
        } catch (e: Exception) {
            if (owned) onError(MediaPlayer.MEDIA_ERROR_UNKNOWN, 0)
        }
    }

    fun setPlaying(playing: Boolean) {
        val p = player ?: return
        if (!prepared || !owned) return
        if (playing && !p.isPlaying) p.start() else if (!playing && p.isPlaying) p.pause()
    }

    fun frame() {
        // A frame reached the texture; some devices skip the rendering-start event.
        if (prepared && player?.isPlaying == true) markShown()
    }

    private fun markShown() {
        if (shown || !owned) return
        shown = true
        onShown()
    }

    /** Fits the video inside the view, centred, keeping its aspect ratio. */
    fun fit() {
        val v = view ?: return
        if (videoW <= 0 || videoH <= 0 || v.width <= 0 || v.height <= 0) return
        val (sx, sy) = storyVideoFitScale(v.width, v.height, videoW, videoH)
        v.setTransform(Matrix().apply { setScale(sx, sy, v.width / 2f, v.height / 2f) })
    }

    fun release() {
        view?.removeCallbacks(progress)
        view?.removeCallbacks(ticker)
        player?.runCatching { reset(); release() }
        player = null
        prepared = false
        surface?.release()
        surface = null
    }
}
