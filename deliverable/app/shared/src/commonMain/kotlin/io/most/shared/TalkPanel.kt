package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.waitForUpOrCancellation
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/**
 * The talk area (talk-mode.md "The talk area"): the whole composer as one hold-to-talk button,
 * with replies read aloud. [sendVoice] sends a voice note and returns an error or null; text goes
 * through the composer's own Send ([host]), or [sendText] where there is no composer draft.
 */
@Composable
internal fun TalkPanel(
    api: Api,
    conversationId: Long?,
    group: Boolean,
    mux: Boolean,
    recorder: VoiceRecorder,
    host: ComposerVoiceHost?,
    sendability: VoiceSendability,
    voiceLimitMs: Long?,
    sendVoice: suspend (PickedFile) -> String?,
    sendText: suspend (String) -> String?,
    onExit: () -> Unit,
    onSettings: () -> Unit,
) {
    HoldAppBusy("Talk")
    val st = api.itemTextState
    LaunchedEffect(Unit) {
        st.loadGlobal()
        MuxVoices.refresh()
    }
    LaunchedEffect(st.activeModel) {
        st.liveTranscriber.warmUp()
    }
    // The model stays loaded while Talk mode is open, and for a while after.
    DisposableEffect(Unit) {
        SpeechResidency.hold()
        onDispose { SpeechResidency.release() }
    }
    val settings = TalkSettings.from(st.globalPrefs)
    val spokenVoice = if (mux) settings.muxVoice.ifBlank { settings.voice } else settings.voice
    LaunchedEffect(spokenVoice, MuxVoices.installed) {
        val selection = resolveTalkVoice(spokenVoice, MuxVoices.installed)
        if (selection.mux) MuxVoices.platform?.warmUp(selection.voice)
    }
    val current by rememberUpdatedState(settings)
    val ownerId by rememberUpdatedState(rememberMuxVoiceOwner(api, mux && VoiceCloning.engine.available))
    val scope = rememberCoroutineScope()
    // The mux voices or the system voices, by the Talk voice setting (talk-mode.md "mux voices").
    val systemOutput = rememberTalkOutput()
    // One queue for those and friends' synthetic voices (talk-mode.md "Reading in a cloned voice").
    val output = remember(systemOutput) {
        TalkVoiceRouter(systemOutput, VoiceCloning.engine, scope, identify = { LanguageTools.translation.identify(it) })
    }
    var synthetic by remember { mutableStateOf<String?>(null) }
    var session by remember { mutableStateOf<VoiceSession?>(null) }
    var splice by remember { mutableStateOf<DraftSplice?>(null) }
    var busy by remember { mutableStateOf(false) }
    var finalizing by remember { mutableStateOf(false) }
    var cancelled by remember { mutableStateOf(false) }
    var recordingMode by remember { mutableStateOf(settings.sends) }
    var speaking by remember { mutableStateOf(false) }
    var notice by remember { mutableStateOf<String?>(null) }
    var model by remember { mutableStateOf(false) }
    // A release that failed at some stage: its reason, and the session kept for Retry (talk-mode.md).
    var failed by remember { mutableStateOf<TalkFailure?>(null) }
    var lastActivity by remember { mutableLongStateOf(nowMillis()) }
    val exit by rememberUpdatedState(onExit)
    val reader = remember(conversationId, mux, group, output) {
        conversationId?.let { id ->
            TalkReader(output, id, group, mux, nowMillis(), settings = { current },
                onSpeaking = { speaking = it; lastActivity = nowMillis() },
                onNotice = { notice = it },
                voices = { VoiceCloning.engine.voices() },
                ownerId = { ownerId },
                onSynthetic = { synthetic = it })
        }
    }

    val manualSpeech = LocalMessageSpeech.current
    DisposableEffect(reader, output, manualSpeech) {
        val stop: () -> Unit = { reader?.stop() ?: output.stop() }
        manualSpeech?.stop()
        manualSpeech?.talkOutput = output
        manualSpeech?.stopTalk = stop
        onDispose {
            if (manualSpeech?.stopTalk === stop) {
                manualSpeech.stop()
                manualSpeech.stopTalk = null
                manualSpeech.talkOutput = null
            }
        }
    }

    // Replies read aloud while Talk mode is on; only what arrives from now on.
    LaunchedEffect(reader) {
        val r = reader ?: return@LaunchedEffect
        api.client.events.collect { if (manualSpeech?.request == null) r.onEvent(it) }
    }
    DisposableEffect(reader) { onDispose { reader?.stop() ?: output.stop() } }
    // The synthesis model holds a few hundred megabytes; it is loaded again on the next use.
    DisposableEffect(Unit) { onDispose { VoiceCloning.engine.release() } }

    // Leaves after the chosen idle time (talk-mode.md "Entering and leaving").
    LaunchedEffect(settings.idleMinutes) {
        while (true) {
            delay(15_000)
            val idle = current.idleMinutes
            val active = session != null || speaking || busy
            if (active) lastActivity = nowMillis()
            else if (idle > 0 && nowMillis() - lastActivity >= idle * 60_000L) exit()
        }
    }
    KeepScreenOn(settings.keepScreenOn)
    PlatformBackHandler(enabled = true) { exit() }
    OnAppBackground { exit() }
    DisposableEffect(Unit) {
        onDispose {
            session?.let { s -> s.close() }
            failed?.session?.close()
        }
    }

    val listening = session?.takeIf { it.phase != VoicePhase.Closed }
    LaunchedEffect(listening) {
        val s = listening ?: return@LaunchedEffect
        var n = 0
        while (s.phase == VoicePhase.Recording || s.phase == VoicePhase.Starting) {
            s.tick()
            if (++n % 20 == 0) s.transcribeIfDue()
            delay(100)
        }
    }

    fun start() {
        if (busy || session != null) return
        // A new press gives up a failed release.
        failed?.let { it.session.close(); failed = null }
        reader?.stop()
        output.stop()
        notice = null
        lastActivity = nowMillis()
        recordingMode = current.sends
        val format = (sendability as? VoiceSendability.Yes)?.format.takeUnless { recordingMode == TalkSends.Text }
        val s = VoiceSession(recorder, sendability, Long.MAX_VALUE, st.liveTranscriber, scope,
            talk = true, captureFormat = format)
        splice = host?.let { DraftSplice(it.draft(), it.cursor()) }
        session = s
        s.start()
        if (s.phase == VoicePhase.Closed) {
            notice = s.error
            session = null
            splice = null
        }
    }

    fun cancel(reason: String?) {
        val s = session ?: return
        s.close()
        session = null
        splice = null
        notice = reason
    }

    fun textSender(draft: DraftSplice?): suspend (String) -> String? = { text ->
        val submit = host?.submitTalk
        if (submit != null && draft != null) {
            val base = draft.before + draft.after
            submit(draft.compose(text), base)
        } else sendText(text)
    }

    /** Runs one release, or a Retry of a failed one, and settles the talk area either way. */
    fun settle(s: VoiceSession, run: suspend (TalkSender) -> TalkSendResult) {
        busy = true
        cancelled = false
        lastActivity = nowMillis()
        scope.launch {
            var keep = false
            try {
                val result = run(TalkSender(sendVoice, textSender(splice)))
                val outcome = if (cancelled) TalkSendResult("Transcription cancelled", TalkRetry(null, null)) else result
                notice = outcome.notice
                if (outcome.retry != null) {
                    keep = true
                    failed = TalkFailure(s, outcome.notice ?: "Sending failed", outcome.retry)
                } else failed = null
            } catch (e: Exception) {
                e.rethrowCancellation()
                notice = e.message ?: "Sending failed"
                keep = true
                failed = TalkFailure(s, notice!!, TalkRetry(null, null))
            } finally {
                if (!keep) {
                    s.close()
                    if (failed?.session === s) failed = null
                }
                if (session === s) session = null
                if (!keep) splice = null
                busy = false
                finalizing = false
                lastActivity = nowMillis()
            }
        }
    }

    fun finish(s: VoiceSession) {
        finalizing = true
        settle(s) { sender ->
            sendTalkRecording(s, recordingMode, voiceLimitMs, sender) {
                finalizing = false
                !cancelled
            }
        }
    }

    // A release (or the second tap) sends; nothing else does (talk-mode.md "What a press sends").
    fun release() {
        val s = session ?: return
        if (busy) return
        if (s.phase == VoicePhase.Starting) return cancel(null)
        if (current.press == TalkPress.Hold && s.elapsedMs < 500 && recorder.elapsedMs < 500 && s.captureError == null) {
            return cancel("Hold to talk")
        }
        finish(s)
    }

    fun retry() {
        val f = failed ?: return
        if (f.retry.voice == null && f.retry.text == null) finish(f.session)
        else settle(f.session) { sender -> sender.retry(f.retry) }
    }

    fun discard() {
        val f = failed ?: return
        failed = null
        f.session.close()
        splice = null
        notice = null
    }

    fun toggle() { if (session == null) start() else release() }

    HeadsetTalkButton(settings.headset) { toggle() }
    // The gesture detector outlives recompositions; it calls the latest handlers.
    val onDown by rememberUpdatedState<() -> Unit>({ start() })
    val onUp by rememberUpdatedState<() -> Unit>({ release() })
    val onCancel by rememberUpdatedState<() -> Unit>({ if (!busy) cancel("Cancelled") })
    val onTap by rememberUpdatedState<() -> Unit>({ toggle() })

    val colors = MaterialTheme.colorScheme
    val active = listening != null
    Column(Modifier.fillMaxWidth().padding(horizontal = 4.dp, vertical = 2.dp)) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            IconButton(onClick = { exit() }, modifier = Modifier.size(40.dp)) {
                Icon(Glyphs.Talk, contentDescription = "Leave Talk mode", modifier = Modifier.size(22.dp), tint = colors.primary)
            }
            Text("Talk mode", style = MaterialTheme.typography.labelLarge, modifier = Modifier.weight(1f))
            if (speaking) TextButton(onClick = { reader?.stop() ?: output.stop() }) { Text("Stop speaking") }
            TextButton(onClick = onSettings) { Text("Talk settings") }
        }
        val settling = session ?: failed?.session
        if (busy && finalizing && settling != null) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text("${formatVoiceDuration(settling.transcribedMs)} of ${formatVoiceDuration(settling.elapsedMs)} transcribed",
                    Modifier.weight(1f), style = MaterialTheme.typography.bodySmall)
                TextButton(onClick = {
                    cancelled = true
                    settling.cancelTranscription()
                }) { Text("Cancel") }
            }
        }
        val label = when {
            busy && settling?.waitingForModel == true -> "Preparing speech model…"
            busy && finalizing -> "Finishing transcript…"
            busy -> "Sending…"
            active && listening?.phase == VoicePhase.Starting -> "Starting…"
            active && listening?.captureError != null -> listening?.captureError ?: "Recording failed"
            active -> if (settings.press == TalkPress.Hold) "Listening… release to send" else "Listening… tap to send"
            speaking -> synthetic?.let { "Speaking… · Synthetic voice · $it" } ?: "Speaking…"
            // Pressing works while the model loads; the transcript follows once it's ready.
            st.liveTranscriber.loading -> if (settings.press == TalkPress.Hold) "Loading speech… hold to talk" else "Loading speech… tap to talk"
            settings.press == TalkPress.Hold -> "Hold to talk"
            else -> "Tap to talk"
        }
        Box(
            Modifier.fillMaxWidth().heightIn(min = 140.dp).clip(RoundedCornerShape(28.dp))
                .background(if (active) colors.primaryContainer else colors.surfaceVariant)
                .semantics { role = Role.Button; contentDescription = label }
                .pointerInput(settings.press) {
                    awaitEachGesture {
                        val down = awaitFirstDown()
                        if (settings.press == TalkPress.Hold) {
                            onDown()
                            val up = waitForUpOrCancellation()
                            // Lifting outside the button, or a cancelled gesture, sends nothing.
                            if (up == null || up.position.x !in 0f..size.width.toFloat() || up.position.y !in 0f..size.height.toFloat()) {
                                onCancel()
                            } else onUp()
                        } else {
                            down.consume()
                            if (waitForUpOrCancellation() != null) onTap()
                        }
                    }
                },
            contentAlignment = Alignment.Center,
        ) {
            Column(Modifier.padding(16.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                Icon(if (active) Glyphs.Mic else Glyphs.Talk, contentDescription = null, modifier = Modifier.size(36.dp),
                    tint = if (active) colors.onPrimaryContainer else colors.onSurfaceVariant)
                Spacer(Modifier.height(6.dp))
                Text(label, style = MaterialTheme.typography.titleMedium, textAlign = TextAlign.Center)
                listening?.let { s ->
                    Spacer(Modifier.height(6.dp))
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.Center) {
                        Text(formatVoiceDuration(s.elapsedMs), style = MaterialTheme.typography.labelMedium)
                        Spacer(Modifier.width(8.dp))
                        LevelBars(s.levels, colors.onPrimaryContainer, Modifier.width(160.dp).height(20.dp))
                    }
                    if (s.transcript.isNotBlank()) Text(s.transcript.takeLast(600), maxLines = 3, overflow = TextOverflow.Ellipsis,
                        style = MaterialTheme.typography.bodyMedium, textAlign = TextAlign.Center, modifier = Modifier.padding(top = 6.dp))
                }
            }
        }
        // The mux voices, offered once until answered (talk-mode.md "mux voices").
        val offerAnswered = st.globalPrefs?.get(TalkSettings.VOICES_OFFER) == "dismissed"
        val voicesState = MuxVoices.state
        if (voicesState !is MuxVoicesState.Installed && voicesState != MuxVoicesState.Unavailable &&
            (!offerAnswered || voicesState !is MuxVoicesState.NotInstalled)) {
            MuxVoicesDownloadRow(onNotNow = { st.setGlobal(TalkSettings.VOICES_OFFER, "dismissed") }.takeIf { voicesState is MuxVoicesState.NotInstalled })
        }
        if (!st.liveTranscriber.ready && settings.sends != TalkSends.Voice) Row(verticalAlignment = Alignment.CenterVertically) {
            Text("Sending text needs a speech model.", Modifier.weight(1f).padding(start = 4.dp),
                style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
            TextButton(onClick = { model = true }) { Text("Get a speech model") }
        }
        val f = failed
        if (f != null && !busy) {
            Text(f.reason, Modifier.padding(start = 4.dp), style = MaterialTheme.typography.bodySmall, color = colors.error)
            Row(verticalAlignment = Alignment.CenterVertically) {
                val fullText = f.session.completeTalkTranscript
                val draft = splice
                if (host != null && draft != null && !fullText.isNullOrBlank()) {
                    TextButton(onClick = {
                        val currentDraft = host.draft()
                        val insertion = if (currentDraft == draft.before + draft.after) draft
                            else DraftSplice(currentDraft, host.cursor())
                        host.setDraft(insertion.compose(fullText))
                        discard()
                        exit()
                    }) { Text("Use as draft") }
                }
                if (!f.retry.unconfirmed) TextButton(onClick = { retry() }) { Text("Retry") }
                TextButton(onClick = { discard() }) { Text("Discard") }
            }
        } else notice?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant, modifier = Modifier.padding(start = 4.dp, top = 2.dp)) }
    }
    if (model) SpeechModelDialog(st, onDismiss = { model = false }, onInstalled = { model = false })
}

/** A release that failed at some stage, kept until Retry, Discard or the next press. */
internal class TalkFailure(val session: VoiceSession, val reason: String, val retry: TalkRetry)
