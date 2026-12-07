package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.*
import java.awt.Desktop
import java.awt.Window
import java.net.URI
import java.net.URLDecoder

private val outlookReturn = URI("https://login.microsoftonline.com/common/oauth2/nativeclient")

private fun secureUri(value: String): URI? = runCatching { URI(value) }.getOrNull()?.takeIf {
    it.scheme.equals("https", ignoreCase = true) && it.host != null && it.userInfo == null && it.fragment == null
}

private fun query(uri: URI): Map<String, String>? {
    val raw = uri.rawQuery ?: return emptyMap()
    return runCatching {
        val parts = raw.split('&').map {
            URLDecoder.decode(it.substringBefore('='), Charsets.UTF_8) to
                URLDecoder.decode(it.substringAfter('=', ""), Charsets.UTF_8)
        }
        if (parts.map { it.first }.toSet().size != parts.size) null else parts.toMap()
    }.getOrNull()
}

private fun port(uri: URI) = if (uri.port == -1) 443 else uri.port

private fun sameOrigin(first: URI, second: URI): Boolean =
    first.host.equals(second.host, ignoreCase = true) && port(first) == port(second)

/** The return URL is pasted explicitly. Only data belonging to this login attempt reaches Core. */
internal fun desktopRedirectFields(network: String, signIn: String, returned: String): Map<String, String>? {
    if (returned.length > 16_384) return null
    val start = secureUri(signIn) ?: return null
    val actual = secureUri(returned.trim()) ?: return null
    val parameters = query(actual) ?: return null
    val startParameters = query(start) ?: return null
    return when (network) {
        "outlook" -> {
            if (!sameOrigin(start, outlookReturn) || !sameOrigin(actual, outlookReturn) ||
                actual.rawPath != outlookReturn.rawPath || startParameters["redirect_uri"] != outlookReturn.toString()
            ) return null
            val state = startParameters["state"]?.takeIf { it.isNotBlank() } ?: return null
            if (parameters["state"] != state) return null
            val code = parameters["code"].orEmpty()
            val error = parameters["error"].orEmpty()
            if (code.isBlank() == error.isBlank()) return null
            parameters.filterKeys { it in setOf("code", "state", "error", "error_description") }
        }
        "matrix" -> {
            val expected = startParameters["redirectUrl"]?.let(::secureUri) ?: return null
            if (!sameOrigin(start, expected) || !sameOrigin(actual, expected) || actual.rawPath != expected.rawPath ||
                query(expected)?.all { (name, value) -> parameters[name] == value } != true
            ) return null
            parameters["loginToken"]?.takeIf { it.isNotBlank() }?.let { mapOf("login_token" to it) }
        }
        else -> null
    }
}

private val linkedInRequestHeaders = setOf("cookie", "x-li-track", "x-li-page-instance", "user-agent")

private object MacProviderBrowser {
    external fun open(owner: Window, jawt: String, request: ByteArray): Long
    external fun result(handle: Long): ByteArray?
    external fun close(handle: Long)
}

private suspend fun webCookies(params: CookiesParams, owner: Window?): Map<String, String>? = withContext(Dispatchers.IO) {
    requireNotNull(owner)
    check(MacEmailNative.available)
    val fields = params.fields.map { field ->
        field.copy(sources = field.sources.filter { source ->
            source.type == "cookie" ||
                (params.networkId == "linkedin" && source.type == "request_header" &&
                    source.name.lowercase() in linkedInRequestHeaders) ||
                (params.networkId == "slack" && field.id == "auth_token" &&
                    source.type == "special" && source.name == "fi.mau.slack.auth_token")
        })
    }
    require(!params.jsRequired && params.initialCookies.isEmpty() &&
        fields.any { it.sources.isNotEmpty() } && fields.none { it.required && it.sources.isEmpty() }
    ) { "This provider requires a different sign-in method." }
    val request = buildJsonObject {
        put("network", params.networkId)
        put("url", params.url)
        put("waitForUrlPattern", params.waitForUrlPattern)
        putJsonArray("fields") {
            fields.filter { it.sources.isNotEmpty() }.forEach { field ->
                addJsonObject {
                    put("id", field.id)
                    put("required", field.required)
                    put("pattern", field.pattern)
                    putJsonArray("sources") {
                        field.sources.forEach { source ->
                            addJsonObject {
                                put("type", source.type)
                                put("name", source.name)
                                put("domain", source.cookieDomain)
                            }
                        }
                    }
                }
            }
        }
    }
    val handle = MacProviderBrowser.open(owner, MacEmailNative.jawt, request.toString().encodeToByteArray())
    check(handle != 0L)
    try {
        var completed = MacProviderBrowser.result(handle)
        while (completed == null) {
            delay(150)
            completed = MacProviderBrowser.result(handle)
        }
        completed.takeIf { it.isNotEmpty() }?.let {
            Json.parseToJsonElement(it.decodeToString()).jsonObject.mapValues { entry -> entry.value.jsonPrimitive.content }
        }
    } finally {
        MacProviderBrowser.close(handle)
    }
}

