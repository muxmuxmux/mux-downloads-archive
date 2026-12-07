package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.ui.semantics.Role
import androidx.compose.material3.RadioButton
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.launch
import kotlin.io.encoding.Base64
import kotlin.io.encoding.ExperimentalEncodingApi

/**
 * Renders bridgev2 login steps generically (login-and-health.md): user input fields, a QR code,
 * pairing code or emoji to show while waiting, and cookie collection in a web view.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun LoginScreen(api: Api, network: String, flowId: String, flowName: String, onDone: () -> Unit,
    onSwitchFlow: (LoginFallback) -> Unit = {}, reconnectAccountId: String = "") {
    var current by remember { mutableStateOf<LoginStepResponse?>(null) }
    var problem by remember { mutableStateOf<LoginProblem?>(null) }
    var busy by remember { mutableStateOf(true) }
    var ended by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()

    LaunchedEffect(network, flowId, reconnectAccountId) {
        try {
            current = api.loginStart(network, flowId, reconnectAccountId)
        } catch (e: Exception) {
            e.rethrowCancellation()
            problem = LoginProblem.of(e); ended = true
        }
        busy = false
    }

    // Set while Back on a wait step is being answered; the abandoned wait's error is expected then.
    var goingBack by remember { mutableStateOf(false) }

    // A display-and-wait step (QR, pairing code) waits in the background until the network moves on.
    // An error that arrives while it waits is shown like any other.
    val waitingStep = current?.takeIf { it.step?.type == "display_and_wait" && !it.done }
    LaunchedEffect(waitingStep?.loginId, waitingStep?.step?.stepId, waitingStep?.step?.displayAndWait?.data) {
        val w = waitingStep ?: return@LaunchedEffect
        try {
            current = api.loginWait(w.loginId, w.step!!.stepId)
        } catch (e: Exception) {
            e.rethrowCancellation()
            if (!goingBack) {
                problem = LoginProblem.of(e); ended = true
            }
        }
    }

    // A call that takes long says so, rather than spinning silently.
    var slow by remember { mutableStateOf(false) }
    LaunchedEffect(busy) {
        slow = false
        if (busy) {
            kotlinx.coroutines.delay(45_000)
            slow = true
        }
    }

    // Back on a wait step marked can_cancel (login-and-health.md): the login goes on with the
    // step the network returns, such as LinkedIn's choice of verification method.
    fun goBack(loginId: String, stepId: String) {
        goingBack = true
        busy = true
        scope.launch {
            try {
                current = api.loginCancelStep(loginId, stepId); problem = null
            } catch (e: Exception) {
                e.rethrowCancellation()
                problem = LoginProblem.of(e)
            }
            goingBack = false
            busy = false
        }
    }

    // One submit at a time (login-and-health.md): a tap on Continue while the cookie step submits
    // itself is ignored, and an attempt that failed after the login moved on or succeeded shows no
    // error. A step that comes back unchanged always says it did not work.
    fun submit(loginId: String, stepId: String, values: Map<String, String>) {
        if (busy) return
        busy = true
        scope.launch {
            try {
                val next = api.loginSubmit(loginId, stepId, values)
                if (current?.done != true) current = next
                problem = when {
                    !next.repeated -> null
                    next.error.isNotBlank() -> LoginProblem(next.error, next.step?.instructions.orEmpty())
                    else -> LoginProblem(LoginProblem.NO_REASON, "The \"${next.step?.stepId}\" step came back unchanged after Continue.")
                }
            } catch (e: Exception) {
                e.rethrowCancellation()
                val c = current
                if (c != null && !c.done && c.loginId == loginId && c.step?.stepId == stepId) problem = LoginProblem.of(e)
            }
            busy = false
        }
    }

    // A cookie step's failed submit (login-and-health.md "Login errors"): shown in the login browser,
    // which covers this screen. The core ended that login, so the next submit starts a new one.
    var cookieFailure by remember { mutableStateOf<CookieFailure?>(null) }
    var cookieLoginEnded by remember { mutableStateOf(false) }

    fun submitCookies(loginId: String, stepId: String, values: Map<String, String>) {
        if (busy) return
        busy = true
        scope.launch {
            var id = loginId
            var sid = stepId
            try {
                if (cookieLoginEnded) {
                    runCatching { api.loginCancel(loginId) }
                    val fresh = api.loginStart(network, flowId, reconnectAccountId)
                    current = fresh
                    cookieLoginEnded = false
                    id = fresh.loginId
                    sid = fresh.step?.stepId ?: stepId
                }
                val next = api.loginSubmit(id, sid, values)
                if (current?.done != true) current = next
                val p = when {
                    !next.repeated -> null
                    next.error.isNotBlank() -> LoginProblem(next.error, next.step?.instructions.orEmpty())
                    else -> LoginProblem(LoginProblem.NO_REASON, "The \"${next.step?.stepId}\" step came back unchanged after Continue.")
                }
                problem = p
                cookieFailure = p?.let { CookieFailure(it, next.fallback?.name.orEmpty()) }
            } catch (e: Exception) {
                e.rethrowCancellation()
                val c = current
                if (c != null && !c.done && c.loginId == id) {
                    val p = LoginProblem.of(e)
                    problem = p
                    cookieFailure = CookieFailure(p, c.fallback?.name.orEmpty())
                    // The core ends a login whose submit failed; a missing value is refused before
                    // that, but starting again is harmless either way.
                    cookieLoginEnded = true
                }
            }
            busy = false
        }
    }

    fun cancelAndLeave() {
        val id = current?.loginId
        scope.launch {
            if (id != null && current?.done != true) runCatching { api.loginCancel(id) }
            onDone()
        }
    }

    Scaffold(topBar = {
        TopAppBar(title = {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                NetworkIcon(network, 20)
                Text("${networkLabel(network)}: $flowName")
            }
        },
            navigationIcon = { TextButton(onClick = { cancelAndLeave() }) { Text("Cancel") } })
    }) { padding ->
        // A cookie step hosts a full-height web page, which cannot live inside a scrolling column.
        val webStep = current?.step?.type == "cookies" && current?.done != true && !ended
        val scroll = if (webStep) Modifier else Modifier.verticalScroll(rememberScrollState())
        Column(Modifier.padding(padding).fillMaxSize().then(scroll).padding(if (webStep) 8.dp else 16.dp)) {
            val resp = current
            val step = resp?.step
            problem?.let {
                LoginErrorBlock(it)
                Spacer(Modifier.height(8.dp))
            }
            if (slow && busy && problem == null) {
                Text("This is taking longer than usual. ${networkLabel(network)} may still answer.",
                    style = MaterialTheme.typography.bodySmall)
            }
            when {
                ended -> OutlinedButton(onClick = onDone) { Text("Back") }
                busy && resp == null -> CircularProgressIndicator()
                resp?.done == true -> {
                    Text("Logged in.", style = MaterialTheme.typography.titleMedium)
                    Text("Your chats will appear in the hub as they sync. The first sync can take a few minutes.")
                    Spacer(Modifier.height(12.dp))
                    Button(onClick = onDone) { Text("Done") }
                    if (fileImportNetwork(network) != null && resp.accountId.isNotBlank()) {
                        TextButton(onClick = {
                            onDone()
                            AppNavigation.request(NavRequest.Settings(SettingsSection.Accounts.key))
                        }) { Text("Open Accounts for import") }
                    }
                }
                step == null -> {}
                else -> {
                    // A cookie step's instructions are written for pasting cookies by hand; the web
                    // view shows its own hint instead (login-and-health.md).
                    if (step.instructions.isNotBlank() && step.type != "cookies") {
                        Text(step.instructions)
                        Spacer(Modifier.height(12.dp))
                    }
                    // The web view hides the step's instructions, so a network's warning is repeated
                    // above it (safety.md "Google Chat").
                    loginStepWarning(network, step.type)?.let {
                        Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
                        Spacer(Modifier.height(4.dp))
                    }
                    when (step.type) {
                        "user_input" -> UserInputStep(step, busy) { values -> submit(resp.loginId, step.stepId, values) }
                        "display_and_wait" -> {
                            val d = step.displayAndWait ?: DisplayAndWait()
                            // GitHub's device code is entered on GitHub's own page (github.md).
                            if (step.stepId == "most.github.device") GitHubDeviceButton()
                            DisplayStep(d, resp.qrPng)
                            if (d.canCancel) {
                                OutlinedButton(enabled = !goingBack, onClick = { goBack(resp.loginId, step.stepId) }) { Text("Back") }
                            }
                        }
                        "cookies" -> CookieLoginView((step.cookies ?: CookiesParams()).copy(desktop = resp.desktop, accountPicker = resp.accountPicker, networkId = network, networkLabel = networkLabel(network), messengerReconnect = resp.messengerReconnect), submitting = busy,
                            failure = cookieFailure,
                            onCookies = { cookies -> submitCookies(resp.loginId, step.stepId, cookies) }, onCancel = { cancelAndLeave() },
                            onRetry = { cookieFailure = null; problem = null },
                            onFallback = {
                                val f = resp.fallback
                                if (f != null) {
                                    val id = resp.loginId
                                    scope.launch {
                                        runCatching { api.loginCancel(id) }
                                        onSwitchFlow(f)
                                    }
                                }
                            })
                        else -> Text("This login step (${step.type}) is not supported in this app yet.")
                    }
                }
            }
        }
    }
}

@Composable
private fun UserInputStep(step: LoginStep, busy: Boolean, onSubmit: (Map<String, String>) -> Unit) {
    val fields = step.userInput?.fields.orEmpty()
    val values = remember(step.stepId) { mutableStateMapOf<String, String>().apply { fields.forEach { put(it.id, it.defaultValue) } } }
    for (f in fields) {
        if (f.type == "select" && f.options.isNotEmpty()) {
            SelectField(f, values[f.id].orEmpty()) { values[f.id] = it }
            continue
        }
        val keyboard = when (f.type) {
            "phone_number" -> KeyboardType.Phone
            "2fa_code" -> KeyboardType.Number
            "email" -> KeyboardType.Email
            "password" -> KeyboardType.Password
            "url", "domain" -> KeyboardType.Uri
            else -> KeyboardType.Text
        }
        OutlinedTextField(
            value = values[f.id].orEmpty(), onValueChange = { values[f.id] = it },
            label = { Text(f.name + if (f.optional) " (optional)" else "") },
            supportingText = if (f.description.isNotBlank()) ({ Text(f.description) }) else null,
            placeholder = if (f.type == "phone_number") ({ Text("+421 900 000 000") }) else null,
            singleLine = true,
            visualTransformation = if (f.type == "password") PasswordVisualTransformation() else VisualTransformation.None,
            keyboardOptions = KeyboardOptions(keyboardType = keyboard),
            modifier = Modifier.fillMaxWidth().padding(vertical = 4.dp),
        )
    }
    Spacer(Modifier.height(8.dp))
    // A required picker needs a choice before the step can go on.
    val missingChoice = fields.any { it.type == "select" && it.options.isNotEmpty() && !it.optional && values[it.id].isNullOrEmpty() }
    Button(enabled = !busy && !missingChoice, onClick = { onSubmit(values.toMap()) }) { Text(if (busy) "Working…" else "Continue") }
}

/** A bridgev2 "select" input field, shown as a picker of its options (login-and-health.md). */
@Composable
private fun SelectField(f: InputField, selected: String, onSelect: (String) -> Unit) {
    Column(Modifier.fillMaxWidth().padding(vertical = 4.dp).selectableGroup()) {
        Text(f.name + if (f.optional) " (optional)" else "", style = MaterialTheme.typography.titleSmall)
        if (f.description.isNotBlank()) Text(f.description, style = MaterialTheme.typography.bodySmall)
        for (option in f.options) {
            Row(
                Modifier.fillMaxWidth()
                    .selectable(selected = option == selected, onClick = { onSelect(option) }, role = Role.RadioButton)
                    .padding(vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                RadioButton(selected = option == selected, onClick = null)
                Text(option, modifier = Modifier.padding(start = 8.dp))
            }
        }
    }
}

/**
 * Google Chat's warning (chat-networks.md "Google Chat"): the session is the whole Google account's.
 * The same text as the core's, which its paste step carries in its instructions.
 */
const val GoogleChatAccountWarning = "Signing in gives mux the session of your whole Google account, not just Chat: " +
    "whoever holds these cookies can use your Gmail, Drive and everything else. mux keeps them only on this " +
    "device, in its secret store. Google may sign this session out, ask you to verify it's you, or lock the " +
    "account. If you have a secondary Google account, use that one."

/** A warning shown above a login step whose own instructions are hidden (the web view's), or null. */
fun loginStepWarning(network: String, stepType: String): String? =
    if (network == "googlechat" && stepType == "cookies") GoogleChatAccountWarning else null

/** Whether a QR step's code is a LINE link the LINE app may open (login-and-health.md). */
fun isLineAppLink(data: String): Boolean =
    data.startsWith("https://line.me/") || data.startsWith("line://")

@OptIn(ExperimentalEncodingApi::class)
@Composable
private fun DisplayStep(d: DisplayAndWait, qrPng: String) {
    val clipboard = LocalClipboardManager.current
    Column(horizontalAlignment = Alignment.CenterHorizontally, modifier = Modifier.fillMaxWidth()) {
        when (d.type) {
            "qr" -> {
                val bitmap = remember(qrPng) { if (qrPng.isBlank()) null else runCatching { decodeImage(Base64.decode(qrPng)) }.getOrNull() }
                if (bitmap != null) {
                    Image(bitmap, contentDescription = "QR code", modifier = Modifier.size(280.dp).background(Color.White).padding(8.dp))
                } else {
                    Text(d.data, fontFamily = FontFamily.Monospace)
                }
                Text("Scan it with the network's app on another device. The code refreshes by itself.",
                    style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 8.dp))
                // Telegram's QR is a tg://login link, which its app on this same device can open.
                if (d.data.startsWith("tg://")) {
                    val uriHandler = LocalUriHandler.current
                    Button(onClick = { runCatching { uriHandler.openUri(d.data) } }, modifier = Modifier.padding(top = 8.dp)) {
                        Text("Open in Telegram on this device")
                    }
                }
                // Discord's QR is a discord.com/ra/ link, which its app on this device may open.
                if (d.data.startsWith("https://discord.com/ra/")) {
                    val uriHandler = LocalUriHandler.current
                    Button(onClick = { runCatching { uriHandler.openUri(d.data) } }, modifier = Modifier.padding(top = 8.dp)) {
                        Text("Open in Discord on this device")
                    }
                }
                // LINE's QR is a line.me link; the phone that has LINE is often this one.
                if (isLineAppLink(d.data)) {
                    val uriHandler = LocalUriHandler.current
                    Button(onClick = { runCatching { uriHandler.openUri(d.data) } }, modifier = Modifier.padding(top = 8.dp)) {
                        Text("Open in LINE on this device")
                    }
                }
            }
            "code" -> {
                Text(d.data, fontSize = 34.sp, fontFamily = FontFamily.Monospace, fontWeight = FontWeight.Bold, letterSpacing = 3.sp)
                TextButton(onClick = { clipboard.setText(AnnotatedString(d.data)) }) { Text("Copy code") }
            }
            "emoji" -> Text(d.data, fontSize = 64.sp)
            else -> {}
        }
        Spacer(Modifier.height(16.dp))
        Text("Waiting…", style = MaterialTheme.typography.bodySmall)
        CircularProgressIndicator(Modifier.padding(8.dp))
    }
}

