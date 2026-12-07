package io.most.shared

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.SnackbarDuration
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.SnackbarResult
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.longOrNull

// Pending scheduled messages in a chat (views.md "Pending scheduled messages", outbound.md "Send
// later"): each message waiting to go out sits at the bottom of the timeline as a dimmed, outlined
// outgoing bubble, with the Scheduled screen's actions.

/** What a pending bubble offers; a message already going out offers nothing. */
enum class PendingAction(val label: String) { SendNow("Send now"), Edit("Edit"), ChangeTime("Change time"), Cancel("Cancel") }

/** One pending bubble: the scheduled message and how it shows. */
data class PendingBubble(
    val message: ScheduledSend,
    /** "Sends Tomorrow 9:00", or "Sending…" while it goes out. */
    val label: String,
    val translated: Boolean,
    /** The conversation's network, shown when the view's conversations span several; else null. */
    val network: String?,
) {
    val sending: Boolean get() = message.status == "sending"
    val actions: List<PendingAction> get() = if (sending) emptyList() else PendingAction.entries
}

/**
 * The pending bubbles of [conversationIds] from [list], soonest first. [networks] maps each of the
 * view's conversations to its network; the bubbles name it only when there are several.
 */
fun pendingBubbles(list: List<ScheduledSend>, conversationIds: Set<Long>, networks: Map<Long, String>, now: Long, zone: String): List<PendingBubble> {
    val several = conversationIds.mapNotNull { networks[it]?.ifBlank { null } }.distinct().size > 1
    return list.filter { it.conversationId in conversationIds && (it.status == "pending" || it.status == "sending") }
        .sortedWith(compareBy({ it.dueTs }, { it.id }))
        .map { m ->
            PendingBubble(
                message = m,
                label = if (m.status == "sending") "Sending…" else "Sends " + snoozeTimeLabel(m.dueTs, now, zone),
                translated = m.original.isNotBlank(),
                network = networks[m.conversationId]?.takeIf { several },
            )
        }
}

/** Whether a scheduled.changed event concerns [conversationIds]: it names one of them, or names none. */
fun pendingSendsChanged(event: JsonObject, conversationIds: Set<Long>): Boolean {
    val named = (event["conversation_ids"] as? JsonArray)?.mapNotNull { (it as? JsonPrimitive)?.longOrNull } ?: return true
    return named.isEmpty() || named.any { it in conversationIds }
}

/** The snackbar after scheduling: "Scheduled for Tomorrow 9:00", or "Rescheduled for …" after an edit. */
fun scheduledConfirmation(dueTs: Long, edited: Boolean, now: Long, zone: String): String =
    (if (edited) "Rescheduled for " else "Scheduled for ") + snoozeTimeLabel(dueTs, now, zone)

/** A chat's pending scheduled messages, the edit in progress, and the scheduling snackbar. */
class PendingSends internal constructor(private val api: Api, private val scope: CoroutineScope) {
    var list by mutableStateOf<List<ScheduledSend>>(emptyList())
        private set
    /** The pending message the composer is editing; Send saves the change in its place. */
    var editing by mutableStateOf<ScheduledSend?>(null)
    /** Changes each time Edit is chosen, so the composer re-enters send-later mode. */
    var editRequest by mutableStateOf(0)
        private set
    var error by mutableStateOf<String?>(null)
    val snackbar = SnackbarHostState()
    internal var conversationIds: Set<Long> = emptySet()

    suspend fun reload() {
        list = try { api.scheduledList(conversationIds) } catch (e: Exception) { e.rethrowCancellation(); list }
    }

    /**
     * Schedules [text] on [conversationId] for [dueTs], or saves the edit in progress in its place,
     * then confirms with a snackbar: Undo cancels a new one (views.md "Composer").
     */
    suspend fun schedule(conversationId: Long, text: String, dueTs: Long, original: String = "") {
        val edit = editing
        val m = if (edit != null) api.scheduleUpdate(edit.id, text, dueTs) else api.scheduleSend(conversationId, text, dueTs, original)
        editing = null
        reload()
        val zone = localZoneId()
        scope.launch {
            snackbar.currentSnackbarData?.dismiss()
            val r = snackbar.showSnackbar(scheduledConfirmation(m.dueTs, edit != null, nowMillis(), zone),
                actionLabel = if (edit == null) "Undo" else null, duration = SnackbarDuration.Short)
            if (r == SnackbarResult.ActionPerformed) {
                error = runAction { api.scheduleCancel(m.id) }
                reload()
            }
        }
    }

    /** Starts editing [m] in the composer, in send-later mode at its time. */
    fun startEdit(m: ScheduledSend) {
        editing = m
        editRequest++
    }

    internal fun act(block: suspend () -> Unit) = scope.launch {
        error = runAction(block)
        reload()
    }

    fun sendNow(m: ScheduledSend) = act { api.scheduleSendNow(m.id) }
    fun changeTime(m: ScheduledSend, dueTs: Long) = act { api.scheduleUpdate(m.id, m.text, dueTs) }
    fun cancel(m: ScheduledSend) = act { api.scheduleCancel(m.id) }
}

