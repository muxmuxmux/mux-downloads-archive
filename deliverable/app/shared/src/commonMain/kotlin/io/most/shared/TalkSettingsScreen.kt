package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Slider
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** Settings → Talk mode (talk-mode.md "Talk settings"). */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun TalkSettingsScreen(api: Api, onBack: () -> Unit, onMyVoice: () -> Unit) {
    val st = api.itemTextState
    LaunchedEffect(Unit) { st.loadGlobal() }
    val t = TalkSettings.from(st.globalPrefs)
    val ownerId = rememberMuxVoiceOwner(api, VoiceCloning.engine.available)
    val scope = rememberCoroutineScope()
    var muxVoiceError by remember { mutableStateOf<String?>(null) }
    val output = rememberTalkOutput()
    LaunchedEffect(Unit) { MuxVoices.refresh() }
    var voices by remember { mutableStateOf<List<TalkVoice>>(emptyList()) }
    // The engine binds asynchronously; ask again until it lists its voices.
    LaunchedEffect(output) {
        repeat(20) {
            val listed = output.voices()
            if (listed.isNotEmpty()) { voices = listed; return@LaunchedEffect }
            delay(250)
        }
    }
    fun set(key: String, value: String) = st.setGlobal(key, value)

    Scaffold(topBar = {
        TopAppBar(title = { Text("Talk mode") }, navigationIcon = { BackIconButton(onBack) })
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Text("Hold to talk in any chat and hear replies read aloud. Speech is recognized and read on this device.",
                style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)

            Section("Floating mux button")
            Choices(t.floating, listOf(FloatingMux.Off to "Off", FloatingMux.Chat to "Chat button: opens the mux chat",
                FloatingMux.Talk to "Talk button: opens the mux chat in Talk mode")) { set(TalkSettings.FLOATING, it.name) }

            Section("Voice")
            if (!output.available && voices.isEmpty() && MuxVoices.state == MuxVoicesState.Unavailable) {
                Text("No text-to-speech voice is available on this device.", style = MaterialTheme.typography.bodySmall)
            } else {
                val preview = { id: String -> output.stop(); output.speak("This is how replies will sound.", id, t.rate, t.pitch) }
                // The mux voices first, then System voice and the installed system voices by language.
                TalkVoiceChoices(t.voice, voices, onPick = { set(TalkSettings.VOICE, it) }, onPreview = preview)
                ScaleSlider("Speed", t.rate) { set(TalkSettings.RATE, it.toString()) }
                ScaleSlider("Pitch", t.pitch) { set(TalkSettings.PITCH, it.toString()) }
                if (resolveTalkVoice(t.voice, MuxVoices.installed).mux) {
                    Text("mux voices take Speed but not Pitch.", style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }

            Section("Press to talk")
            Choices(t.press, listOf(TalkPress.Hold to "Hold to talk, release to send", TalkPress.Tap to "Tap to start, tap again to send")) {
                set(TalkSettings.PRESS, it.name)
            }

            Section("A press sends")
            Choices(t.sends, listOf(TalkSends.Text to "The transcribed text", TalkSends.Voice to "A voice note, where the chat takes one",
                TalkSends.Both to "Both")) { set(TalkSettings.SENDS, it.name) }

            Section("Reading aloud")
            Toggle("Read incoming messages aloud", "Only messages that arrive while Talk mode is on.", t.readAloud) {
                set(TalkSettings.READ, if (it) "on" else "off")
            }
            Toggle("Say who is speaking in groups", "\"Alice says: …\"", t.sayNames) { set(TalkSettings.NAMES, if (it) "on" else "off") }
            Text("mux assistant replies", style = MaterialTheme.typography.labelLarge)
            Choices(t.muxSpeech, listOf(TalkMuxSpeech.Stream to "As it streams, sentence by sentence", TalkMuxSpeech.Complete to "When it is complete")) {
                set(TalkSettings.MUX, it.name)
            }
            // mux's voice (talk-mode.md "Your own voice for mux"): only the user's own synthetic voice can be offered.
            Text("mux's voice", style = MaterialTheme.typography.labelLarge)
            val savedVoice = VoiceCloning.engine.voices().firstOrNull { it.self && it.personId == ownerId }
            val ownVoice = savedVoice?.takeIf { it.active }
            Choices(t.muxVoice, buildList {
                add("" to "Same as Talk voice")
                add(TalkSettings.SYSTEM_VOICE to "System voice")
                if (MuxVoices.installed) MuxVoiceList.forEach { add(it.id to it.name) }
                voices.forEach { add(it.id to it.label) }
                if (ownVoice != null || t.muxVoice == TalkSettings.MUX_VOICE_SELF) {
                    add(TalkSettings.MUX_VOICE_SELF to if (ownVoice != null) "My voice (synthetic)" else "My voice (not built or turned off)")
                }
            }) { choice ->
                scope.launch {
                    try {
                        st.saveMuxVoice(choice)
                        muxVoiceError = null
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        muxVoiceError = "Couldn't save mux's voice. Try again."
                    }
                }
            }
            muxVoiceError?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            if (VoiceCloning.engine.available) {
                TextButton(onClick = onMyVoice) {
                    Text(if (savedVoice == null) "Set up my voice" else "Manage my voice")
                }
            }

            Section("Screen and battery")
            Toggle("Keep the screen on", "While Talk mode is on in the foreground.", t.keepScreenOn) { set(TalkSettings.SCREEN, if (it) "on" else "off") }
            Text("Leave Talk mode after", style = MaterialTheme.typography.labelLarge)
            Choices(t.idleMinutes, TalkSettings.idleChoices.map { it to if (it == 0) "Never" else "$it minutes idle" }) {
                set(TalkSettings.IDLE, it.toString())
            }
            if (VoiceCloning.engine.available) {
                Section("Friends' voices")
                FriendsVoicesSettings(t.clonedVoices) { enabled ->
                    scope.launch {
                        try { st.saveFriendsVoices(enabled) }
                        catch (e: Exception) { e.rethrowCancellation(); muxVoiceError = "Couldn't save the voice setting. Try again." }
                    }
                }
            }
            if (platformCapabilities.deviceSources) {
                Toggle("Headset button as talk button", "Play/pause on a wired or Bluetooth headset starts and sends, like Tap to talk.", t.headset) {
                    set(TalkSettings.HEADSET, if (it) "on" else "off")
                }
            }
        }
    }
}

/** Settings → Talk mode → Friends' voices (talk-mode.md "The voice clone model"). */
@Composable
private fun FriendsVoicesSettings(on: Boolean, onChange: (Boolean) -> Unit) {
    val engine = VoiceCloning.engine
    val scope = androidx.compose.runtime.rememberCoroutineScope()
    var installed by remember { mutableStateOf(engine.modelInstalled()) }
    var received by remember { mutableStateOf(-1L) }
    var error by remember { mutableStateOf<String?>(null) }
    var count by remember { mutableStateOf(engine.voices().size) }
    var confirming by remember { mutableStateOf(false) }
    Text("Talk mode can read a person's messages in a synthetic copy of their voice, built on this device from their " +
        "voice notes with their permission. Open a contact's ⋮ menu → Voice clone.", style = MaterialTheme.typography.bodySmall)
    Toggle("Read people in their own voices", "Only their own English messages, labelled as a synthetic voice.", on, onChange)
    Text(if (installed) "Voice clone model installed · ${formatSize(VoiceCloneModel.sizeBytes)}"
        else "Voice clone model · ${formatSize(VoiceCloneModel.sizeBytes)}", style = MaterialTheme.typography.labelLarge)
    Text(VoiceCloneModel.CREDIT, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
    when {
        received >= 0 -> Text("Downloading… ${formatSize(received)} of ${formatSize(VoiceCloneModel.sizeBytes)}")
        installed -> TextButton(onClick = { engine.deleteModel(); installed = engine.modelInstalled() }) { Text("Delete model") }
        else -> TextButton(onClick = {
            received = 0; error = null
            scope.launch {
                try { engine.download { received = it }; installed = engine.modelInstalled() } catch (e: Exception) {
                    e.rethrowCancellation(); error = voiceCloneProblem(e, "The download failed. Try again.")
                } finally { received = -1 }
            }
        }) { Text("Get the model") }
    }
    error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
    if (count > 0) TextButton(onClick = { confirming = true }) { Text("Delete all synthetic voices ($count)") }
    if (confirming) {
        androidx.compose.material3.AlertDialog(onDismissRequest = { confirming = false },
            title = { Text("Delete all synthetic voices?") },
            text = { Text("Deletes every voice, its processed audio and the samples recorded in mux. The chats' voice notes stay.") },
            confirmButton = { TextButton(onClick = { confirming = false; engine.deleteAllVoices(); count = 0 }) { Text("Delete") } },
            dismissButton = { TextButton(onClick = { confirming = false }) { Text("Cancel") } })
    }
}

@Composable
private fun Section(title: String) = Text(title, style = MaterialTheme.typography.titleMedium, modifier = Modifier.padding(top = 8.dp))

@Composable
private fun <T> Choices(selected: T, options: List<Pair<T, String>>, onPick: (T) -> Unit) {
    for ((value, label) in options) {
        Row(Modifier.fillMaxWidth().clickable { onPick(value) }, verticalAlignment = Alignment.CenterVertically) {
            RadioButton(selected = selected == value, onClick = { onPick(value) })
            Text(label)
        }
    }
}

@Composable
private fun Toggle(title: String, detail: String, checked: Boolean, onChange: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Text(title)
            Text(detail, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Switch(checked = checked, onCheckedChange = onChange)
    }
}


@Composable
private fun ScaleSlider(label: String, value: Float, onDone: (Float) -> Unit) {
    var v by remember(value) { mutableStateOf(value) }
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text("$label ${(kotlin.math.round(v * 10) / 10)}×", Modifier.padding(end = 8.dp))
        Slider(value = v, onValueChange = { v = it }, valueRange = 0.5f..2f, steps = 14,
            onValueChangeFinished = { onDone((kotlin.math.round(v * 10) / 10)) }, modifier = Modifier.weight(1f))
    }
}
