package io.most.shared

import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.Context
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Paint
import android.graphics.Typeface
import android.text.TextUtils
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.platform.LocalContext
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File

/** The picture's width in pixels; the QR takes all of it but the margins. */
private const val ShareWidth = 1024
private const val ShareMargin = 72

/** The cache folder of shared code pictures, served by the app's FileProvider (most_files.xml). */
private fun Context.qrShareDir() = File(cacheDir, "qr").apply { mkdirs() }

/** The QR on white with a margin, the title and caption under it, dark on white whatever the theme. */
internal fun renderQrShare(content: String, title: String, caption: String): Bitmap? {
    val m = encodeQr(content) ?: return null
    val side = ShareWidth - 2 * ShareMargin
    val titlePaint = Paint(Paint.ANTI_ALIAS_FLAG).apply { color = android.graphics.Color.BLACK; textSize = 56f; typeface = Typeface.DEFAULT_BOLD; textAlign = Paint.Align.CENTER }
    val captionPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply { color = 0xFF444444.toInt(); textSize = 40f; textAlign = Paint.Align.CENTER }
    val textTop = ShareMargin + side + 40
    val height = textTop + (if (title.isNotBlank()) 72 else 0) + (if (caption.isNotBlank()) 56 else 0) + ShareMargin
    val bmp = Bitmap.createBitmap(ShareWidth, height, Bitmap.Config.ARGB_8888)
    val c = Canvas(bmp)
    c.drawColor(android.graphics.Color.WHITE)
    val cell = side.toFloat() / m.size
    val dark = Paint().apply { color = android.graphics.Color.BLACK; isAntiAlias = false }
    for (y in 0 until m.size) for (x in 0 until m.size) {
        if (m[x, y]) c.drawRect(ShareMargin + x * cell, ShareMargin + y * cell, ShareMargin + (x + 1) * cell + 0.5f, ShareMargin + (y + 1) * cell + 0.5f, dark)
    }
    var baseline = textTop.toFloat()
    val maxText = (ShareWidth - 2 * ShareMargin).toFloat()
    if (title.isNotBlank()) {
        baseline += 56f
        c.drawText(TextUtils.ellipsize(title, android.text.TextPaint(titlePaint), maxText, TextUtils.TruncateAt.END).toString(), ShareWidth / 2f, baseline, titlePaint)
        baseline += 16f
    }
    if (caption.isNotBlank()) {
        baseline += 44f
        c.drawText(TextUtils.ellipsize(caption, android.text.TextPaint(captionPaint), maxText, TextUtils.TruncateAt.END).toString(), ShareWidth / 2f, baseline, captionPaint)
    }
    return bmp
}

/** "whatsapp" → mux-qr-whatsapp.png: one file per network, overwritten on each share. */
internal fun qrShareFileName(slot: String) = "mux-qr-" + slot.lowercase().map { if (it in 'a'..'z' || it in '0'..'9') it else '-' }.joinToString("").ifBlank { "code" } + ".png"

@Composable
actual fun rememberQrSharer(onError: (String) -> Unit): (QrSharePayload) -> Unit {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val reportError by rememberUpdatedState(onError)
    return remember(context) {
        { p: QrSharePayload ->
            scope.launch {
                val file = try {
                    withContext(Dispatchers.IO) {
                        val dir = context.qrShareDir()
                        val name = qrShareFileName(p.slot)
                        // Pictures of other networks from earlier shares go after a day.
                        dir.listFiles()?.forEach { if (it.name != name && System.currentTimeMillis() - it.lastModified() > 86_400_000L) it.delete() }
                        val bmp = renderQrShare(p.content, p.title, p.caption) ?: return@withContext null
                        File(dir, name).also { f -> f.outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }; bmp.recycle() }
                    }
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    null
                }
                try {
                    val send = Intent(Intent.ACTION_SEND).putExtra(Intent.EXTRA_TEXT, p.text).putExtra(Intent.EXTRA_TITLE, p.title)
                    if (file != null) {
                        val uri = FileProvider.getUriForFile(context, "${context.packageName}.files", file)
                        send.setType("image/png").putExtra(Intent.EXTRA_STREAM, uri)
                            .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                        send.clipData = ClipData.newUri(context.contentResolver, p.title.ifBlank { "QR code" }, uri)
                    } else {
                        // No picture (the code is too long to draw): the text alone still carries it.
                        send.setType("text/plain")
                    }
                    context.startActivity(Intent.createChooser(send, "Share code").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                } catch (e: ActivityNotFoundException) {
                    reportError("No app on this phone can share this")
                } catch (e: IllegalArgumentException) {
                    reportError("This code cannot be shared")
                }
            }
            Unit
        }
    }
}