/** The pending scheduled messages of [conversationIds], following the core's scheduled.changed events. */
@Composable
fun rememberPendingSends(api: Api, conversationIds: Set<Long>): PendingSends {
    val scope = rememberCoroutineScope()
    val state = remember { PendingSends(api, scope) }
    state.conversationIds = conversationIds
    LaunchedEffect(conversationIds) {
        state.reload()
        api.client.events.collect { if (it.type() == "scheduled.changed" && pendingSendsChanged(it, conversationIds)) state.reload() }
    }
    return state
}

/**
 * The pending bubbles at the bottom of a timeline. [networks] maps the view's conversations to
 * their networks; [onEdit] puts a message back in the composer (on its conversation).
 */
@Composable
fun PendingSendBubbles(state: PendingSends, networks: Map<Long, String>, onEdit: (ScheduledSend) -> Unit) {
    val zone = remember { localZoneId() }
    val bubbles = pendingBubbles(state.list, state.conversationIds, networks, MinuteClock.now, zone)
    if (bubbles.isEmpty()) return
    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        for (b in bubbles) PendingSendBubble(state, b, onEdit)
        state.error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
    }
}

@OptIn(ExperimentalFoundationApi::class, ExperimentalMaterial3Api::class)
@Composable
private fun PendingSendBubble(state: PendingSends, b: PendingBubble, onEdit: (ScheduledSend) -> Unit) {
    var menu by remember { mutableStateOf(false) }
    var confirmCancel by remember { mutableStateOf(false) }
    var changingTime by remember { mutableStateOf(false) }
    val shape = RoundedCornerShape(18.dp)
    val color = MaterialTheme.colorScheme.onSurfaceVariant
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
        Column(Modifier.widthIn(max = 300.dp), horizontalAlignment = Alignment.End) {
            Box {
                Text(b.message.text, style = MaterialTheme.typography.bodyLarge, modifier = Modifier.clip(shape)
                    .border(1.dp, MaterialTheme.colorScheme.outline, shape)
                    .combinedClickable(enabled = b.actions.isNotEmpty(), onClickLabel = "Scheduled message actions",
                        onClick = { menu = true }, onLongClick = { menu = true })
                    .padding(horizontal = 12.dp, vertical = 8.dp).alpha(0.7f))
                DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                    for (a in b.actions) DropdownMenuItem(text = { Text(a.label) }, onClick = {
                        menu = false
                        when (a) {
                            PendingAction.SendNow -> state.sendNow(b.message)
                            PendingAction.Edit -> onEdit(b.message)
                            PendingAction.ChangeTime -> changingTime = true
                            PendingAction.Cancel -> confirmCancel = true
                        }
                    })
                }
            }
            Row(Modifier.padding(start = 8.dp, end = 8.dp, top = 2.dp), verticalAlignment = Alignment.CenterVertically) {
                Icon(Glyphs.Clock, contentDescription = null, tint = color, modifier = Modifier.size(12.dp))
                Spacer(Modifier.width(4.dp))
                Text(b.label, style = MaterialTheme.typography.labelSmall, color = color,
                    modifier = Modifier.weight(1f, fill = false), maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (b.translated) {
                    Spacer(Modifier.width(6.dp))
                    Icon(Glyphs.Translate, contentDescription = "Translated", tint = color, modifier = Modifier.size(12.dp))
                }
                b.network?.let {
                    Spacer(Modifier.width(6.dp))
                    MessageSourceIcon(it, null)
                }
            }
        }
    }
    if (confirmCancel) {
        AlertDialog(onDismissRequest = { confirmCancel = false },
            title = { Text("Cancel this scheduled message?") },
            text = { Text("It will not be sent.") },
            confirmButton = { TextButton(onClick = { confirmCancel = false; state.cancel(b.message) }) { Text("Cancel message") } },
            dismissButton = { TextButton(onClick = { confirmCancel = false }) { Text("Keep") } })
    }
    if (changingTime) {
        SendTimeSheet(b.message.dueTs, onPicked = { changingTime = false; state.changeTime(b.message, it) }, onDismiss = { changingTime = false })
    }
}

/** Change time: the composer's send-later presets and Custom…; a time in the past is refused. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SendTimeSheet(initial: Long, onPicked: (Long) -> Unit, onDismiss: () -> Unit) {
    val zone = remember { localZoneId() }
    val now = MinuteClock.now
    var custom by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    fun pick(ts: Long) {
        error = sendTimeError(ts, nowMillis())
        if (error == null) onPicked(ts)
    }
    if (custom) {
        SendTimePicker(initialMillis = initial, onDismiss = { custom = false }, onPicked = { custom = false; pick(it) })
        return
    }
    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp).padding(bottom = 24.dp)) {
            Text("Send at", style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.onSurfaceVariant)
            Text(snoozeTimeLabel(initial, now, zone), style = MaterialTheme.typography.headlineSmall,
                modifier = Modifier.padding(top = 4.dp, bottom = 8.dp))
            for (p in sendLaterPresets(now, zone)) {
                Row(Modifier.fillMaxWidth().clickable { pick(p.ts) }.padding(horizontal = 8.dp, vertical = 12.dp)) {
                    Text(p.label, modifier = Modifier.weight(1f))
                    Text(snoozeTimeLabel(p.ts, now, zone), style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
            Row(Modifier.fillMaxWidth().clickable { custom = true }.padding(horizontal = 8.dp, vertical = 12.dp)) {
                Text("Custom…")
            }
            error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
        }
    }
}
