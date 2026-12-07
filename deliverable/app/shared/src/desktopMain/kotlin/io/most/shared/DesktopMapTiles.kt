package io.most.shared

import androidx.compose.ui.graphics.ImageBitmap
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URI
import java.nio.ByteBuffer
import java.nio.file.Files
import java.nio.file.Path
import java.nio.file.StandardCopyOption.ATOMIC_MOVE
import java.nio.file.StandardCopyOption.REPLACE_EXISTING
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import kotlinx.coroutines.withContext

internal class DesktopMapTiles(
    private val root: Path,
    private val openConnection: (URI) -> HttpURLConnection = { it.toURL().openConnection() as HttpURLConnection },
) {
    private val downloads = Semaphore(2)

    suspend fun tile(z: Int, x: Int, y: Int, cachedOnly: Boolean): ImageBitmap? = withContext(Dispatchers.IO) {
        if (z !in 0..MaxZoom || x !in 0 until (1 shl z) || y !in 0 until (1 shl z)) return@withContext null
        val name = "$z/$x/$y.png"
        val path = root.resolve(name)
        val cached = fileOperation { Files.newInputStream(path).use { decodeTile(it.readNBytes(MaxBytes + 1)) } }
        if (cachedOnly) return@withContext cached
        val modified = fileOperation { Files.getLastModifiedTime(path).toMillis() }
        if (cached != null && modified != null && System.currentTimeMillis() - modified < SevenDays) {
            return@withContext cached
        }

        val bytes = downloads.withPermit { fileOperation { fetch(name) } } ?: return@withContext cached
        val image = decodeTile(bytes) ?: return@withContext cached
        fileOperation { save(path, bytes) }
        image
    }

    private fun decodeTile(bytes: ByteArray): ImageBitmap? {
        // The PNG header stores the width and height before any compressed data.
        if (bytes.size !in 24..MaxBytes) return null
        val header = ByteBuffer.wrap(bytes)
        if (header.long != PngSignature || header.int != 13 || header.int != PngHeader ||
            header.int != 256 || header.int != 256
        ) return null
        return decodeImage(bytes)
    }

    private fun fetch(name: String): ByteArray? {
        val connection = openConnection(URI.create("https://tile.openstreetmap.org/$name"))
        return try {
            connection.instanceFollowRedirects = false
            connection.connectTimeout = 10_000
            connection.readTimeout = 15_000
            connection.setRequestProperty("User-Agent", "mux/1.0 (personal unified inbox for macOS)")
            connection.setRequestProperty("Accept", "image/png")
            if (connection.responseCode != HttpURLConnection.HTTP_OK) return null
            connection.inputStream.use { it.readNBytes(MaxBytes + 1) }
        } finally {
            connection.disconnect()
        }
    }

    private fun save(path: Path, bytes: ByteArray) {
        Files.createDirectories(path.parent)
        val temp = Files.createTempFile(path.parent, "tile-", ".tmp")
        try {
            Files.write(temp, bytes)
            Files.move(temp, path, ATOMIC_MOVE, REPLACE_EXISTING)
        } finally {
            Files.deleteIfExists(temp)
        }
    }

    private inline fun <T> fileOperation(block: () -> T): T? = try {
        block()
    } catch (_: IOException) {
        null
    } catch (_: SecurityException) {
        null
    }

    private companion object {
        const val SevenDays = 7L * 24 * 60 * 60 * 1000
        const val MaxBytes = 1024 * 1024
        const val PngSignature = -8552249625308161526L
        const val PngHeader = 0x49484452
    }
}
