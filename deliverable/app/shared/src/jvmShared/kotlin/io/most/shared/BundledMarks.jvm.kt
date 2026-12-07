package io.most.shared

import androidx.compose.ui.graphics.ImageBitmap

private val marks = HashMap<String, ImageBitmap?>()

/** The PNG under io/most/shared/marks/ in the app's Java resources, decoded once. */
actual fun bundledMark(name: String): ImageBitmap? = synchronized(marks) {
    marks.getOrPut(name) {
        runCatching {
            BundledMarkFiles.bytes(name)?.let { decodeImage(it) }
        }.getOrNull()
    }
}

/** Reads a bundled mark's file; tests check it is the supplied file, unaltered. */
object BundledMarkFiles {
    fun bytes(name: String): ByteArray? =
        BundledMarkFiles::class.java.getResourceAsStream("/io/most/shared/marks/$name.png")?.use { it.readBytes() }
}
