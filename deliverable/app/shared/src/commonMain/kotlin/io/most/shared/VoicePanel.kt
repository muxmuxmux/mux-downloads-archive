package io.most.shared

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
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
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.PlainTooltip
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TooltipAnchorPosition
import androidx.compose.material3.TooltipBox
import androidx.compose.material3.TooltipDefaults
import androidx.compose.material3.rememberTooltipState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import androidx.compose.runtime.snapshotFlow

/**
 * The composer's draft as the voice panel sees it (views.md "Voice"): the transcript goes into
 * [draft] at [cursor], and Send text is the composer's own Send ([send]), so replies, mentions,
 * email bodies and send modes work as typed. A null [send] makes the button **Insert**. [active]
 * is set while the panel is open, so the composer hides its own toolbar row and Send.
 */
class ComposerVoiceHost(
    val draft: () -> String,
    val cursor: () -> Int,
    val setDraft: (String) -> Unit,
    val send: (() -> Unit)?,
    val active: MutableState<Boolean> = mutableStateOf(false),
    /** Set while Talk mode is on: the composer then shows only the talk area (talk-mode.md). */
    val talk: MutableState<Boolean> = mutableStateOf(false),
    val submitTalk: (suspend (String, String) -> String?)? = null,
)

val LocalComposerVoice = compositionLocalOf<ComposerVoiceHost?> { null }

/** Opens Talk settings from the talk area. */
val LocalOpenTalkSettings = androidx.compose.runtime.staticCompositionLocalOf<(() -> Unit)?> { null }

/**
 * Keeps one session's transcript in a host's draft (views.md "Voice"): at the cursor it started
 * at, added to the user's text and never replacing it. A user edit inside the transcript becomes
 * the session's text; an edit to the user's own text around it starts a new insertion point at the
 * end, so the earlier transcript stays as typed text.
 */
class VoiceDraft(private val host: ComposerVoiceHost, private val session: VoiceSession) {
    var splice = DraftSplice(host.draft(), host.cursor())
        private set
    private var written: String? = host.draft()

    /** Writes [transcript] into the draft, unless the draft already holds it. */
    fun push(transcript: String) {
        val now = host.draft()
        if (splice.extract(now) == transcript.trim()) return
        val next = splice.compose(transcript)
        written = next
        host.setDraft(next)
    }

    /** Takes in a change of the draft that did not come from [push]. */
    fun pull(draft: String) {
        if (draft == written) return
        written = draft
        val inside = splice.extract(draft)
        if (inside != null) session.edit(inside)
        else {
            splice = DraftSplice(draft, draft.length)
            session.edit("")
        }
    }

    /** Takes the session's text out of the draft, leaving the user's own text. */
    fun clear() {
        val next = splice.clear(host.draft())
        written = next
        if (next != host.draft()) host.setDraft(next)
    }
}

/** Runs [binding] while the panel is open: the transcript into the draft, and edits back. */
@Composable
internal fun BindVoiceDraft(binding: VoiceDraft, session: VoiceSession, host: ComposerVoiceHost) {
    LaunchedEffect(binding) {
        launch { snapshotFlow { session.transcript }.collect { binding.push(it) } }
        snapshotFlow { host.draft() }.collect { binding.pull(it) }
    }
}

internal fun formatVoiceDuration(ms: Long): String {
    val s = (ms / 1000).coerceAtLeast(0)
    return "${s / 60}:${(s % 60).toString().padStart(2, '0')}"
}

