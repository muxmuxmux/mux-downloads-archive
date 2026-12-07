package io.most.app

import androidx.compose.animation.animateContentSize
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.most.shared.MostTheme
import io.most.shared.PanelPrimary
import io.most.shared.PanelStep
import io.most.shared.SetupAutomatingText
import io.most.shared.SetupPanelInput
import io.most.shared.SetupPhase
import io.most.shared.setupPanel
import io.most.shared.setupStepsLeft
import io.most.shared.StepState
import io.most.shared.TakeoutPanelInput
import io.most.shared.TakeoutSetupIntro
import io.most.shared.TakeoutSetupSteps
import io.most.shared.partDetailLine
import io.most.shared.takeoutCancelPrompt
import io.most.shared.takeoutPanel

/** What the Takeout browser's panel shows; the activity updates it, Compose redraws. */
class TakeoutBrowserState {
    var input by mutableStateOf(TakeoutPanelInput())
        private set
    var topInsetPx by mutableIntStateOf(0)
    var metered by mutableStateOf(false)
    /** Cancel's question is up. */
    var asking by mutableStateOf(false)
    /** Setting up an export: the panel shows Setup's steps instead (google-photos.md "Setup"). */
    var setup by mutableStateOf(false)
    var setupInput by mutableStateOf(SetupPanelInput())

    fun update(f: (TakeoutPanelInput) -> TakeoutPanelInput) {
        input = f(input)
    }
}

class TakeoutPanelActions(
    val confirm: () -> Unit,
    val pickAnother: () -> Unit,
    val continueInBackground: () -> Unit,
    val cancel: () -> Unit,
    val stopAll: () -> Unit,
    val keepDownloading: () -> Unit,
    /** Setup: stop the automation and do the rest by hand. */
    val doItMyself: () -> Unit = {},
)

