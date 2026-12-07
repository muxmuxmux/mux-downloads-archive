package io.most.shared

import java.io.InputStream
import java.security.DigestInputStream
import java.security.MessageDigest

// Keep the token deterministic across the viewer and album actions, and preserve the format suffix.
internal fun galleryFileName(name: String, extension: String, open: () -> InputStream): String {
    val digest = MessageDigest.getInstance("SHA-256")
    DigestInputStream(open(), digest).use { input ->
        val buffer = ByteArray(64 * 1024)
        while (input.read(buffer) != -1) Unit
    }
    val token = digest.digest().take(12).joinToString("") { "%02x".format(it) }
    val stem = name.substringAfterLast('/').substringAfterLast('\\').substringBeforeLast('.')
        .replace(Regex("[^\\p{L}\\p{N} _-]"), "_").trim().take(40).ifBlank { "Media" }
    return "$stem-$token.$extension"
}

internal fun galleryExtension(name: String): String? =
    name.substringAfterLast('.', "").lowercase().takeIf { it.matches(Regex("[a-z0-9]{1,12}")) }
