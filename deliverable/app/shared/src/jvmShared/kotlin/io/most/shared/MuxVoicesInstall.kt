package io.most.shared

import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest

// Downloading and installing the mux voices' data (talk-mode.md "mux voices", apps.md "Text to
// speech: sherpa-onnx"): pinned files, resumed from the bytes already saved, each checked against
// its SHA-256, unpacked into a staging folder and moved into place in one rename. No code is
// downloaded; sherpa-onnx is in the app.

/** Byte ranges of a remote file. */
interface RangeSource {
    /** The file's length. */
    fun length(url: String): Long
    /** Bytes [from] to [to] inclusive, or to the end when [to] is null. */
    fun open(url: String, from: Long, to: Long?): InputStream
}

/** HTTPS only, following redirects by hand so they stay on HTTPS (GitHub release assets redirect). */
class HttpRangeSource(private val userAgent: String = "mux") : RangeSource {
    private fun connect(url: String, range: String?): HttpURLConnection {
        var u = URL(url)
        repeat(6) {
            if (u.protocol != "https") throw IOException("Refusing a non-https download")
            val c = u.openConnection() as HttpURLConnection
            c.instanceFollowRedirects = false
            c.connectTimeout = 20_000
            c.readTimeout = 30_000
            c.setRequestProperty("User-Agent", userAgent)
            if (range != null) c.setRequestProperty("Range", range)
            val code = c.responseCode
            if (code in 300..399) {
                val next = c.getHeaderField("Location") ?: throw IOException("Redirect without a location")
                c.disconnect()
                u = URL(u, next)
                return@repeat
            }
            if (code == 200 || code == 206) return c
            c.disconnect()
            throw IOException("Download failed (HTTP $code)")
        }
        throw IOException("Too many redirects")
    }

    override fun length(url: String): Long {
        val c = connect(url, "bytes=0-0")
        try {
            val cr = c.getHeaderField("Content-Range")
            return cr?.substringAfter('/')?.toLongOrNull() ?: c.contentLengthLong
        } finally {
            c.disconnect()
        }
    }

    override fun open(url: String, from: Long, to: Long?): InputStream {
        val c = connect(url, "bytes=$from-${to ?: ""}")
        // A server that ignores the range sends the whole file; only acceptable from the start.
        if (c.responseCode == 200 && from != 0L) {
            c.disconnect()
            throw IOException("The server can't resume this download")
        }
        return c.inputStream
    }
}

/** What to keep from one downloaded file. */
sealed class VoiceAsset {
    abstract val name: String
    abstract val url: String
    /** Bytes transferred for it. */
    abstract val downloadBytes: Long

    /** A plain file, checked by [sha256] and saved as [target]. */
    data class Plain(
        override val name: String, override val url: String, val sha256: String, override val downloadBytes: Long, val target: String,
    ) : VoiceAsset()

    /** A whole file checked by [sha256], then unpacked: [keep] maps an entry to its target, or null to skip it. */
    data class Archive(
        override val name: String, override val url: String, val sha256: String, override val downloadBytes: Long,
        val format: Format, val keep: (String) -> String?,
    ) : VoiceAsset()

    enum class Format { TarBz2 }
}

/** The pinned voice data (deps.lock); sherpa-onnx itself is in the app (apps.md "Text to speech: sherpa-onnx"). */
object MuxVoicesCatalog {
    private const val MODELS = "https://github.com/k2-fsa/sherpa-onnx/releases/download/tts-models"

    private fun voice(id: String, sha: String, bytes: Long) = VoiceAsset.Archive(
        name = id, url = "$MODELS/vits-piper-en_US-$id-medium-int8.tar.bz2", sha256 = sha,
        downloadBytes = bytes, format = VoiceAsset.Format.TarBz2,
    ) { entry ->
        when (entry.substringAfter('/', "")) {
            "en_US-$id-medium.onnx" -> "$id/model.onnx"
            "tokens.txt" -> "$id/tokens.txt"
            // The archives' espeak-ng data is not kept: sherpa-onnx 2.x reads the lexicon instead.
            else -> null
        }
    }

    val android: List<VoiceAsset> = listOf(
        voice("kristin", "16289d7ee8e6b2311a0a0af6531a55f498f82499644a1bb6fddb991fe6fa950c", 20_882_061),
        voice("john", "2ea2f6cf88bba033be71c941d00cd4d2af35d23655b5d68b7fe8239d519f17b4", 20_800_096),
        VoiceAsset.Plain(
            name = "lexicon", url = "$MODELS/lexicon-en-us.txt",
            sha256 = "8b67ae549a465eee78f92ecb74644ad90c3c58ce65f19c68baf85878a10ef73a", downloadBytes = 6_305_773,
            target = "lexicon-en-us.txt",
        ),
    )

    /** The install's version: a different one means the files must be downloaded again. */
    const val VERSION = "piper-kristin-john-int8+lexicon-en-us-2026-10-13"
}

