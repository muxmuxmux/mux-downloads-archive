package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.io.File
import java.nio.file.Files
import java.nio.file.StandardCopyOption

private val galleryWriteLock = Any()

@Composable
internal actual fun rememberGallerySaver(): suspend (GalleryExport) -> GallerySave = remember {
    { export -> withContext(Dispatchers.IO) {
        val directory = File(System.getProperty("user.home"), "Pictures/Mux")
        synchronized(galleryWriteLock) { saveToPictures(directory, export) }
    } }
}

internal fun saveToPictures(directory: File, export: GalleryExport): GallerySave {
    val source = File(export.path)
    if (!source.isFile) return GallerySave.Unavailable
    return try {
        val extension = galleryExtension(export.name)
            ?: galleryExtension(".${export.mime.substringBefore(';').substringAfter('/', "")}")
            ?: return GallerySave.Failed
        val name = galleryFileName(export.name, if (extension == "jpeg") "jpg" else extension, source::inputStream)
        Files.createDirectories(directory.toPath())
        val destination = directory.resolve(name)
        if (destination.isFile) return GallerySave.AlreadySaved
        val pending = Files.createTempFile(directory.toPath(), ".mux-", ".pending")
        try {
            Files.copy(source.toPath(), pending, StandardCopyOption.REPLACE_EXISTING)
            check(Files.size(pending) > 0)
            // A same-directory hard link publishes complete bytes without overwriting another file.
            Files.createLink(destination.toPath(), pending)
            GallerySave.Saved
        } finally {
            Files.deleteIfExists(pending)
        }
    } catch (e: CancellationException) {
        throw e
    } catch (_: Exception) {
        GallerySave.Failed
    }
}
