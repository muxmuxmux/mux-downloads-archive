package io.most.app

import android.os.ParcelFileDescriptor
import android.webkit.CookieManager
import io.most.shared.AccountExportGuide
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URI
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext

private const val archiveReserve = 64L * 1024 * 1024

private val navigationHeaderNames = listOf(
    "Accept", "Accept-Language", "User-Agent", "Referer", "Sec-Fetch-Dest",
    "Sec-Fetch-Mode", "Sec-Fetch-Site", "Sec-Fetch-User", "Sec-CH-UA",
    "Sec-CH-UA-Mobile", "Sec-CH-UA-Platform", "Upgrade-Insecure-Requests",
)

private fun URI.origin(): String = URI(scheme, null, host, port, "/", null, null).toString()

internal fun instagramArchiveRequestHeaders(signal: ArchiveDownloadSignal, target: URI, first: Boolean,
    guide: AccountExportGuide = AccountExportGuide.Instagram): Map<String, String> {
    val source = runCatching { URI(signal.navigationSource.orEmpty()) }.getOrNull()
        ?.takeIf { exportPolicy(guide).acceptsSetup(it.toString()) }
        ?: URI(guide.url)
    val host = target.host.lowercase()
    val site = if (guide == AccountExportGuide.Facebook) "facebook.com" else "instagram.com"
    val request = linkedMapOf(
        "User-Agent" to signal.userAgent,
        "Accept" to "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8",
        "Sec-Fetch-Dest" to "document",
        "Sec-Fetch-Mode" to "navigate",
        "Sec-Fetch-Site" to when {
            source.origin() == target.origin() -> "same-origin"
            host == site || host.endsWith(".$site") -> "same-site"
            else -> "cross-site"
        },
        "Sec-Fetch-User" to "?1",
        "Upgrade-Insecure-Requests" to "1",
    )
    request["Referer"] = source.origin()
    for (name in navigationHeaderNames) {
        if (!first && name in setOf("Referer", "Sec-Fetch-Site")) continue
        val value = signal.navigationHeaders.entries.firstOrNull { it.key.equals(name, ignoreCase = true) }?.value ?: continue
        if (value.length > 4096 || value.any { it == '\r' || it == '\n' || it == '\u0000' }) continue
        if (name == "Referer") {
            val referrer = runCatching { URI(value) }.getOrNull() ?: continue
            if (!isMetaArchiveDelivery(guide, referrer) || referrer.origin() != source.origin()) continue
            request[name] = if (source.origin() == target.origin()) value else source.origin()
        } else request[name] = value
    }
    return request
}

private fun URI.hostClass(): String = metaArchiveHostClass(this)

private fun InputStream.archivePrefix(): ByteArray {
    val prefix = ByteArray(512)
    var size = 0
    while (size < prefix.size) {
        val count = read(prefix, size, prefix.size - size)
        if (count <= 0) break
        size += count
    }
    return prefix.copyOf(size)
}

private val htmlTitle = Regex("""<title(?:\s[^>]*)?>([^<]*)</title\s*>""")
private val refreshTag = Regex("""<meta\s+[^>]*http-equiv\s*=\s*['"]?refresh\b[^>]*>""")
private val refreshURL = Regex("""\burl\s*=\s*['"]?([^"'\s>]+)""")
private val loginMarker = Regex("""\b(?:login|log in|sign in)\b""")
private val checkpointMarker = Regex("""\b(?:checkpoint|challenge)\b""")

private fun archivePageMarker(text: String): String = when {
    checkpointMarker.containsMatchIn(text) -> "checkpoint"
    loginMarker.containsMatchIn(text) -> "login"
    Regex("""\bconsent\b""").containsMatchIn(text) -> "consent"
    Regex("""\b(?:error|unavailable)\b""").containsMatchIn(text) -> "error"
    else -> "none"
}

internal fun instagramArchivePageMarkers(prefix: String): Pair<String, String> {
    val title = htmlTitle.find(prefix)?.groupValues?.get(1).orEmpty()
    val url = refreshTag.find(prefix)?.value?.let { refreshURL.find(it)?.groupValues?.get(1) }
    val path = url?.let { runCatching { URI(it).path }.getOrNull() }.orEmpty()
    return archivePageMarker(title) to archivePageMarker(path)
}

