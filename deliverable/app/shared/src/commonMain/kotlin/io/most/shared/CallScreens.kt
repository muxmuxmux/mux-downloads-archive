package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.Orientation
import androidx.compose.foundation.gestures.draggable
import androidx.compose.foundation.gestures.rememberDraggableState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.boundsInRoot
import androidx.compose.ui.layout.positionInRoot
import androidx.compose.ui.unit.toSize
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlin.math.roundToInt

// The ringing and in-call screens (phone.md "In-call screen"). One ringing screen serves cellular
// calls and chat networks' calls (apps.md "Android incoming calls"); only what its buttons do
// differs. Pure state in, actions out: the platform owns the calls.

/** A call's phase, from Android's call states. */
enum class CallPhase { Ringing, Dialing, Connecting, Active, Holding, Disconnecting, Ended }

/** One call as the screen shows it. */
data class CallUi(
    val id: String,
    val name: String,
    val number: String,
    val phase: CallPhase,
    /** When the call connected, in epoch ms, for its duration; null before. */
    val connectedAt: Long? = null,
    /** The SIM's label, shown only when the phone has several SIMs. */
    val sim: String = "",
    val conference: Boolean = false,
    /** A conference's participants. */
    val children: List<CallUi> = emptyList(),
    val canHold: Boolean = true,
    val canSplit: Boolean = false,
    val canDisconnectChild: Boolean = false,
    /** The contact's photo, when the phone's contacts have one. */
    val photo: ImageBitmap? = null,
)

/** Everything the in-call screen shows. */
data class InCallUi(
    /** The call in front: the active, dialing or (alone) ringing call. */
    val primary: CallUi? = null,
    /** A second call: held, or ringing while [primary] is up (call waiting). */
    val secondary: CallUi? = null,
    val muted: Boolean = false,
    val audio: CallAudio = CallAudio(),
    /** The route Speaker returns to when it is turned off ([lastNonSpeaker]). */
    val speakerReturnTo: String? = null,
    val canMerge: Boolean = false,
    val canSwap: Boolean = false,
)

/** What the in-call screen's buttons do; the platform acts on the real calls, only from taps. */
interface InCallActions {
    fun answer(id: String)
    fun decline(id: String)
    fun end(id: String)
    fun hold(id: String, on: Boolean)
    fun mute(on: Boolean)
    fun route(id: String)
    fun dtmf(key: Char)
    fun addCall()
    fun merge()
    fun swap()
    fun split(childId: String)
    fun holdAndAnswer(waitingId: String)
    fun endAndAnswer(waitingId: String)
    fun message(number: String)
    fun contactInfo(number: String)
    /** Opens mux's new contact form, or Add to existing contact, for an unknown caller's number. */
    fun saveContact(number: String, existing: Boolean) {}
}

/** A second call ringing while the first is up. */
fun callWaiting(ui: InCallUi): CallUi? =
    ui.secondary?.takeIf { it.phase == CallPhase.Ringing && ui.primary != null && ui.primary.phase != CallPhase.Ringing }

/** The ringing screen alone: one ringing call and no other. */
fun onlyRinging(ui: InCallUi): CallUi? =
    ui.primary?.takeIf { it.phase == CallPhase.Ringing && ui.secondary == null }

/** "00:42", or "1:02:03" past an hour. */
fun callElapsed(seconds: Long): String {
    val s = seconds.coerceAtLeast(0)
    val h = s / 3600
    val m = (s % 3600) / 60
    val sec = s % 60
    return if (h > 0) "$h:${m.toString().padStart(2, '0')}:${sec.toString().padStart(2, '0')}"
    else "${m.toString().padStart(2, '0')}:${sec.toString().padStart(2, '0')}"
}