internal actual fun preferredMessengerBrowserFlow(loginId: String, flows: List<LoginFlow>): String? = null

@Composable
actual fun CookieLoginView(
    params: CookiesParams, submitting: Boolean, failure: CookieFailure?, onCookies: (Map<String, String>) -> Unit,
    onCancel: () -> Unit, onRetry: () -> Unit, onFallback: () -> Unit,
) {
    var redirect by remember(params.url) { mutableStateOf("") }
    var error by remember(params.url) { mutableStateOf<String?>(null) }
    var opening by remember(params.url) { mutableStateOf(false) }
    val browserReturn = params.networkId in setOf("outlook", "matrix")
    val scope = rememberCoroutineScope()
    val owner = LocalMacEmailWindow.current
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(if (browserReturn) {
            "Sign in in your browser. When it returns you to the final page, paste the full address below."
        } else if (params.networkId == "slack") {
            "Sign in to Slack in the attached mux browser. If Slack says this browser is unsupported, go back and choose Email code if your workspace allows it. Signing in to Slack in your usual browser does not link it here."
        } else if (params.networkId == "linkedin") {
            "Sign in on LinkedIn in the temporary mux browser. When your feed loads, click Continue."
        } else {
            "Sign in in the attached mux browser. Only this sign-in uses its temporary browser session."
        })
        Button(enabled = !opening && !submitting, onClick = {
            error = null
            if (browserReturn) {
                val link = secureUri(params.url)
                val expected = when (params.networkId) {
                    "outlook" -> link?.let { sameOrigin(it, outlookReturn) && query(it)?.get("redirect_uri") == outlookReturn.toString() }
                    "matrix" -> link?.let { url ->
                        query(url)?.get("redirectUrl")?.let(::secureUri)?.let { sameOrigin(url, it) }
                    }
                    else -> false
                }
                if (link == null || expected != true || runCatching { Desktop.getDesktop().browse(link) }.isFailure) {
                    error = "Could not open the verified sign-in address."
                }
            } else {
                opening = true
                onRetry()
                scope.launch {
                    try {
                        webCookies(params, owner)?.let(onCookies)
                    } catch (e: Exception) {
                        if (e is CancellationException) throw e
                        error = "Could not open the secure sign-in window."
                    } finally {
                        opening = false
                    }
                }
            }
        }) { Text(if (browserReturn) "Open in browser" else "Open secure sign-in window") }
        if (browserReturn) {
            OutlinedTextField(
                redirect, { redirect = it; error = null }, Modifier.fillMaxWidth(),
                label = { Text("Return address") }, singleLine = true, visualTransformation = PasswordVisualTransformation(),
            )
            Button(enabled = redirect.isNotBlank() && !submitting, onClick = {
                val values = desktopRedirectFields(params.networkId, params.url, redirect)
                if (values == null) error = "That address does not belong to this sign-in."
                else {
                    redirect = ""
                    onRetry()
                    onCookies(values)
                }
            }) { Text("Continue") }
        }
        (error ?: failure?.problem?.message)?.let { Text(it, color = MaterialTheme.colorScheme.error) }
        failure?.fallbackName?.takeIf { it.isNotBlank() }?.let { name ->
            TextButton(onClick = onFallback) { Text(name) }
        }
        TextButton(onClick = onCancel) { Text("Cancel") }
    }
}
