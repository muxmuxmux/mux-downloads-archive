package io.most.app

import android.webkit.CookieManager
import io.most.shared.AccountExportGuide
import java.net.URI

/** JNI binding of libmost's C ABI (core-api.md); see src/main/cpp/most_jni.c. */
object MostNative {
    init {
        System.loadLibrary("most")
        System.loadLibrary("most_jni")
    }

    @Volatile
    var eventSink: ((ByteArray) -> Unit)? = null

    @JvmStatic
    external fun nativeInit(config: ByteArray): ByteArray

    @JvmStatic
    external fun nativeCall(request: ByteArray): ByteArray

    @JvmStatic
    external fun nativeBackup(request: ByteArray): ByteArray

    @JvmStatic
    external fun nativeShutdown()

    @JvmStatic
    fun instagramArchiveCookies(location: ByteArray, profile: ByteArray): ByteArray? {
        val url = location.decodeToString()
        val destination = runCatching { URI(url) }.getOrNull() ?: return null
        if (!isInstagramArchiveDelivery(destination)) return null
        val before = currentMetaSession(AccountExportGuide.Instagram) ?: return null
        if (before.profile != profile.decodeToString()) return null
        val cookies = CookieManager.getInstance().getCookie(url).orEmpty()
        if (currentMetaSession(AccountExportGuide.Instagram) != before) return null
        if (cookies.any { it == '\r' || it == '\n' || it == '\u0000' }) return null
        return cookies.encodeToByteArray()
    }

    /** Called by the core from its own threads; must return quickly. */
    @JvmStatic
    fun onEvent(json: ByteArray) {
        eventSink?.invoke(json)
    }
}