/** The call state under the caller: "Calling…", "On hold", "00:42". */
fun callStatus(call: CallUi, nowMs: Long): String = when (call.phase) {
    CallPhase.Ringing -> "Incoming call"
    CallPhase.Dialing, CallPhase.Connecting -> "Calling…"
    CallPhase.Holding -> "On hold"
    CallPhase.Disconnecting, CallPhase.Ended -> "Call ended"
    CallPhase.Active -> call.connectedAt?.let { callElapsed((nowMs - it) / 1000) } ?: "Connected"
}

/** The caller's line: the name, or the number, or "Unknown caller". */
fun callTitle(call: CallUi): String =
    if (call.conference) "Conference call" else call.name.ifBlank { call.number }.ifBlank { "Unknown caller" }

/** The line under the name: the number when a name is shown, a conference's size, and the SIM. */
fun callSubtitle(call: CallUi): String = listOf(
    when {
        call.conference -> "${call.children.size} people".takeIf { call.children.isNotEmpty() }.orEmpty()
        call.name.isNotBlank() -> call.number
        else -> ""
    },
    call.sim,
).filter { it.isNotBlank() }.joinToString(" · ")

/** The grid's buttons (phone.md "In a call"). */
enum class CallButton(val label: String) {
    Mute("Mute"), Keypad("Keypad"), Speaker("Speaker"), Audio("Audio"), AddCall("Add call"), Hold("Hold"), More("More"),
}

/** The More menu's entries, each only when it applies. */
enum class MoreAction(val label: String) {
    Merge("Merge"), Swap("Swap"), ManageConference("Manage conference"), Message("Message"), ContactInfo("Contact info"),
    CreateContact("Create contact"), AddToContact("Add to existing contact"),
}

fun moreActions(ui: InCallUi): List<MoreAction> {
    val primary = ui.primary ?: return emptyList()
    return buildList {
        if (ui.canMerge) add(MoreAction.Merge)
        if (ui.canSwap) add(MoreAction.Swap)
        if (primary.conference && primary.children.isNotEmpty()) add(MoreAction.ManageConference)
        if (!primary.conference && primary.number.isNotBlank()) {
            add(MoreAction.Message)
            add(MoreAction.ContactInfo)
            // An unknown caller can be saved (phone.md "Calling and messaging a number").
            if (primary.name.isBlank()) {
                add(MoreAction.CreateContact)
                add(MoreAction.AddToContact)
            }
        }
    }
}

/** The grid's buttons in order, each with whether it is on; buttons that do not apply are left out. */
fun callButtons(ui: InCallUi): List<Pair<CallButton, Boolean>> {
    val primary = ui.primary ?: return emptyList()
    return buildList {
        add(CallButton.Mute to ui.muted)
        add(CallButton.Keypad to false)
        if (ui.audio.speaker != null) add(CallButton.Speaker to ui.audio.speakerOn)
        if (showsAudioButton(ui.audio)) add(CallButton.Audio to false)
        if (ui.secondary == null) add(CallButton.AddCall to false)
        if (primary.canHold) add(CallButton.Hold to (primary.phase == CallPhase.Holding))
        if (moreActions(ui).isNotEmpty()) add(CallButton.More to false)
    }
}

/** Reports where the call screens' parts are laid out, for the layout tests; null in the app. */
val LocalCallLayoutProbe = staticCompositionLocalOf<((String, Rect) -> Unit)?> { null }

@Composable
private fun Modifier.probe(tag: String): Modifier {
    val probe = LocalCallLayoutProbe.current ?: return this
    // Unclipped, so a button scrolled below the fold still reports its real size.
    return this.onGloballyPositioned { probe(tag, Rect(it.positionInRoot(), it.size.toSize())) }
}

private val AnswerGreen = Color(0xFF1E8E3E)
private val EndRed = Color(0xFFD93025)

