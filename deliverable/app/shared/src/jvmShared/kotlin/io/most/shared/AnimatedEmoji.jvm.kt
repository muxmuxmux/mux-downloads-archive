package io.most.shared

import java.io.ByteArrayOutputStream
import java.io.File
import java.io.InputStream
import java.util.zip.GZIPInputStream

// File reads for animated emoji and stickers, shared by Android and the desktop.

internal fun readHeaderJvm(path: String, count: Int): ByteArray? = runCatching {
    File(path).inputStream().use { input ->
        val buf = ByteArray(count)
        var n = 0
        while (n < count) {
            val r = input.read(buf, n, count - n)
            if (r < 0) break
            n += r
        }
        buf.copyOf(n)
    }
}.getOrNull()

private fun InputStream.readCapped(maxBytes: Int): ByteArray? {
    val out = ByteArrayOutputStream()
    val buf = ByteArray(16 * 1024)
    while (true) {
        val r = read(buf)
        if (r < 0) return out.toByteArray()
        if (out.size() + r > maxBytes) return null
        out.write(buf, 0, r)
    }
}

internal fun readLottieJsonJvm(path: String, maxBytes: Int): String? = runCatching {
    val file = File(path)
    val gzip = readHeaderJvm(path, 2)?.let { it.size == 2 && it[0] == 0x1F.toByte() && it[1] == 0x8B.toByte() } == true
    file.inputStream().buffered().use { raw ->
        val input = if (gzip) GZIPInputStream(raw) else raw
        input.readCapped(maxBytes)?.decodeToString()?.takeIf { it.trimStart().startsWith("{") }
    }
}.getOrNull()