/** A login problem to show: a short message and the raw text behind it (login-and-health.md). */
data class LoginProblem(val message: String, val details: String = "") {
    companion object {
        const val NO_REASON = "That didn't work. The network didn't say why. Check the value and try again."

        fun of(e: Throwable) = LoginProblem(
            e.message?.takeIf { it.isNotBlank() } ?: "Something went wrong (${e::class.simpleName ?: "error"}).",
            e.toString(),
        )
    }
}

/**
 * Every login problem is shown (login-and-health.md "Login errors"): selectable and copyable, with
 * the raw text under Details.
 */
@Composable
fun LoginErrorBlock(p: LoginProblem) {
    var open by remember(p) { mutableStateOf(false) }
    val clipboard = LocalClipboardManager.current
    androidx.compose.material3.Card(
        colors = androidx.compose.material3.CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.errorContainer),
        modifier = Modifier.fillMaxWidth(),
    ) {
        Column(Modifier.padding(12.dp)) {
            androidx.compose.foundation.text.selection.SelectionContainer {
                Text(p.message, color = MaterialTheme.colorScheme.onErrorContainer)
            }
            if (open && p.details.isNotBlank()) {
                androidx.compose.foundation.text.selection.SelectionContainer {
                    Text(p.details, fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onErrorContainer, modifier = Modifier.padding(top = 6.dp))
                }
            }
            androidx.compose.foundation.layout.Row {
                if (p.details.isNotBlank() && p.details != p.message) {
                    TextButton(onClick = { open = !open }) { Text(if (open) "Hide details" else "Details") }
                }
                TextButton(onClick = {
                    clipboard.setText(AnnotatedString(listOf(p.message, p.details).filter { it.isNotBlank() }.distinct().joinToString("\n\n")))
                }) { Text("Copy") }
            }
        }
    }
}
