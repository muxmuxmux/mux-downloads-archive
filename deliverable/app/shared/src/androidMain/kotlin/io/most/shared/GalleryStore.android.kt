package io.most.shared

import android.content.ContentResolver
import android.content.ContentValues
import android.net.Uri
import android.os.Environment
import android.provider.BaseColumns
import android.provider.MediaStore
import android.provider.MediaStore.MediaColumns
import android.webkit.MimeTypeMap
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.platform.LocalContext
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.io.File
import java.io.FileNotFoundException
import java.io.InputStream

private val galleryWriteLock = Any()

@Composable
internal actual fun rememberGallerySaver(): suspend (GalleryExport) -> GallerySave {
    val resolver = LocalContext.current.applicationContext.contentResolver
    return remember(resolver) {
        { export -> withContext(Dispatchers.IO) {
            synchronized(galleryWriteLock) { saveToMediaStore(resolver, export) }
        } }
    }
}

internal fun saveToMediaStore(resolver: ContentResolver, export: GalleryExport): GallerySave {
    val source = Uri.parse(export.path).takeIf { it.scheme == ContentResolver.SCHEME_CONTENT }
    val file = File(export.path)
    if (source == null && !file.isFile) return GallerySave.Unavailable

    fun open(): InputStream = if (source == null) file.inputStream()
        else resolver.openInputStream(source) ?: throw FileNotFoundException()

    return try {
        val types = MimeTypeMap.getSingleton()
        val mime = sequenceOf(
            source?.let(resolver::getType),
            export.mime,
            types.getMimeTypeFromExtension(export.name.substringAfterLast('.', "").lowercase()),
        ).filterNotNull().map { it.substringBefore(';').trim().lowercase() }
            .firstOrNull { (it.startsWith("image/") || it.startsWith("video/")) && '*' !in it }
            ?: return GallerySave.Failed
        val video = mime.startsWith("video/")
        val extension = types.getExtensionFromMimeType(mime)
            ?: galleryExtension(export.name)
            ?: return GallerySave.Failed
        val name = galleryFileName(export.name, extension, ::open)
        val directory = if (video) Environment.DIRECTORY_MOVIES else Environment.DIRECTORY_PICTURES
        val relativePath = "$directory/Mux/"
        val volume = MediaStore.VOLUME_EXTERNAL_PRIMARY
        val collection = if (video) MediaStore.Video.Media.getContentUri(volume)
            else MediaStore.Images.Media.getContentUri(volume)

        val duplicate = resolver.query(
            collection, arrayOf(BaseColumns._ID),
            "${MediaColumns.RELATIVE_PATH} = ? AND ${MediaColumns.DISPLAY_NAME} = ? AND ${MediaColumns.IS_PENDING} = 0",
            arrayOf(relativePath, name), null,
        )?.use { it.moveToFirst() } ?: return GallerySave.Failed
        if (duplicate) return GallerySave.AlreadySaved

        val values = ContentValues().apply {
            put(MediaColumns.DISPLAY_NAME, name)
            put(MediaColumns.MIME_TYPE, mime)
            put(MediaColumns.RELATIVE_PATH, relativePath)
            put(MediaColumns.IS_PENDING, 1)
            // Publishing indexes the preserved EXIF/video metadata. MediaStore may replace
            // the supplied fallback when it owns the indexed date on this Android version.
            put(MediaColumns.DATE_TAKEN, export.dateTaken.takeIf { it > 0 } ?: System.currentTimeMillis())
        }
        val destination = resolver.insert(collection, values) ?: return GallerySave.Failed
        var published = false
        try {
            val output = resolver.openOutputStream(destination) ?: return GallerySave.Failed
            output.use { out -> open().use { input -> check(input.copyTo(out) > 0) } }
            val publish = ContentValues().apply { put(MediaColumns.IS_PENDING, 0) }
            published = resolver.update(destination, publish, null, null) == 1
            if (published) GallerySave.Saved else GallerySave.Failed
        } finally {
            if (!published) runCatching { resolver.delete(destination, null, null) }
        }
    } catch (e: CancellationException) {
        throw e
    } catch (_: Exception) {
        GallerySave.Failed
    }
}