/** A large round coloured action (Answer, Decline, End) with its label under it. */
@Composable
private fun BigRoundAction(label: String, colour: Color, endGlyph: Boolean, onClick: () -> Unit, modifier: Modifier = Modifier,
    tag: String = label) {
    Column(horizontalAlignment = Alignment.CenterHorizontally, modifier = modifier) {
        Box(
            Modifier.size(72.dp).clip(CircleShape).background(colour)
                .clickable(onClickLabel = label, role = Role.Button, onClick = onClick)
                .semantics { contentDescription = label }
                .probe(tag),
            contentAlignment = Alignment.Center,
        ) {
            Icon(Glyphs.Phone, contentDescription = null, tint = Color.White,
                modifier = Modifier.size(32.dp).then(if (endGlyph) Modifier.rotate(135f) else Modifier))
        }
        Spacer(Modifier.height(8.dp))
        Text(label, style = MaterialTheme.typography.labelLarge, maxLines = 1, overflow = TextOverflow.Ellipsis,
            textAlign = TextAlign.Center, modifier = Modifier.widthIn(max = 140.dp))
    }
}

/**
 * The ringing screen, shared by cellular and chat-network calls. [answerLabel] and [declineLabel]
 * name what the buttons do there ("Answer"/"Decline", or "Answer in WhatsApp"/"Decline"). Answer
 * acts on a tap or a swipe to the right; a swipe to the left declines.
 */
@Composable
fun RingingScreen(
    title: String,
    subtitle: String,
    network: String,
    note: String? = null,
    answerLabel: String = "Answer",
    declineLabel: String = "Decline",
    onAnswer: () -> Unit,
    onDecline: () -> Unit,
    avatarUri: String = "",
    photo: ImageBitmap? = null,
) {
    val threshold = with(LocalDensity.current) { 96.dp.toPx() }
    var drag by remember { mutableFloatStateOf(0f) }
    Surface(Modifier.fillMaxSize()) {
        Column(Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing), horizontalAlignment = Alignment.CenterHorizontally) {
            Column(
                Modifier.weight(1f).fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 24.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Spacer(Modifier.height(64.dp))
                Box(Modifier.probe("avatar")) { Avatar(title, network, avatarUri = avatarUri, size = 144, preview = photo) }
                Spacer(Modifier.height(24.dp))
                Text(title, style = MaterialTheme.typography.headlineLarge, textAlign = TextAlign.Center, maxLines = 2,
                    overflow = TextOverflow.Ellipsis, modifier = Modifier.probe("name"))
                if (subtitle.isNotBlank()) {
                    Spacer(Modifier.height(4.dp))
                    Text(subtitle, style = MaterialTheme.typography.titleMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                        textAlign = TextAlign.Center)
                }
                if (note != null) {
                    Spacer(Modifier.height(16.dp))
                    Text(note, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                        textAlign = TextAlign.Center)
                }
                Spacer(Modifier.height(24.dp))
            }
            Row(
                Modifier.fillMaxWidth().padding(horizontal = 24.dp).padding(bottom = 16.dp),
                horizontalArrangement = Arrangement.SpaceEvenly, verticalAlignment = Alignment.Top,
            ) {
                BigRoundAction(declineLabel, EndRed, endGlyph = true, onClick = onDecline, modifier = Modifier.weight(1f), tag = "decline")
                BigRoundAction(
                    answerLabel, AnswerGreen, endGlyph = false, onClick = onAnswer, tag = "answer",
                    modifier = Modifier.weight(1f)
                        .offset { IntOffset(drag.roundToInt(), 0) }
                        .draggable(
                            orientation = Orientation.Horizontal,
                            state = rememberDraggableState { delta -> drag = (drag + delta).coerceIn(-threshold * 1.5f, threshold * 1.5f) },
                            onDragStopped = {
                                when {
                                    drag > threshold -> onAnswer()
                                    drag < -threshold -> onDecline()
                                }
                                drag = 0f
                            },
                        ),
                )
            }
            Text("Tap, or swipe Answer right to answer and left to decline", style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant, textAlign = TextAlign.Center,
                modifier = Modifier.padding(horizontal = 24.dp).padding(bottom = 24.dp))
        }
    }
}