/** The composer's inline voice panel: level, time, live transcript, controls and the two sends. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun VoicePanel(
    session: VoiceSession,
    sending: Boolean,
    maxDurationMs: Long,
    textLabel: String,
    canSendText: Boolean,
    onSendVoice: () -> Unit,
    onSendText: () -> Unit,
    onGetModel: () -> Unit,
    onClear: () -> Unit,
    /** Shown when the panel has no draft to write into; otherwise the transcript is in the composer. */
    showTranscript: Boolean = false,
) {
    HoldAppBusy("voice note")
    LaunchedEffect(session) {
        var n = 0
        while (isActive && session.phase != VoicePhase.Closed) {
            session.tick()
            if (++n % 20 == 0) session.transcribeIfDue()
            delay(100)
        }
    }
    OnAppBackground { session.onBackground() }
    // The speech model stays loaded while the panel is open, and for a while after.
    androidx.compose.runtime.DisposableEffect(Unit) {
        SpeechResidency.hold()
        onDispose { SpeechResidency.release() }
    }
    var confirmClear by remember { mutableStateOf(false) }
    val recording = session.phase == VoicePhase.Recording
    val colors = MaterialTheme.colorScheme

    Column(Modifier.fillMaxWidth().padding(horizontal = 4.dp, vertical = 2.dp)) {
        Row(Modifier.fillMaxWidth().height(32.dp), verticalAlignment = Alignment.CenterVertically) {
            Box(Modifier.size(10.dp).clip(CircleShape).background(if (recording) colors.error else colors.outline))
            Spacer(Modifier.width(8.dp))
            Text(formatVoiceDuration(session.elapsedMs), style = MaterialTheme.typography.titleSmall)
            Spacer(Modifier.width(10.dp))
            LevelBars(session.levels, if (recording) colors.primary else colors.outlineVariant, Modifier.weight(1f).height(24.dp))
        }
        if (session.limitReached) {
            Text("Stopped at this chat's limit of ${formatVoiceDuration(maxDurationMs)}.", style = MaterialTheme.typography.labelSmall,
                color = colors.onSurfaceVariant, modifier = Modifier.padding(start = 4.dp))
        }
        val status = when {
            !session.hasSpeechModel -> null
            session.waitingForModel -> "Preparing speech model…"
            session.phase == VoicePhase.Sending -> "Finishing transcript…"
            session.transcribing && session.phase != VoicePhase.Recording -> "Finishing transcript…"
            session.phase == VoicePhase.Recording -> if (session.transcript.isBlank()) "Listening…" else "Transcribing into the message…"
            else -> null
        }
        if (!session.hasSpeechModel) Row(verticalAlignment = Alignment.CenterVertically) {
            Text("A transcript needs a speech model.", Modifier.weight(1f).padding(start = 4.dp),
                style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
            TextButton(onClick = onGetModel) { Text("Get a speech model") }
        }
        if (showTranscript && session.transcript.isNotBlank()) {
            Text(session.transcript, Modifier.fillMaxWidth().heightIn(min = 44.dp).clip(RoundedCornerShape(22.dp))
                .background(colors.surfaceVariant).padding(horizontal = 16.dp, vertical = 11.dp), style = MaterialTheme.typography.bodyLarge)
        }
        status?.let {
            Text(it, style = MaterialTheme.typography.labelSmall, color = colors.onSurfaceVariant, modifier = Modifier.padding(start = 4.dp, top = 2.dp))
        }
        session.error?.let {
            Text(it, style = MaterialTheme.typography.bodySmall, color = colors.error, modifier = Modifier.padding(start = 4.dp, top = 2.dp))
        }
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(2.dp)) {
            @Composable
            fun control(icon: ImageVector, label: String, enabled: Boolean = true, onClick: () -> Unit) {
                IconButton(onClick = onClick, enabled = enabled && !sending, modifier = Modifier.size(40.dp)) {
                    Icon(icon, contentDescription = label, modifier = Modifier.size(20.dp), tint = colors.onSurfaceVariant)
                }
            }
            when (session.phase) {
                VoicePhase.Recording -> control(Glyphs.Pause, "Pause") { session.pause() }
                VoicePhase.Paused -> control(Glyphs.Mic, "Resume", enabled = !session.limitReached) { session.resume() }
                else -> {}
            }
            if (session.phase == VoicePhase.Recording || session.phase == VoicePhase.Paused) control(Glyphs.Stop, "Stop") { session.stop() }
            control(Glyphs.Discard, "Clear") { if (session.clearNeedsConfirmation) confirmClear = true else onClear() }
            Spacer(Modifier.weight(1f))
            FilledTonalButton(onClick = onSendText, enabled = canSendText && !sending) { Text(textLabel) }
            val voiceReason = (session.sendability as? VoiceSendability.No)?.reason
            if (voiceReason == null) {
                Button(onClick = onSendVoice, enabled = session.canSendVoice && !sending) { Text("Send voice") }
            } else {
                // Disabled with its reason on hover or long-press (views.md "Voice").
                TooltipBox(
                    positionProvider = TooltipDefaults.rememberTooltipPositionProvider(TooltipAnchorPosition.Above),
                    tooltip = { PlainTooltip { Text(voiceReason) } },
                    state = rememberTooltipState(),
                ) {
                    Box(Modifier.semantics { contentDescription = "Send voice: $voiceReason" }) {
                        Button(onClick = {}, enabled = false) { Text("Send voice") }
                    }
                }
            }
        }
    }

    if (confirmClear) AlertDialog(
        onDismissRequest = { confirmClear = false },
        title = { Text("Clear the recording?") },
        text = { Text("The audio and this recording's transcript will be discarded. Text you typed stays.") },
        confirmButton = { TextButton(onClick = { confirmClear = false; onClear() }) { Text("Clear") } },
        dismissButton = { TextButton(onClick = { confirmClear = false }) { Text("Keep") } },
    )
}

