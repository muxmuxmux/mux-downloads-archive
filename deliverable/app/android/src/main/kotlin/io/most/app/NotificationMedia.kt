package io.most.app

import android.content.Context
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.media.MediaMetadataRetriever
import android.net.Uri
import android.util.Log
import androidx.core.content.FileProvider
import io.most.shared.Item
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import java.io.File
import java.security.MessageDigest

/**
 * Pictures in message notifications (apps.md "Android notifications"): a photo, sticker or GIF shows
 * inline, a video its first frame. The picture is a downscaled copy of the stored blob in the cache,
 * shared read-only with System UI through the app's FileProvider.
 */
object NotificationMedia {
    data class Picture(val uri: Uri, val mime: String)

    private const val MAX_PX = 1024
    private const val DIR = "notif"
    private const val KEEP_MS = 2L * 24 * 60 * 60 * 1000
    private const val SYSTEM_UI = "com.android.systemui"

    @Volatile
    private var pruned = false

    /** The inline picture for an incoming item, or null for text, voice notes and files. */
    fun pictureFor(context: Context, item: Item): Picture? {
        val payload = item.payload as? JsonObject ?: return null
        val msgtype = payload.str("msgtype")
        val sticker = item.eventType == "m.sticker"
        val image = sticker || msgtype == "m.image"
        val video = msgtype == "m.video"
        if (!image && !video) return null
        val mxc = payload.str("url").ifBlank { (payload["file"] as? JsonObject)?.str("url").orEmpty() }
        if (mxc.isBlank()) return null
        return runCatching { render(context, mxc, video, sticker) }
            .onFailure { Log.w("most", "Notification picture failed: ${it.javaClass.simpleName}") }
            .getOrNull()
    }

    private fun render(context: Context, mxc: String, video: Boolean, keepAlpha: Boolean): Picture? {
        val dir = File(context.cacheDir, DIR).apply { mkdirs() }
        prune(dir)
        val ext = if (keepAlpha) "png" else "jpg"
        val out = File(dir, sha(mxc) + "." + ext)
        if (!out.exists()) {
            AndroidCore.ensureStarted(context)
            val res = AndroidCore.callBlocking("media.path", buildJsonObject { put("uri", mxc) }) as? JsonObject
            val path = res?.str("path")?.takeIf { it.isNotBlank() } ?: return null
            val bitmap = (if (video) videoFrame(path) else decodeScaled(path)) ?: return null
            val scaled = fit(bitmap)
            val tmp = File(dir, out.name + ".tmp")
            tmp.outputStream().use {
                scaled.compress(if (keepAlpha) Bitmap.CompressFormat.PNG else Bitmap.CompressFormat.JPEG, 85, it)
            }
            if (!tmp.renameTo(out)) return null
        }
        val uri = FileProvider.getUriForFile(context, context.packageName + ".files", out)
        context.grantUriPermission(SYSTEM_UI, uri, Intent.FLAG_GRANT_READ_URI_PERMISSION)
        return Picture(uri, if (keepAlpha) "image/png" else "image/jpeg")
    }

    /** Decodes the first frame (GIFs and animated WebP included) at about [MAX_PX]. */
    private fun decodeScaled(path: String): Bitmap? {
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeFile(path, bounds)
        if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
        var sample = 1
        while (maxOf(bounds.outWidth, bounds.outHeight) / (sample * 2) >= MAX_PX) sample *= 2
        return BitmapFactory.decodeFile(path, BitmapFactory.Options().apply { inSampleSize = sample })
    }

    private fun videoFrame(path: String): Bitmap? {
        val r = MediaMetadataRetriever()
        return try {
            r.setDataSource(path)
            r.getScaledFrameAtTime(0, MediaMetadataRetriever.OPTION_CLOSEST_SYNC, MAX_PX, MAX_PX)
        } finally {
            r.release()
        }
    }

    private fun fit(b: Bitmap): Bitmap {
        val long = maxOf(b.width, b.height)
        if (long <= MAX_PX) return b
        val f = MAX_PX.toFloat() / long
        return Bitmap.createScaledBitmap(b, (b.width * f).toInt().coerceAtLeast(1), (b.height * f).toInt().coerceAtLeast(1), true)
    }

    /** Pictures older than two days are deleted, once per process. */
    private fun prune(dir: File) {
        if (pruned) return
        pruned = true
        val cutoff = System.currentTimeMillis() - KEEP_MS
        dir.listFiles()?.filter { it.lastModified() < cutoff }?.forEach { it.delete() }
    }

    private fun sha(s: String) = MessageDigest.getInstance("SHA-256").digest(s.toByteArray()).joinToString("") { "%02x".format(it) }.take(32)

    private fun JsonObject.str(key: String) = (this[key] as? JsonPrimitive)?.content.orEmpty()
}
