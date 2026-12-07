package io.most.app

import io.most.shared.AccountExportGuide
import android.webkit.WebView
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlin.coroutines.resume
import java.net.URI

internal fun providerBrowserRequiresLogin(guide: AccountExportGuide, location: String): Boolean {
    if (!exportPolicy(guide).allows(location)) return false
    val path = runCatching { URI(location).path.orEmpty().trimEnd('/') }.getOrDefault("")
    return if (guide == AccountExportGuide.LinkedIn)
        path in setOf("/login", "/uas/login", "/authwall") || path.startsWith("/checkpoint")
    else path in setOf("/login", "/login.php", "/accounts/login") ||
        path.startsWith("/checkpoint") || path.startsWith("/challenge")
}

internal suspend fun WebView.evaluateProviderPage(script: String): String = withContext(Dispatchers.Main.immediate) {
    withTimeoutOrNull(2_000L) { suspendCancellableCoroutine { continuation ->
        evaluateJavascript(script) { result -> if (continuation.isActive) continuation.resume(result.orEmpty()) }
    } } ?: "null"
}

/** Session presence is separate from proof that this is the selected linked account. */
internal fun providerBrowserSessionFingerprint(guide: AccountExportGuide): String? =
    if (guide == AccountExportGuide.LinkedIn) linkedInBrowserSessionFingerprint()
    else currentMetaSession(guide)?.session

internal suspend fun verifyProviderBrowserAccount(
    guide: AccountExportGuide, owner: String, userAgent: String,
): Boolean {
    if (owner.isBlank()) return false
    val before = providerBrowserSessionFingerprint(guide) ?: return false
    val verified = if (guide == AccountExportGuide.LinkedIn)
        verifyLinkedInBrowserAccount(owner, userAgent)
    else currentMetaSession(guide)?.let { verifyMetaExportProfile(owner, it.profile) } == true
    return verified && before == providerBrowserSessionFingerprint(guide)
}