/** A round, labelled toggle of the grid; filled when on. */
@Composable
private fun RoundToggle(button: CallButton, on: Boolean, onClick: () -> Unit, modifier: Modifier = Modifier) {
    val container = if (on) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.surfaceContainerHighest
    val content = if (on) MaterialTheme.colorScheme.onPrimary else MaterialTheme.colorScheme.onSurface
    Column(modifier.widthIn(min = 88.dp), horizontalAlignment = Alignment.CenterHorizontally) {
        Box(
            Modifier.size(64.dp).clip(CircleShape).background(container)
                .clickable(role = Role.Button, onClick = onClick)
                .semantics {
                    contentDescription = button.label
                    if (button in setOf(CallButton.Mute, CallButton.Speaker, CallButton.Hold)) stateDescription = if (on) "On" else "Off"
                }
                .probe("button:${button.name}"),
            contentAlignment = Alignment.Center,
        ) {
            Icon(CallGlyphs.of(button), contentDescription = null, tint = content, modifier = Modifier.size(28.dp))
        }
        Spacer(Modifier.height(6.dp))
        Text(button.label, style = MaterialTheme.typography.labelMedium, maxLines = 1, overflow = TextOverflow.Ellipsis,
            textAlign = TextAlign.Center)
    }
}

/** The in-call screen for cellular calls. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun InCallScreen(ui: InCallUi, actions: InCallActions, nowMs: () -> Long) {
    val primary = ui.primary ?: return
    onlyRinging(ui)?.let { ringing ->
        RingingScreen(
            title = callTitle(ringing),
            subtitle = callSubtitle(ringing),
            network = "",
            photo = ringing.photo,
            onAnswer = { actions.answer(ringing.id) },
            onDecline = { actions.decline(ringing.id) },
        )
        return
    }
    var keypad by remember { mutableStateOf(false) }
    var tones by remember { mutableStateOf("") }
    var audioSheet by remember { mutableStateOf(false) }
    var more by remember { mutableStateOf(false) }
    var conference by remember { mutableStateOf(false) }
    var now by remember { mutableLongStateOf(nowMs()) }
    LaunchedEffect(Unit) { while (true) { now = nowMs(); delay(1000) } }
    Surface(Modifier.fillMaxSize()) {
        Column(Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing), horizontalAlignment = Alignment.CenterHorizontally) {
            Column(
                Modifier.weight(1f).fillMaxWidth().probe("middle").verticalScroll(rememberScrollState()).padding(horizontal = 16.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Spacer(Modifier.height(32.dp))
                // Top: who and how the call is going.
                Box(Modifier.probe("avatar")) { Avatar(callTitle(primary), "", size = if (keypad) 72 else 112, preview = primary.photo) }
                Spacer(Modifier.height(16.dp))
                Text(callTitle(primary), style = MaterialTheme.typography.headlineMedium, textAlign = TextAlign.Center,
                    maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.probe("name"))
                callSubtitle(primary).takeIf { it.isNotBlank() }?.let {
                    Text(it, style = MaterialTheme.typography.bodyLarge, color = MaterialTheme.colorScheme.onSurfaceVariant,
                        textAlign = TextAlign.Center)
                }
                Spacer(Modifier.height(4.dp))
                Text(callStatus(primary, now), style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.primary, modifier = Modifier.probe("state"))
                audioRouteLine(ui.audio)?.let { route ->
                    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(top = 4.dp).probe("route")) {
                        Icon(CallGlyphs.route(ui.audio.active?.kind), contentDescription = null, modifier = Modifier.size(16.dp),
                            tint = MaterialTheme.colorScheme.onSurfaceVariant)
                        Spacer(Modifier.width(6.dp))
                        Text(route, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                }
                Spacer(Modifier.height(20.dp))
                callWaiting(ui)?.let { WaitingCard(it, actions) }
                ui.secondary?.takeIf { it.phase != CallPhase.Ringing }?.let { other ->
                    TwoCallsCard(primary, other, ui, actions, now)
                }
                Spacer(Modifier.height(12.dp))
                // Middle: the keypad replaces the grid in place.
                if (keypad) {
                    Text(tones.ifEmpty { " " }, style = MaterialTheme.typography.headlineSmall, maxLines = 1,
                        overflow = TextOverflow.Ellipsis, modifier = Modifier.probe("tones"))
                    Spacer(Modifier.height(8.dp))
                    DialPadKeys(onKey = { k -> if (k != '+') { tones += k; actions.dtmf(k) } },
                        modifier = Modifier.probe("keypad"))
                    TextButton(onClick = { keypad = false }) { Text("Hide") }
                } else {
                    val buttons = callButtons(ui)
                    for (row in buttons.chunked(3)) {
                        Row(Modifier.fillMaxWidth().padding(vertical = 8.dp), horizontalArrangement = Arrangement.SpaceEvenly) {
                            for ((button, on) in row) {
                                Box {
                                    RoundToggle(button, on, onClick = {
                                        when (button) {
                                            CallButton.Mute -> actions.mute(!ui.muted)
                                            CallButton.Keypad -> keypad = true
                                            CallButton.Speaker -> speakerToggleTarget(ui.audio, ui.speakerReturnTo)?.let { actions.route(it.id) }
                                            CallButton.Audio -> audioSheet = true
                                            CallButton.AddCall -> actions.addCall()
                                            CallButton.Hold -> actions.hold(primary.id, !on)
                                            CallButton.More -> more = true
                                        }
                                    })
                                    if (button == CallButton.More) {
                                        DropdownMenu(expanded = more, onDismissRequest = { more = false }) {
                                            for (action in moreActions(ui)) DropdownMenuItem(text = { Text(action.label) }, onClick = {
                                                more = false
                                                when (action) {
                                                    MoreAction.Merge -> actions.merge()
                                                    MoreAction.Swap -> actions.swap()
                                                    MoreAction.ManageConference -> conference = true
                                                    MoreAction.Message -> actions.message(primary.number)
                                                    MoreAction.ContactInfo -> actions.contactInfo(primary.number)
                                                    MoreAction.CreateContact -> actions.saveContact(primary.number, existing = false)
                                                    MoreAction.AddToContact -> actions.saveContact(primary.number, existing = true)
                                                }
                                            })
                                        }
                                    }
                                }
                            }
                            // A short last row keeps its buttons in the same columns.
                            repeat(3 - row.size) { Spacer(Modifier.width(88.dp)) }
                        }
                    }
                }
                Spacer(Modifier.height(12.dp))
            }
            // Bottom: one large red End.
            Box(Modifier.fillMaxWidth().padding(top = 8.dp, bottom = 24.dp), contentAlignment = Alignment.Center) {
                BigRoundAction("End", EndRed, endGlyph = true, onClick = { actions.end(primary.id) }, tag = "end")
            }
        }
    }
    if (audioSheet) ModalBottomSheet(onDismissRequest = { audioSheet = false }) {
        Text("Audio", style = MaterialTheme.typography.titleLarge, modifier = Modifier.padding(horizontal = 24.dp, vertical = 8.dp))
        for (route in ui.audio.routes) {
            Row(
                Modifier.fillMaxWidth().clickable { audioSheet = false; actions.route(route.id) }.padding(horizontal = 24.dp, vertical = 14.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Icon(CallGlyphs.route(route.kind), contentDescription = null, modifier = Modifier.size(24.dp))
                Spacer(Modifier.width(16.dp))
                Text(route.name, style = MaterialTheme.typography.bodyLarge, modifier = Modifier.weight(1f))
                if (route.id == ui.audio.activeId) Text("✓", style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.primary, modifier = Modifier.semantics { contentDescription = "Active" })
            }
        }
        Spacer(Modifier.height(24.dp))
    }
    if (conference && primary.conference) ModalBottomSheet(onDismissRequest = { conference = false }) {
        Text("Conference call", style = MaterialTheme.typography.titleLarge, modifier = Modifier.padding(horizontal = 24.dp, vertical = 8.dp))
        for (child in primary.children) {
            Row(Modifier.fillMaxWidth().padding(horizontal = 24.dp, vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                Text(callTitle(child), modifier = Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (child.canSplit) TextButton(onClick = { actions.split(child.id) }) { Text("Split") }
                if (child.canDisconnectChild) TextButton(onClick = { actions.end(child.id) }) { Text("End") }
            }
        }
        Spacer(Modifier.height(24.dp))
    }
}

/** Two calls: both listed, with Swap and Merge when the network allows them. */
@Composable
private fun TwoCallsCard(primary: CallUi, other: CallUi, ui: InCallUi, actions: InCallActions, now: Long) {
    Surface(color = MaterialTheme.colorScheme.surfaceContainerHigh, shape = MaterialTheme.shapes.large,
        modifier = Modifier.fillMaxWidth().probe("calls-card")) {
        Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
            for (call in listOf(primary, other)) {
                Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(callTitle(call), style = MaterialTheme.typography.bodyLarge,
                        fontWeight = if (call === primary) FontWeight.SemiBold else FontWeight.Normal,
                        maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                    Text(callStatus(call, now), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
            if (ui.canSwap || ui.canMerge) {
                HorizontalDivider()
                Row(horizontalArrangement = Arrangement.End, modifier = Modifier.fillMaxWidth()) {
                    if (ui.canSwap) TextButton(onClick = actions::swap) { Text("Swap") }
                    if (ui.canMerge) TextButton(onClick = actions::merge) { Text("Merge") }
                }
            }
        }
    }
}

/** Call waiting: the second caller, with the three ways to take it. */
@Composable
private fun WaitingCard(waiting: CallUi, actions: InCallActions) {
    Surface(color = MaterialTheme.colorScheme.secondaryContainer, shape = MaterialTheme.shapes.large,
        modifier = Modifier.fillMaxWidth().probe("waiting-card")) {
        Column(Modifier.padding(horizontal = 16.dp, vertical = 12.dp), horizontalAlignment = Alignment.CenterHorizontally) {
            Text("${callTitle(waiting)} is calling", style = MaterialTheme.typography.titleMedium, textAlign = TextAlign.Center,
                maxLines = 2, overflow = TextOverflow.Ellipsis)
            TextButton(onClick = { actions.holdAndAnswer(waiting.id) }) { Text("Hold and answer") }
            TextButton(onClick = { actions.endAndAnswer(waiting.id) }) { Text("End and answer") }
            TextButton(onClick = { actions.decline(waiting.id) }) { Text("Decline") }
        }
    }
}

/** The call screen's glyphs, in the 24×24 style of [Glyphs]. */
object CallGlyphs {
    val MicOff: ImageVector = glyph("call-mic-off") {
        stroked(1.8f) {
            moveTo(9f, 5f); arcTo(3f, 3f, 0f, false, true, 15f, 5f); lineTo(15f, 11f)
            moveTo(9f, 9f); lineTo(9f, 11f); arcTo(3f, 3f, 0f, false, false, 14.1f, 13.1f)
            moveTo(5.5f, 11f); arcTo(6.5f, 6.5f, 0f, false, false, 16.4f, 15.8f)
            moveTo(18.5f, 11f); curveTo(18.5f, 11.9f, 18.3f, 12.7f, 18f, 13.4f)
            moveTo(12f, 17.5f); lineTo(12f, 21f)
            moveTo(4f, 4f); lineTo(20f, 20f)
        }
    }
    val Keypad: ImageVector = glyph("call-keypad") {
        filled {
            for (row in 0 until 4) for (col in 0 until 3) {
                if (row == 3 && col != 1) continue
                val cx = 6f + col * 6f
                val cy = 3.5f + row * 5.5f
                moveTo(cx + 1.6f, cy); arcTo(1.6f, 1.6f, 0f, true, true, cx - 1.6f, cy); arcTo(1.6f, 1.6f, 0f, true, true, cx + 1.6f, cy); close()
            }
        }
    }
    val Speaker: ImageVector = glyph("call-speaker") {
        stroked(1.8f) {
            moveTo(4f, 9.5f); lineTo(7.5f, 9.5f); lineTo(12f, 5.5f); lineTo(12f, 18.5f); lineTo(7.5f, 14.5f); lineTo(4f, 14.5f); close()
            moveTo(15.5f, 9f); curveTo(16.8f, 10.5f, 16.8f, 13.5f, 15.5f, 15f)
            moveTo(18f, 6.5f); curveTo(20.7f, 9.5f, 20.7f, 14.5f, 18f, 17.5f)
        }
    }
    val Bluetooth: ImageVector = glyph("call-bluetooth") {
        stroked(1.8f) {
            moveTo(7f, 7.5f); lineTo(16.5f, 16f); lineTo(12f, 20f); lineTo(12f, 4f); lineTo(16.5f, 8f); lineTo(7f, 16.5f)
        }
    }
    val Headset: ImageVector = glyph("call-headset") {
        stroked(1.8f) {
            moveTo(4f, 15f); lineTo(4f, 12f); arcTo(8f, 8f, 0f, false, true, 20f, 12f); lineTo(20f, 15f)
            moveTo(4f, 14f); lineTo(7f, 14f); lineTo(7f, 19f); lineTo(4f, 19f); close()
            moveTo(20f, 14f); lineTo(17f, 14f); lineTo(17f, 19f); lineTo(20f, 19f); close()
        }
    }
    val Earpiece: ImageVector = glyph("call-earpiece") {
        stroked(1.8f) {
            moveTo(8f, 3f); lineTo(16f, 3f); arcTo(1.5f, 1.5f, 0f, false, true, 17.5f, 4.5f); lineTo(17.5f, 19.5f)
            arcTo(1.5f, 1.5f, 0f, false, true, 16f, 21f); lineTo(8f, 21f); arcTo(1.5f, 1.5f, 0f, false, true, 6.5f, 19.5f)
            lineTo(6.5f, 4.5f); arcTo(1.5f, 1.5f, 0f, false, true, 8f, 3f); close()
            moveTo(10.5f, 18f); lineTo(13.5f, 18f)
        }
    }
    val AddCall: ImageVector = glyph("call-add") {
        stroked(2f) { moveTo(12f, 5f); lineTo(12f, 19f); moveTo(5f, 12f); lineTo(19f, 12f) }
    }
    val Pause: ImageVector = glyph("call-pause") {
        stroked(2.2f) { moveTo(9f, 6f); lineTo(9f, 18f); moveTo(15f, 6f); lineTo(15f, 18f) }
    }
    val More: ImageVector = glyph("call-more") {
        filled {
            for (cx in listOf(6f, 12f, 18f)) {
                moveTo(cx + 1.7f, 12f); arcTo(1.7f, 1.7f, 0f, true, true, cx - 1.7f, 12f); arcTo(1.7f, 1.7f, 0f, true, true, cx + 1.7f, 12f); close()
            }
        }
    }
    val Mic: ImageVector get() = Glyphs.Mic

    fun of(button: CallButton): ImageVector = when (button) {
        CallButton.Mute -> MicOff
        CallButton.Keypad -> Keypad
        CallButton.Speaker -> Speaker
        CallButton.Audio -> Bluetooth
        CallButton.AddCall -> AddCall
        CallButton.Hold -> Pause
        CallButton.More -> More
    }

    fun route(kind: AudioRouteKind?): ImageVector = when (kind) {
        AudioRouteKind.Speaker -> Speaker
        AudioRouteKind.Bluetooth -> Bluetooth
        AudioRouteKind.Wired, AudioRouteKind.Other -> Headset
        AudioRouteKind.Earpiece, null -> Earpiece
    }
}