/**
 * Installs [assets] into [root]/installed. Downloads go to [root]/download as `.part` files and are
 * resumed from what is saved; [shouldStop] is polled between chunks (a cancel, a lost Wi-Fi).
 */
class MuxVoicesInstaller(
    private val root: File,
    private val assets: List<VoiceAsset>,
    private val source: RangeSource,
    private val shouldStop: () -> Boolean = { false },
) {
    val installed = File(root, "installed")
    private val download = File(root, "download")
    private val marker = File(installed, "version")

    val totalDownloadBytes: Long get() = assets.sumOf { it.downloadBytes }

    fun isInstalled(): Boolean = marker.isFile && marker.readText() == MuxVoicesCatalog.VERSION

    /** Bytes saved so far toward the download, for a resumed progress bar. */
    fun downloadedBytes(): Long = assets.sumOf { a -> partFile(a).length().coerceAtMost(a.downloadBytes) }

    private fun partFile(a: VoiceAsset) = File(download, "${a.name}.part")

    /** Downloads, checks and installs; throws [StoppedException] when [shouldStop] asked to stop. */
    fun install(progress: (done: Long, total: Long) -> Unit) {
        download.mkdirs()
        val staging = File(root, "staging")
        staging.deleteRecursively()
        staging.mkdirs()
        val total = totalDownloadBytes
        var before = 0L
        for (a in assets) {
            val base = before
            when (a) {
                is VoiceAsset.Plain -> {
                    val part = fetch(a.url, partFile(a), 0, a.downloadBytes) { progress(base + it, total) }
                    if (sha256(part) != a.sha256) {
                        part.delete()
                        throw IOException("${a.name} failed its integrity check")
                    }
                    val out = File(staging, a.target).apply { parentFile.mkdirs() }
                    if (!part.renameTo(out)) part.copyTo(out, overwrite = true)
                }
                is VoiceAsset.Archive -> {
                    val length = a.downloadBytes
                    val part = fetch(a.url, partFile(a), 0, length) { progress(base + it, total) }
                    if (sha256(part) != a.sha256) {
                        part.delete()
                        throw IOException("${a.name} failed its integrity check")
                    }
                    unpack(part, a, staging)
                }
            }
            before += a.downloadBytes
        }
        File(staging, "version").writeText(MuxVoicesCatalog.VERSION)
        installed.deleteRecursively()
        if (!staging.renameTo(installed)) throw IOException("Could not install the voices")
        download.deleteRecursively()
        progress(total, total)
    }

    /** Removes the voices and any partial download. */
    fun delete() {
        installed.deleteRecursively()
        download.deleteRecursively()
        File(root, "staging").deleteRecursively()
    }

    /** Bytes of the installed voices on disk. */
    fun installedBytes(): Long = installed.walkBottomUp().filter { it.isFile }.sumOf { it.length() }

    class StoppedException : IOException("Stopped")

    /** Saves bytes [offset]..[offset]+[length] of [url] into [part], continuing from what it holds. */
    private fun fetch(url: String, part: File, offset: Long, length: Long, onBytes: (Long) -> Unit): File {
        if (part.length() > length) part.delete()
        var have = part.length()
        onBytes(have)
        if (have == length) return part
        source.open(url, offset + have, offset + length - 1).use { input ->
            FileOutputStream(part, true).use { out ->
                val buf = ByteArray(256 * 1024)
                var reported = have
                while (have < length) {
                    if (shouldStop()) throw StoppedException()
                    val r = input.read(buf, 0, minOf(buf.size.toLong(), length - have).toInt())
                    if (r < 0) throw IOException("The download ended early")
                    out.write(buf, 0, r)
                    have += r
                    if (have - reported >= 512 * 1024 || have == length) {
                        reported = have
                        onBytes(have)
                    }
                }
            }
        }
        return part
    }

    private fun unpack(part: File, a: VoiceAsset.Archive, staging: File) {
        part.inputStream().buffered(256 * 1024).use { raw ->
            when (a.format) {
                VoiceAsset.Format.TarBz2 -> readTar(Bzip2InputStream(raw)) { name, _, data -> save(staging, a.keep(name), data) }
            }
        }
    }

    private fun save(staging: File, target: String?, data: InputStream) {
        if (target == null) return
        val out = File(staging, target).canonicalFile
        if (!out.path.startsWith(staging.canonicalPath + File.separator)) throw IOException("Bad path in archive")
        out.parentFile.mkdirs()
        FileOutputStream(out).use { data.copyTo(it, 256 * 1024) }
    }
}

internal fun sha256(f: File): String {
    val md = MessageDigest.getInstance("SHA-256")
    f.inputStream().use { input ->
        val buf = ByteArray(256 * 1024)
        while (true) {
            val r = input.read(buf)
            if (r < 0) break
            md.update(buf, 0, r)
        }
    }
    return md.digest().joinToString("") { "%02x".format(it) }
}
