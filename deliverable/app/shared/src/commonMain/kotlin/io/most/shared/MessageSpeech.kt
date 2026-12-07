package io.most.shared

import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.material3.Button
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.PointerType
import androidx.compose.ui.input.pointer.isSecondaryPressed
import androidx.compose.ui.input.pointer.pointerInput
import kotlinx.coroutines.launch

internal data class MessageSpeech(val text: String, val mux: Boolean, val senderIdentity: Long? = null)

internal fun messageSpeech(item: Item): MessageSpeech? {
    if (item.redacted || item.kind != "message" || item.systemLine() != null || item.poll != null) return null
    item.muxAI()?.let { mux ->
        return when (mux.kind) {
            "assistant" -> muxMessageSpeech(mux.text.ifBlank { item.summary })
            "user" -> plainMessageSpeech(item.summary, null)
            else -> null
        }
    }
    val media = item.isPicture() || item.isVideo() || item.geoPoint() != null ||
        item.msgType() in setOf("m.audio", "m.file", "m.location") || item.isEventFile() || isVoiceNote(item)
    return plainMessageSpeech(if (media) item.caption() else item.summary, item.senderIdentityId.takeUnless { item.fromMe || item.isCard() })
}

private fun plainMessageSpeech(text: String, sender: Long?): MessageSpeech? =
    markdownPlainText(text, MdFlavor.Assistant).trim().takeIf(String::isNotEmpty)?.let { MessageSpeech(it, mux = false, senderIdentity = sender) }

internal fun muxMessageSpeech(markdown: String): MessageSpeech? =
    markdownPlainText(markdown, MdFlavor.Assistant).trim().takeIf(String::isNotEmpty)?.let { MessageSpeech(it, mux = true) }

/** Limit each utterance below the Android TTS cap, preserving every UTF-16 code unit. */
internal fun messageSpeechChunks(text: String, max: Int = 3000): List<String> = buildList {
    require(max >= 2)
    var start = 0
    while (start < text.length) {
        var end = minOf(start + max, text.length)
        if (end < text.length) {
            val space = text.lastIndexOf(' ', end - 1)
            if (space > start + max / 2) end = space + 1
            else if (text[end - 1].isHighSurrogate()) end--
        }
        add(text.substring(start, end))
        start = end
    }
}

internal class MessageSpeechState {
    // Identity distinguishes two consecutive requests for the same bubble.
    class Request(val message: MessageSpeech, val profileId: String?)
    var request by mutableStateOf<Request?>(null)
        private set
    internal var talkOutput by mutableStateOf<SpeechOutput?>(null)
    var stopTalk: (() -> Unit)? = null
    var stopStandalone: (() -> Unit)? = null

    fun play(message: MessageSpeech, profileId: String?) {
        (stopTalk ?: stopStandalone)?.invoke()
        request = Request(message, profileId)
    }

    fun stop() {
        if (request != null) (stopTalk ?: stopStandalone)?.invoke()
        request = null
    }

    fun completed(request: Request) {
        if (this.request === request) this.request = null
    }
}

internal val LocalMessageSpeech = staticCompositionLocalOf<MessageSpeechState?> { null }

/** Secondary mouse click opens the same menu as a touch long-press. */
internal fun Modifier.messageContextClick(open: () -> Unit): Modifier = pointerInput(open) {
    awaitEachGesture {
        val event = awaitPointerEvent(PointerEventPass.Initial)
        val press = event.changes.firstOrNull { it.type == PointerType.Mouse && it.pressed && !it.previousPressed }
        if (press != null && event.buttons.isSecondaryPressed) {
            press.consume()
            open()
        }
    }
}

@Composable
internal fun BoxScope.MessageSpeechPlayback(api: Api, state: MessageSpeechState, profileId: String?) {
    val request = state.request ?: return
    var synthetic by remember(request) { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val engine = VoiceCloning.engine
    val output = state.talkOutput ?: run {
        val system = rememberTalkOutput()
        val standalone = remember(system, scope) {
            TalkVoiceRouter(system, engine, scope, identify = { LanguageTools.translation.identify(it) })
        }
        DisposableEffect(state, standalone) {
            val stop = standalone::stop
            state.stopStandalone = stop
            onDispose {
                if (state.stopStandalone === stop) state.stopStandalone = null
                stop()
                engine.release()
            }
        }
        standalone
    }
    OnAppBackground(state::stop)
    LaunchedEffect(api, output, request, profileId) {
        output.stop()
        if (request.profileId != profileId) {
            state.completed(request)
            return@LaunchedEffect
        }
        val prefs = api.itemTextState.globalPrefs ?: try { api.prefs() }
            catch (e: Exception) { e.rethrowCancellation(); emptyMap() }
        fun settings() = TalkSettings.from(api.itemTextState.globalPrefs ?: prefs)
        val msg = request.message
        val owner = if (msg.mux && engine.available) try { api.primarySelfPersonId() }
            catch (e: Exception) { e.rethrowCancellation(); null } else null
        queueMessageSpeech(msg, output, ::settings, engine::voices, owner, onStart = { clone ->
            synthetic = clone?.let { if (it.self) "You" else it.name }
        }) {
            scope.launch { state.completed(request) }
        }
    }
    Button(onClick = state::stop, modifier = Modifier.align(Alignment.TopCenter)) { Text(synthetic?.let { "Stop speaking · Synthetic voice · $it" } ?: "Stop speaking") }
}

internal fun queueMessageSpeech(
    message: MessageSpeech,
    output: SpeechOutput,
    settings: () -> TalkSettings,
    voices: () -> List<PersonVoice>,
    owner: Long?,
    onStart: (PersonVoice?) -> Unit = {},
    onDone: () -> Unit,
) {
    val initial = settings()
    val chunks = messageSpeechChunks(message.text)
    for ((index, text) in chunks.withIndex()) {
        val done: () -> Unit = if (index == chunks.lastIndex) onDone else ({})
        output.speakResolved(text, {
            if (message.mux) muxTalkVoice(settings(), voices, owner)
            else contactTalkVoice(settings(), voices, message.senderIdentity)
        }, initial.rate, initial.pitch, onStart = onStart, onDone = done)
    }
}

@Composable
internal fun SpeakMessageMenuItem(message: MessageSpeech?, close: () -> Unit) {
    val state = LocalMessageSpeech.current ?: return
    val profile = LocalProfiles.current?.scopeId
    if (message != null) {
        DropdownMenuItem(text = { Text("Speak aloud") }, onClick = {
            close()
            state.play(message, profile)
        })
    }
}
