package io.most.app

import java.net.URI
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonObject

/** Diagnostic classification only. It never grants navigation or returns any URL component. */
internal enum class ProviderDestinationDiagnostic {
    AboutBlank, About, Blob, Data, Intent, NonHttps, Malformed, HttpsUserInfo, HttpsPort, HttpsOrigin, Allowed,
}

internal enum class ProviderOriginFamily {
    FacebookAccountsCenter, InstagramAccountsCenter, MetaFbcdn, MetaInstagramCdn, MetaFbsbx, IpAddress, Unknown,
}

internal data class ProviderDestinationLabel(
    val classification: ProviderDestinationDiagnostic,
    val originFamily: ProviderOriginFamily? = null,
)

private val ipv4Host = Regex("(?:[0-9]{1,3}\\.){3}[0-9]{1,3}")

private fun publicOriginFamily(host: String): ProviderOriginFamily {
    val name = host.lowercase()
    fun inFamily(domain: String) = name == domain || name.endsWith(".$domain")
    // Membership in a known public DNS family says nothing about the destination’s purpose.
    return when {
        name == "accountscenter.facebook.com" -> ProviderOriginFamily.FacebookAccountsCenter
        name == "accountscenter.instagram.com" -> ProviderOriginFamily.InstagramAccountsCenter
        inFamily("fbcdn.net") -> ProviderOriginFamily.MetaFbcdn
        inFamily("cdninstagram.com") -> ProviderOriginFamily.MetaInstagramCdn
        inFamily("fbsbx.com") -> ProviderOriginFamily.MetaFbsbx
        name.startsWith('[') || ipv4Host.matches(name) -> ProviderOriginFamily.IpAddress
        else -> ProviderOriginFamily.Unknown
    }
}

internal fun providerDestinationDiagnostic(url: String, policy: ExportBrowserPolicy): ProviderDestinationLabel {
    val uri = runCatching { URI(url) }.getOrNull() ?: return ProviderDestinationLabel(ProviderDestinationDiagnostic.Malformed)
    val host = uri.host
    val classification = when (uri.scheme) {
        "about" -> if (uri.schemeSpecificPart == "blank") ProviderDestinationDiagnostic.AboutBlank else ProviderDestinationDiagnostic.About
        "blob" -> ProviderDestinationDiagnostic.Blob
        "data" -> ProviderDestinationDiagnostic.Data
        "intent" -> ProviderDestinationDiagnostic.Intent
        "https" -> when {
            uri.rawUserInfo != null -> ProviderDestinationDiagnostic.HttpsUserInfo
            uri.port !in setOf(-1, 443) -> ProviderDestinationDiagnostic.HttpsPort
            host == null -> ProviderDestinationDiagnostic.Malformed
            policy.allows(url) -> ProviderDestinationDiagnostic.Allowed
            else -> ProviderDestinationDiagnostic.HttpsOrigin
        }
        null -> ProviderDestinationDiagnostic.Malformed
        else -> ProviderDestinationDiagnostic.NonHttps
    }
    val family = host?.takeIf { classification == ProviderDestinationDiagnostic.HttpsOrigin }?.let(::publicOriginFamily)
    return ProviderDestinationLabel(classification, family)
}

internal enum class ProviderNavigationDiagnosticScope { Root, Confirmation, Other }

/** Fixed classes only. The rejected URL and provider data never enter this formatter. */
internal fun providerRejectedNavigationDiagnostic(
    scope: ProviderNavigationDiagnosticScope,
    destination: ProviderDestinationLabel,
    hasGesture: Boolean,
    isRedirect: Boolean,
): String = "browser destination rejected scope=${scope.name} class=${destination.classification.name} " +
    "gesture=$hasGesture redirect=$isRedirect" + destination.originField()

internal fun providerRejectedFileDestinationDiagnostic(destination: ProviderDestinationLabel): String =
    "file destination rejected class=${destination.classification.name}" + destination.originField()

private fun ProviderDestinationLabel.originField(): String = originFamily?.let { " origin=${it.name}" }.orEmpty()

private val exportDiagnosticEvents = listOf(
    "browser destination rejected", "file destination rejected", "archive destination", "transfer response",
    "transfer body", "transfer result", "file selection", "ready import stopped",
)

/** Splits a fixed-format export diagnostic into its event and key=value fields; a bare word is the result. */
internal fun exportDiagnosticEvent(message: String): Pair<String, Map<String, String>>? {
    val prefix = exportDiagnosticEvents.firstOrNull { message.startsWith(it) } ?: return null
    val fields = linkedMapOf<String, String>()
    message.removePrefix(prefix).split(' ').filter(String::isNotBlank).forEach { token ->
        val split = token.indexOf('=')
        if (split > 0) fields[token.substring(0, split)] = token.substring(split + 1)
        else fields.putIfAbsent("result", token)
    }
    return prefix.replace(' ', '_') to fields
}

private val exportDiagnosticScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

/**
 * Logs a provider-export diagnostic to logcat and mirrors it into Core's persistent log, which
 * outlives the logcat ring buffer. Core keeps only whitelisted fields with enum-shaped values.
 */
internal fun providerExportLog(network: String, message: String) {
    android.util.Log.i("MuxProviderExport", "$network $message")
    val (event, fields) = exportDiagnosticEvent(message) ?: return
    exportDiagnosticScope.launch {
        runCatching {
            AndroidCore.call("diagnostics.export_event", buildJsonObject {
                put("network", network)
                put("event", event)
                putJsonObject("fields") { fields.forEach { (key, value) -> put(key, value) } }
            })
        }
    }
}
