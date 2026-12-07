package io.most.shared

import java.io.IOException
import java.io.InputStream

/**
 * Reads a tar stream entry by entry for the mux voices archives: ustar names with their prefix, GNU
 * long names, and PAX `path` records. [onFile] gets each regular file's name, size and a stream of
 * exactly its bytes; it may read all, part or none of them.
 */
fun readTar(input: InputStream, onFile: (name: String, size: Long, data: InputStream) -> Unit) {
    val header = ByteArray(512)
    var longName: String? = null
    var paxName: String? = null
    while (true) {
        if (!readFully(input, header)) return
        if (header.all { it.toInt() == 0 }) return
        val size = octal(header, 124, 12)
        val type = header[156].toInt().toChar()
        val name = longName ?: paxName ?: run {
            val prefix = cString(header, 345, 155)
            val base = cString(header, 0, 100)
            if (prefix.isNotEmpty() && cString(header, 257, 6).startsWith("ustar")) "$prefix/$base" else base
        }
        longName = null
        paxName = null
        val body = BoundedStream(input, size)
        when (type) {
            'L' -> longName = String(body.readBytes(), Charsets.UTF_8).trimEnd('\u0000')
            'x' -> paxName = paxPath(String(body.readBytes(), Charsets.UTF_8))
            '0', '\u0000', '7' -> onFile(name, size, body)
            else -> {}
        }
        body.skipRest()
        val pad = (512 - size % 512) % 512
        skipFully(input, pad)
    }
}

private fun paxPath(records: String): String? =
    records.lineSequence().mapNotNull { line ->
        val rec = line.substringAfter(' ', "")
        if (rec.startsWith("path=")) rec.removePrefix("path=") else null
    }.firstOrNull()

private fun cString(b: ByteArray, off: Int, len: Int): String {
    var end = off
    while (end < off + len && b[end].toInt() != 0) end++
    return String(b, off, end - off, Charsets.UTF_8)
}

private fun octal(b: ByteArray, off: Int, len: Int): Long {
    // A size of 8 GiB or more uses the base-256 form; the voices never need it.
    if (b[off].toInt() and 0x80 != 0) throw IOException("tar entry too large")
    val s = cString(b, off, len).trim()
    return if (s.isEmpty()) 0 else s.toLong(8)
}

private fun readFully(input: InputStream, buf: ByteArray): Boolean {
    var n = 0
    while (n < buf.size) {
        val r = input.read(buf, n, buf.size - n)
        if (r < 0) {
            if (n == 0) return false
            throw IOException("Truncated tar data")
        }
        n += r
    }
    return true
}

private fun skipFully(input: InputStream, count: Long) {
    var left = count
    val buf = ByteArray(8192)
    while (left > 0) {
        val r = input.read(buf, 0, minOf(buf.size.toLong(), left).toInt())
        if (r < 0) throw IOException("Truncated tar data")
        left -= r
    }
}

/** Exactly [size] bytes of the underlying stream. */
private class BoundedStream(private val input: InputStream, size: Long) : InputStream() {
    private var left = size

    override fun read(): Int {
        if (left <= 0) return -1
        val b = input.read()
        if (b < 0) throw IOException("Truncated tar data")
        left--
        return b
    }

    override fun read(b: ByteArray, off: Int, len: Int): Int {
        if (left <= 0) return -1
        val r = input.read(b, off, minOf(len.toLong(), left).toInt())
        if (r < 0) throw IOException("Truncated tar data")
        left -= r
        return r
    }

    fun skipRest() = skipFully(input, left).also { left = 0 }

    override fun close() {}
}