/** The live level display: the recent levels as bars, the newest on the right. */
@Composable
internal fun LevelBars(levels: List<Int>, color: androidx.compose.ui.graphics.Color, modifier: Modifier) {
    Canvas(modifier.semantics { contentDescription = "Input level" }) {
        val n = levels.size.coerceAtLeast(1)
        val slot = size.width / n
        val bar = (slot * 0.6f).coerceAtLeast(1f)
        levels.forEachIndexed { i, l ->
            val h = (size.height * (0.08f + 0.92f * l / 100f)).coerceAtMost(size.height)
            drawRoundRect(color, Offset(i * slot + (slot - bar) / 2, (size.height - h) / 2), Size(bar, h), CornerRadius(bar / 2))
        }
    }
}

/**
 * The microphone for a text field that is not a chat composer, such as the email body (views.md
 * "Voice"): the same panel, transcript only, with **Insert** instead of Send text.
 */
@Composable
internal fun DictationControl(api: Api, host: ComposerVoiceHost, voiceReason: String) {
    val recorder = rememberVoiceRecorder()
    if (!recorder.available) return
    val scope = androidx.compose.runtime.rememberCoroutineScope()
    var session by remember { mutableStateOf<VoiceSession?>(null) }
    var binding by remember { mutableStateOf<VoiceDraft?>(null) }
    var model by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    androidx.compose.runtime.DisposableEffect(Unit) { onDispose { session?.close() } }
    val open = session?.takeIf { it.phase != VoicePhase.Closed }
    val b = binding
    if (open == null || b == null) {
        session?.error?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error) }
        TextButton(onClick = {
            val n = VoiceSession(recorder, VoiceSendability.No(voiceReason), 30 * 60_000L, api.itemTextState.liveTranscriber, scope)
            binding = VoiceDraft(host, n)
            session = n
            n.start()
        }) {
            Icon(Glyphs.Mic, contentDescription = null, modifier = Modifier.size(18.dp))
            Spacer(Modifier.width(6.dp))
            Text("Dictate")
        }
    } else {
        BindVoiceDraft(b, open, host)
        VoicePanel(open, busy, 30 * 60_000L, textLabel = "Insert",
            canSendText = open.transcript.isNotBlank() || (open.phase == VoicePhase.Recording && open.hasSpeechModel),
            onSendVoice = {},
            onSendText = {
                busy = true
                scope.launch {
                    try {
                        b.push(open.finish())
                        open.close()
                    } finally {
                        busy = false
                    }
                }
            },
            onGetModel = { model = true },
            onClear = { b.clear(); open.clear() })
    }
    if (model) SpeechModelDialog(api.itemTextState, onDismiss = { model = false }, onInstalled = { model = false })
}