/** The guide panel above Google's page (google-photos.md "The Takeout browser"). */
@Composable
fun TakeoutBrowserPanel(state: TakeoutBrowserState, actions: TakeoutPanelActions) {
    MostTheme {
        val panel = takeoutPanel(state.input)
        val top = with(LocalDensity.current) { state.topInsetPx.toDp() }
        var expandWhileTyping by remember { mutableStateOf(false) }
        if (!state.input.typing) expandWhileTyping = false
        val collapsed = panel.collapsed && !expandWhileTyping
        val maxHeight = (LocalConfiguration.current.screenHeightDp * 0.55f).dp
        Surface(color = MaterialTheme.colorScheme.surfaceContainer, tonalElevation = 2.dp, shadowElevation = 3.dp) {
            Column(Modifier.fillMaxWidth().padding(top = top).animateContentSize()) {
                // The top bar: the title, and Cancel (in the overflow once it is safe to close).
                Row(Modifier.fillMaxWidth().padding(start = 16.dp, end = 4.dp, top = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(if (state.setup) "Set up a Google Photos export" else "Import from Google Photos",
                        style = MaterialTheme.typography.titleMedium, modifier = Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis)
                    if (state.setup) {
                        TextButton(onClick = actions.keepDownloading) { Text("Done") }
                    } else if (panel.cancelInOverflow) {
                        var menu by remember { mutableStateOf(false) }
                        Box {
                            IconButton(onClick = { menu = true }) { Text("⋮", style = MaterialTheme.typography.titleLarge) }
                            DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                                DropdownMenuItem(text = { Text("Cancel") }, onClick = { menu = false; actions.cancel() })
                            }
                        }
                    } else {
                        TextButton(onClick = actions.cancel) { Text("Cancel") }
                    }
                }
                if (collapsed) {
                    SlimBar(panel.slimTitle, panel.steps.any { it.state == StepState.Attention }, panel.handedFraction) { expandWhileTyping = true }
                    return@Column
                }
                Column(Modifier.heightIn(max = maxHeight).verticalScroll(rememberScrollState()).padding(horizontal = 16.dp)
                    .padding(bottom = 12.dp)) {
                    if (state.setup && panel.notice == null) {
                        SetupFlow(state.setupInput, actions)
                    } else if (panel.notice != null) {
                        Surface(color = MaterialTheme.colorScheme.errorContainer, shape = RoundedCornerShape(12.dp)) {
                            Text(panel.notice!!, Modifier.padding(12.dp), color = MaterialTheme.colorScheme.onErrorContainer,
                                style = MaterialTheme.typography.bodyMedium)
                        }
                    } else {
                        panel.steps.forEachIndexed { i, step ->
                            StepRow(i + 1, step) {
                                when {
                                    i == 1 && panel.primary == PanelPrimary.ConfirmAccount -> Row(Modifier.padding(top = 8.dp),
                                        horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                        Button(onClick = actions.confirm) { Text("Confirm account") }
                                        OutlinedButton(onClick = actions.pickAnother) { Text("Pick another") }
                                    }
                                    i == 2 && step.state != StepState.Todo && step.state != StepState.Done && panel.handedFraction != null ->
                                        LinearProgressIndicator(progress = { panel.handedFraction!! }, Modifier.fillMaxWidth().padding(top = 6.dp))
                                    i == 3 && panel.primary == PanelPrimary.ContinueInBackground ->
                                        Button(onClick = actions.continueInBackground, Modifier.fillMaxWidth().padding(top = 8.dp)) {
                                            Text("Continue in background")
                                        }
                                }
                            }
                        }
                        panel.progress?.let { p ->
                            HorizontalDivider(Modifier.padding(vertical = 8.dp))
                            val f = p.fraction
                            if (f != null) LinearProgressIndicator(progress = { f }, Modifier.fillMaxWidth())
                            else LinearProgressIndicator(Modifier.fillMaxWidth())
                            var details by remember { mutableStateOf(false) }
                            Row(Modifier.fillMaxWidth().padding(top = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                                Text((if (state.metered) "Waiting for Wi-Fi · " else "") + p.label, style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.weight(1f))
                                TextButton(onClick = { details = !details }) { Text(if (details) "Hide details" else "Details") }
                            }
                            if (details) for (pt in state.input.parts) {
                                Text(partDetailLine(pt), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                            }
                        }
                    }
                }
            }
        }
        if (state.asking) {
            val prompt = takeoutCancelPrompt(panel)
            if (prompt == null) {
                state.asking = false
            } else {
                AlertDialog(onDismissRequest = { state.asking = false },
                    title = { Text(prompt.title) },
                    text = { Text(prompt.message) },
                    confirmButton = {
                        Column(horizontalAlignment = Alignment.End) {
                            TextButton(onClick = { state.asking = false; actions.stopAll() }) {
                                Text(prompt.choices[0], color = MaterialTheme.colorScheme.error)
                            }
                            TextButton(onClick = { state.asking = false; actions.keepDownloading() }) { Text(prompt.choices[1]) }
                            TextButton(onClick = { state.asking = false }) { Text(prompt.choices[2]) }
                        }
                    })
            }
        }
    }
}

/** One step: its marker (a tick, its number, or "!"), its title and, while it is current, its details. */
@Composable
private fun StepRow(number: Int, step: PanelStep, extra: @Composable () -> Unit) {
    val c = MaterialTheme.colorScheme
    val (fill, ink) = when (step.state) {
        StepState.Done -> c.primary to c.onPrimary
        StepState.Active -> c.primaryContainer to c.onPrimaryContainer
        StepState.Attention -> c.error to c.onError
        StepState.Todo -> c.surfaceContainer to c.onSurfaceVariant
    }
    val current = step.state == StepState.Active || step.state == StepState.Attention
    Row(Modifier.fillMaxWidth().padding(vertical = 6.dp)) {
        Box(Modifier.size(24.dp).background(fill, CircleShape)
            .let { if (step.state == StepState.Todo) it.border(1.dp, c.outlineVariant, CircleShape) else it },
            contentAlignment = Alignment.Center) {
            Text(when (step.state) { StepState.Done -> "✓"; StepState.Attention -> "!"; else -> "$number" },
                style = MaterialTheme.typography.labelMedium, color = ink, fontWeight = FontWeight.Bold)
        }
        Spacer(Modifier.width(12.dp))
        Column(Modifier.weight(1f)) {
            Text(step.title, style = MaterialTheme.typography.bodyLarge,
                fontWeight = if (current) FontWeight.SemiBold else FontWeight.Normal,
                color = when (step.state) {
                    StepState.Todo -> c.onSurfaceVariant.copy(alpha = 0.6f)
                    StepState.Attention -> c.error
                    else -> c.onSurface
                })
            if (step.detail.isNotBlank() && step.state != StepState.Todo) {
                Text(step.detail, style = MaterialTheme.typography.bodyMedium, color = c.onSurfaceVariant)
            }
            if (current || step.state == StepState.Active) extra()
        }
    }
}

/** The panel while the keyboard is up: the current step on one line; a tap opens the panel. */
@Composable
private fun SlimBar(title: String, attention: Boolean, fraction: Float?, expand: () -> Unit) {
    val c = MaterialTheme.colorScheme
    Column(Modifier.fillMaxWidth().clickable(onClick = expand).padding(horizontal = 16.dp).padding(bottom = 8.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Box(Modifier.size(8.dp).background(if (attention) c.error else c.primary, CircleShape))
            Spacer(Modifier.width(8.dp))
            Text(title, style = MaterialTheme.typography.bodyMedium, color = if (attention) c.error else c.onSurface,
                maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
            Text("Show", style = MaterialTheme.typography.labelLarge, color = c.primary)
        }
        if (fraction != null) LinearProgressIndicator(progress = { fraction }, Modifier.fillMaxWidth().padding(top = 6.dp))
    }
}

/**
 * Setup (google-photos.md "Setup"): one progress panel, Sign in → Confirm account → Choosing Google
 * Photos → Settings → Creating export → Done, with "Do it myself" while most fills in the page.
 * When the automation stops, or the user takes over, the steps left are listed to do by hand.
 */
@Composable
private fun SetupFlow(input: SetupPanelInput, actions: TakeoutPanelActions) {
    val steps = setupPanel(input)
    if (input.phase == SetupPhase.Automating) {
        Text(SetupAutomatingText, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.primary)
    }
    steps.forEachIndexed { i, step ->
        StepRow(i + 1, step) {
            if (i == 1 && input.phase == SetupPhase.Confirm) {
                Row(Modifier.padding(top = 8.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Button(onClick = actions.confirm) { Text("Confirm account") }
                    OutlinedButton(onClick = actions.pickAnother) { Text("Pick another") }
                }
            }
        }
    }
    when (input.phase) {
        SetupPhase.Confirm, SetupPhase.Automating -> TextButton(onClick = actions.doItMyself) { Text("Do it myself") }
        SetupPhase.Stuck, SetupPhase.Manual -> {
            HorizontalDivider(Modifier.padding(vertical = 8.dp))
            Text(if (input.phase == SetupPhase.Stuck) "mux stopped here. Do the rest on Google's page:" else TakeoutSetupIntro,
                style = MaterialTheme.typography.bodyMedium)
            val left = if (input.phase == SetupPhase.Stuck) setupStepsLeft(input.current) else TakeoutSetupSteps
            val first = TakeoutSetupSteps.size - left.size
            left.forEachIndexed { k, s ->
                Text("${first + k + 1}. $s", style = MaterialTheme.typography.bodyMedium,
                    fontWeight = if (k == 0) FontWeight.SemiBold else FontWeight.Normal, modifier = Modifier.padding(top = 4.dp))
            }
            Text("Then tap Done. Google emails you when the export is ready; mux downloads it automatically.",
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(top = 8.dp))
        }
        else -> {}
    }
}
