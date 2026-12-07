package io.most.shared

import android.content.ActivityNotFoundException
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.pdf.PdfRenderer
import android.os.ParcelFileDescriptor
import android.provider.MediaStore
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.io.File
import java.nio.file.Files

// A photo on the phone is passed on by its own content URI, never copied (google-photos.md).
private fun Context.attachmentUri(path: String): android.net.Uri =
    if (path.startsWith("content://")) android.net.Uri.parse(path) else FileProvider.getUriForFile(this, "$packageName.files", File(path))

private fun mimeOf(mime: String) = mime.substringBefore(';').ifBlank { "application/octet-stream" }

@Composable
internal actual fun rememberEmailAttachmentFiles(api: Api): EmailAttachmentFiles {
    val context = LocalContext.current
    return remember(api, context) {
        EmailAttachmentFiles { itemId, info, preview ->
            var opened: EmailAttachmentFile? = null
            try {
                withContext(Dispatchers.IO) {
                    opened = AndroidStorage.get(context).openEmailAttachment(api, itemId, info, preview)
                }
                opened
            } catch (e: Throwable) {
                opened?.close?.invoke()
                throw e
            }
        }
    }
}

private suspend fun AndroidStorage.openEmailAttachment(
    api: Api,
    itemId: Long,
    info: EmailAttachmentInfo,
    preview: Boolean,
): EmailAttachmentFile? = withEmailAttachment(itemId, info.part) {
    val candidate = budget.borrowFile(emailAttachments, info.cacheKey)
    var reused = false
    try {
        if (preview && candidate == null && !info.cached && info.path.isBlank()) return@withEmailAttachment null
        val ticket = budget.fileGeneration()
        val ready = api.emailAttachment(itemId, info.part, preview, stageCache = true,
            cacheHitKey = info.cacheKey.takeIf { candidate != null }.orEmpty())
        if (candidate != null && ready.path.isBlank() && ready.cacheKey == info.cacheKey) {
            reused = true
            return@withEmailAttachment cachedAttachment(ready, candidate)
        }
        if (ready.path.isBlank()) throw CoreError("This attachment is unavailable.")
        if (!ready.staged) return@withEmailAttachment EmailAttachmentFile(ready, ready.path)
        val source = File(ready.path).toPath()
        if (attachmentExtractionKey(emailAttachmentExtraction, source) != ready.cacheKey) {
            throw CoreError("This attachment file is unavailable.")
        }
        var keepSource = false
        try {
            if (Files.size(source) != ready.size) throw CoreError("This attachment file is incomplete.")
            val lease = budget.adoptFile(emailAttachments, ready.cacheKey, source, ticket)
            if (lease != null) return@withEmailAttachment cachedAttachment(ready, lease)
            keepSource = true
            EmailAttachmentFile(ready.copy(path = "", staged = false), source.toString()) {
                releaseAttachment { Files.deleteIfExists(source) }
            }
        } finally {
            if (!keepSource) runCatching { Files.deleteIfExists(source) }
        }
    } finally {
        if (!reused) candidate?.close()
    }
}

private fun AndroidStorage.cachedAttachment(info: EmailAttachmentInfo, lease: CacheFileLease): EmailAttachmentFile =
    EmailAttachmentFile(info.copy(path = "", staged = false, size = lease.size), lease.path.toString()) {
        releaseAttachment(lease::close)
    }

@Composable
actual fun rememberAttachmentActions(onError: (String) -> Unit, onDone: (String) -> Unit): AttachmentActions {
    val context = LocalContext.current
    return remember(context) {
        object : AttachmentActions {
            private fun start(intent: Intent) {
                try {
                    context.startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                } catch (e: ActivityNotFoundException) {
                    onError("No app on this phone opens this file")
                } catch (e: IllegalArgumentException) {
                    onError("This file cannot be opened")
                }
            }

            private fun view(path: String, mime: String): Intent? = try {
                Intent(Intent.ACTION_VIEW).setDataAndType(context.attachmentUri(path), mimeOf(mime))
                    .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
            } catch (e: IllegalArgumentException) {
                onError("This file cannot be opened")
                null
            }

            override fun open(path: String, mime: String) {
                view(path, mime)?.let { start(it) }
            }

            override fun openWith(path: String, mime: String) {
                view(path, mime)?.let { start(Intent.createChooser(it, "Open with")) }
            }

            override fun share(path: String, mime: String, name: String) {
                try {
                    val send = Intent(Intent.ACTION_SEND).setType(mimeOf(mime))
                        .putExtra(Intent.EXTRA_STREAM, context.attachmentUri(path))
                        .putExtra(Intent.EXTRA_TITLE, name)
                        .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                    start(Intent.createChooser(send, "Share $name"))
                } catch (e: IllegalArgumentException) {
                    onError("This file cannot be shared")
                }
            }

            override suspend fun prepareForExternal(path: String, name: String): String? {
                if (path.startsWith("content://")) return path
                return try {
                    withContext(Dispatchers.IO) {
                        val storage = AndroidStorage.get(context)
                        val file = File(path).toPath()
                        val bucket = storage.emailAttachments
                        val staged = storage.emailAttachmentExtraction
                        when (file.parent) {
                            bucket.root -> {
                                val key = file.fileName.toString()
                                val lease = storage.budget.borrowFile(bucket, key)
                                    ?: throw CoreError("This attachment is no longer available.")
                                lease.use { storage.emailAttachmentShares.stage(key, name, it.path).toString() }
                            }
                            staged -> {
                                val key = attachmentExtractionKey(staged, file)
                                    ?: throw CoreError("This attachment is no longer available.")
                                storage.emailAttachmentShares.stage(key, name, file).toString()
                            }
                            else -> path
                        }
                    }
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    onError(e.message ?: "This attachment cannot be opened.")
                    null
                }
            }

            override suspend fun saveToDownloads(path: String, mime: String, name: String) {
                try {
                    withContext(Dispatchers.IO) {
                        val resolver = context.contentResolver
                        val values = ContentValues().apply {
                            put(MediaStore.Downloads.DISPLAY_NAME, name)
                            put(MediaStore.Downloads.MIME_TYPE, mimeOf(mime))
                            put(MediaStore.Downloads.IS_PENDING, 1)
                        }
                        val uri = resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
                            ?: error("Downloads is not available")
                        resolver.openOutputStream(uri)?.use { out -> File(path).inputStream().use { it.copyTo(out) } }
                            ?: error("Downloads is not available")
                        values.clear()
                        values.put(MediaStore.Downloads.IS_PENDING, 0)
                        resolver.update(uri, values, null, null)
                    }
                    onDone("Saved to Downloads")
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    onError("Could not save: ${e.message}")
                }
            }
        }
    }
}

actual fun loadPdfFirstPage(path: String, maxSize: Int): ImageBitmap? = runCatching {
    ParcelFileDescriptor.open(File(path), ParcelFileDescriptor.MODE_READ_ONLY).use { fd ->
        PdfRenderer(fd).use { renderer ->
            if (renderer.pageCount == 0) return@runCatching null
            renderer.openPage(0).use { page ->
                val scale = maxSize.toFloat() / maxOf(page.width, page.height)
                val bmp = Bitmap.createBitmap(maxOf(1, (page.width * scale).toInt()), maxOf(1, (page.height * scale).toInt()), Bitmap.Config.ARGB_8888)
                bmp.eraseColor(android.graphics.Color.WHITE)
                page.render(bmp, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
                bmp.asImageBitmap()
            }
        }
    }
}.getOrNull()