internal suspend fun downloadInstagramArchive(
    cacheDir: File, profile: String, signal: ArchiveDownloadSignal,
    guide: AccountExportGuide = AccountExportGuide.Instagram,
    ingest: suspend (Int) -> MetaReadyResult,
): MetaReadyResult = withContext(Dispatchers.IO) {
    val signIn = metaArchiveSignInIssue(guide)
    var target = URI(signal.url)
    val jar = CookieManager.getInstance()
    try {
        for (hop in 0..9) {
            ensureActive()
            if (!isMetaArchiveDelivery(guide, target)) return@withContext MetaReadyResult.Failure("link_origin")
            if (providerBrowserRequiresLogin(guide, target.toString()) ||
                currentMetaSession(guide)?.profile != profile)
                return@withContext MetaReadyResult.Failure(signIn)
            val headers = instagramArchiveRequestHeaders(signal, target, first = hop == 0, guide = guide)
            val cookies = jar.getCookie(target.toString()).orEmpty()
            if (currentMetaSession(guide)?.profile != profile)
                return@withContext MetaReadyResult.Failure(signIn)
            val connection = target.toURL().openConnection() as HttpURLConnection
            try {
                connection.instanceFollowRedirects = false
                connection.connectTimeout = 20_000
                connection.readTimeout = 30_000
                connection.useCaches = false
                headers.forEach { (name, value) -> connection.setRequestProperty(name, value) }
                if (cookies.isNotBlank()) connection.setRequestProperty("Cookie", cookies)
                val status = connection.responseCode
                val media = when (connection.contentType.orEmpty().substringBefore(';').trim().lowercase()) {
                    "text/html", "application/xhtml+xml" -> "html"
                    "application/zip", "application/x-zip-compressed" -> "zip"
                    "application/octet-stream" -> "binary"
                    "application/json" -> "json"
                    "" -> "absent"
                    else -> "other"
                }
                val cookieCount = cookies.split(';').count { it.substringBefore('=').isNotBlank() && '=' in it }
                val sent = (headers.keys + listOfNotNull("Cookie".takeIf { cookieCount > 0 })).joinToString(",")
                val setCookie = connection.headerFields.keys.any { it.equals("Set-Cookie", ignoreCase = true) }
                val details = "host_class=${target.hostClass()} redirect_count=$hop status=$status media_class=$media " +
                    "set_cookie_presence=${if (setCookie) "present" else "absent"} cookie_count=$cookieCount request_headers=$sent"
                providerExportLog(guide.network, "transfer response $details")
                if (status in setOf(301, 302, 303, 307, 308)) {
                    val location = connection.getHeaderField("Location") ?: return@withContext MetaReadyResult.Failure("link_origin")
                    target = runCatching { target.resolve(location) }.getOrNull()
                        ?: return@withContext MetaReadyResult.Failure("link_origin")
                    continue
                }
                if (status == 401) return@withContext MetaReadyResult.Failure(signIn)
                if (status in setOf(404, 410)) return@withContext MetaReadyResult.Failure("unavailable")
                if (status != 200) return@withContext MetaReadyResult.Failure("download")
                connection.inputStream.use { input ->
                    val prefix = input.archivePrefix()
                    val prefixText = prefix.decodeToString().trimStart().lowercase()
                    val zip = prefix.size >= 4 && prefix[0] == 80.toByte() && prefix[1] == 75.toByte() &&
                        ((prefix[2] == 3.toByte() && prefix[3] == 4.toByte()) ||
                            (prefix[2] == 5.toByte() && prefix[3] == 6.toByte()))
                    val html = media == "html" || prefixText.startsWith("<html") || prefixText.startsWith("<!doctype html")
                    val (title, refresh) = if (html && !zip) instagramArchivePageMarkers(prefixText) else "none" to "none"
                    providerExportLog(guide.network, "transfer body $details prefix_class=${if (zip) "zip" else if (html) "html" else "other"} " +
                        "title_marker=$title refresh_marker=$refresh")
                    if (!zip) {
                        val issue = when {
                            title in setOf("login", "checkpoint") || refresh in setOf("login", "checkpoint") -> signIn
                            html && guide == AccountExportGuide.Instagram -> "instagram_archive_html"
                            else -> "archive"
                        }
                        return@withContext MetaReadyResult.Failure(issue)
                    }
                    val limit = cacheDir.usableSpace - archiveReserve
                    val expected = connection.contentLengthLong
                    if (limit < prefix.size || expected > limit) return@withContext MetaReadyResult.Failure("storage")
                    val file = File.createTempFile("ig-archive-", ".zip", cacheDir)
                    try {
                        FileOutputStream(file).use { output ->
                            ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY).use { descriptor ->
                                if (!file.delete()) return@withContext MetaReadyResult.Failure("storage")
                                output.write(prefix)
                                var total = prefix.size.toLong()
                                val buffer = ByteArray(64 * 1024)
                                while (true) {
                                    ensureActive()
                                    val count = input.read(buffer)
                                    if (count < 0) break
                                    total += count
                                    if (total > limit) return@withContext MetaReadyResult.Failure("storage")
                                    output.write(buffer, 0, count)
                                }
                                if (expected >= 0 && expected != total) return@withContext MetaReadyResult.Failure("download")
                                return@withContext withContext(Dispatchers.Main.immediate) { ingest(descriptor.fd) }
                            }
                        }
                    } finally {
                        file.delete()
                    }
                }
            } finally {
                connection.disconnect()
            }
        }
        MetaReadyResult.Failure("link_origin")
    } catch (_: IOException) {
        MetaReadyResult.Failure("download")
    }
}
