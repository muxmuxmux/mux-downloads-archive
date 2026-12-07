package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

/** The saved ChatGPT sign-in of a mux assistant account (core-api.md "mux assistant ChatGPT sign-in"). */
@Serializable
data class ChatGptStatus(
    @SerialName("signed_in") val signedIn: Boolean = false,
    @SerialName("needs_sign_in") val needsSignIn: Boolean = false,
    val email: String = "",
    val plan: String = "",
    val pending: Boolean = false,
)

@Serializable
data class ChatGptBegin(
    @SerialName("authorize_url") val authorizeUrl: String,
    @SerialName("redirect_uri") val redirectUri: String = "",
)

/** How a sign-in attempt ended: signed_in, cancelled, timeout, denied or failed. */
@Serializable
data class ChatGptOutcome(
    val outcome: String,
    val email: String = "",
    val plan: String = "",
    val code: String = "",
    val message: String = "",
)

@Serializable
data class ChatGptSignOut(val revoked: Boolean = false)

private fun accountParams(accountId: String) = buildJsonObject { put("account_id", accountId) }

suspend fun Api.chatGptStatus(accountId: String): ChatGptStatus = client.request("muxai.chatgpt.status", accountParams(accountId))
suspend fun Api.chatGptBegin(accountId: String): ChatGptBegin = client.request("muxai.chatgpt.begin", accountParams(accountId))
suspend fun Api.chatGptWait(accountId: String): ChatGptOutcome = client.request("muxai.chatgpt.wait", accountParams(accountId))
suspend fun Api.chatGptCancel(accountId: String) { client.call("muxai.chatgpt.cancel", accountParams(accountId)) }
suspend fun Api.chatGptSignOut(accountId: String): ChatGptSignOut = client.request("muxai.chatgpt.sign_out", accountParams(accountId))

private sealed interface ChatGptUi {
    data object Loading : ChatGptUi
    data class Idle(val status: ChatGptStatus, val note: String? = null) : ChatGptUi
    data object Waiting : ChatGptUi
    data object SigningOut : ChatGptUi
}

/**
 * The "Sign in with ChatGPT" step of a mux assistant account's setup (mux-ai.md "ChatGPT sign-in"). It opens
 * OpenAI's sign-in in a Custom Tab on Android and the default browser on the Mac, never a WebView,
 * and waits for Core's loopback listener. The mux assistant setup screen hosts it: [onDone] gets true once
 * the account is signed in and saved, and false after a sign-out. A cancel or failure stays here, so
 * the user can try again.
 */
@Composable
fun ChatGPTSignIn(
    api: Api,
    accountId: String,
    onDone: (Boolean) -> Unit,
    modifier: Modifier = Modifier,
) {
    val links = rememberLinkPlatform()
    val scope = rememberCoroutineScope()
    var ui by remember(accountId) { mutableStateOf<ChatGptUi>(ChatGptUi.Loading) }

    suspend fun reload(note: String? = null) {
        ui = ChatGptUi.Idle(runCatching { api.chatGptStatus(accountId) }.getOrDefault(ChatGptStatus()), note)
    }
    LaunchedEffect(accountId) {
        reload()
        api.client.events.collect {
            if (it.type() == "muxai.chatgpt.changed" && (it["account_id"] as? JsonPrimitive)?.content == accountId &&
                ui !is ChatGptUi.Waiting && ui !is ChatGptUi.SigningOut
            ) reload()
        }
    }
    // Leaving the screen ends an unfinished attempt, so the listener never outlives the setup.
    DisposableEffect(accountId) {
        onDispose {
            // The composition's scope is already cancelled here, so the cancel runs on its own.
            if (ui is ChatGptUi.Waiting) CoroutineScope(Dispatchers.Default).launch { runCatching { api.chatGptCancel(accountId) } }
        }
    }

    fun start() = scope.launch {
        val begun = try {
            api.chatGptBegin(accountId)
        } catch (e: CoreError) {
            reload(e.message); return@launch
        }
        ui = ChatGptUi.Waiting
        links.open(begun.authorizeUrl, LinkOpenHow.InAppBrowser, inAppBrowser = true)?.let { problem ->
            runCatching { api.chatGptCancel(accountId) }
            reload(problem); return@launch
        }
        val out = try {
            api.chatGptWait(accountId)
        } catch (e: CoreError) {
            ChatGptOutcome("failed", message = e.message ?: "")
        }
        val note = when (out.outcome) {
            "signed_in" -> null
            "cancelled" -> "Sign-in cancelled."
            "timeout" -> "Sign-in timed out. Try again."
            "denied" -> out.message.ifBlank { "ChatGPT did not allow the sign-in." } +
                " You can use an OpenAI API key instead."
            else -> out.message.ifBlank { "Sign-in did not finish. Try again." }
        }
        reload(note)
        if (out.outcome == "signed_in") onDone(true)
    }

    fun signOut() = scope.launch {
        ui = ChatGptUi.SigningOut
        val note = try {
            if (api.chatGptSignOut(accountId).revoked) null
            else "Removed from this device. OpenAI did not confirm the revocation; you can also disconnect mux in ChatGPT's settings."
        } catch (e: CoreError) {
            e.message
        }
        reload(note)
        onDone(false)
    }

    Column(modifier.fillMaxWidth().padding(vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        when (val s = ui) {
            ChatGptUi.Loading -> CircularProgressIndicator()
            ChatGptUi.Waiting -> {
                Text("Finish signing in to ChatGPT in the browser, then return to mux.")
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    CircularProgressIndicator()
                    TextButton(onClick = { scope.launch { runCatching { api.chatGptCancel(accountId) } } }) { Text("Cancel") }
                }
            }
            ChatGptUi.SigningOut -> CircularProgressIndicator()
            is ChatGptUi.Idle -> {
                val st = s.status
                when {
                    st.signedIn -> {
                        Text(listOf("Signed in with ChatGPT", st.email, st.plan.replaceFirstChar { it.uppercase() })
                            .filter { it.isNotBlank() }.joinToString(" · "))
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            OutlinedButton(onClick = { start() }) { Text("Sign in again") }
                            TextButton(onClick = { signOut() }) { Text("Sign out") }
                        }
                    }
                    st.needsSignIn -> {
                        Text("Your ChatGPT sign-in expired.", color = MaterialTheme.colorScheme.error)
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            Button(onClick = { start() }) { Text("Sign in again") }
                            TextButton(onClick = { signOut() }) { Text("Remove") }
                        }
                    }
                    else -> {
                        Text("Use your ChatGPT plan for the mux assistant. OpenAI's sign-in opens in your browser.")
                        Button(onClick = { start() }) { Text("Sign in with ChatGPT") }
                    }
                }
                s.note?.let { Text(it, style = MaterialTheme.typography.bodySmall) }
            }
        }
    }
}
