package io.most.shared

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.Channel.Factory.CONFLATED
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// User-curated thread state (views.md "Drafts", "Archive", "Reminders and snooze"): the composer
// draft hook, the thread menu, the Snooze sheet and the rail's counts.

/** A thread's snooze; [firedTs] is set once it came due. */
@Serializable
data class ReminderInfo(val dueTs: Long = 0, val notify: Boolean = false, val archive: Boolean = false, val createdTs: Long = 0, val firedTs: Long = 0)

@Serializable
data class ThreadState(val threadId: String = "", val archived: Boolean = false, val reminder: ReminderInfo? = null, val labels: List<Long> = emptyList())

@Serializable
internal data class ComposerDraft(
    val text: String = "",
    @SerialName("mention_context") val mentionContext: ChatMentionContext? = null,
)

/** Names a thread, or the thread of a conversation. */
private fun threadParams(threadId: String?, conversationId: Long): JsonObject = buildJsonObject {
    if (!threadId.isNullOrEmpty()) put("thread_id", threadId) else put("conversation_id", conversationId)
}

private suspend fun Api.composerDraft(threadId: String?, conversationId: Long): ComposerDraft =
    client.request("draft.get", threadParams(threadId, conversationId))

private suspend fun Api.setComposerDraft(threadId: String?, conversationId: Long, draft: ComposerDraft) {
    val params = buildJsonObject {
        threadParams(threadId, conversationId).forEach { (key, value) -> put(key, value) }
        put("text", draft.text)
        draft.mentionContext?.let { put("mention_context", Json.encodeToJsonElement(it)) }
    }
    client.call("draft.set", params)
}

/** Adds shared text to a thread's or conversation's draft, after what is already there (views.md "Sharing to mux"). */
internal suspend fun Api.addSharedToDraft(threadId: String?, conversationId: Long, text: String) {
    if (text.isBlank()) return
    val saved = composerDraft(threadId, conversationId)
    val merged = draftWithShared(saved.text, text)
    if (merged == saved.text) return
    setComposerDraft(threadId, conversationId, ComposerDraft(merged, saved.mentionContext?.updated(saved.text, merged)))
}

suspend fun Api.threadState(threadId: String?, conversationId: Long = 0): ThreadState =
    client.request("thread.state", threadParams(threadId, conversationId))

suspend fun Api.archive(threadId: String?, conversationId: Long = 0): ThreadState =
    client.request("thread.archive", threadParams(threadId, conversationId))

suspend fun Api.unarchive(threadId: String?, conversationId: Long = 0): ThreadState =
    client.request("thread.unarchive", threadParams(threadId, conversationId))

/** Snoozes the thread until [dueTs]: hidden until then, with a notification at that time. */
suspend fun Api.snooze(threadId: String?, conversationId: Long, dueTs: Long): ThreadState =
    client.request("reminder.set", JsonObject(threadParams(threadId, conversationId) + buildJsonObject {
        put("due_ts", dueTs)
    }))

suspend fun Api.clearReminder(threadId: String?, conversationId: Long = 0): ThreadState =
    client.request("reminder.clear", threadParams(threadId, conversationId))

// ---- drafts ----

/** Draft writes outlive the screen, so text typed just before leaving is still saved. */
private val draftScope = CoroutineScope(SupervisorJob() + Dispatchers.Default)

/** A composer's text that the core keeps as a draft (views.md "Drafts"). */
class DraftState internal constructor(private val save: (ComposerDraft) -> Unit) : MutableState<String> {
    internal val local = mutableStateOf(ComposerDraft())
    internal var touched = false
    internal val mentionContext get() = local.value.mentionContext

    override var value: String
        get() = local.value.text
        set(text) {
            setComposerText(text, mentionContext?.updated(value, text))
        }

    internal fun setComposerText(text: String, mentions: ChatMentionContext?) {
        val draft = ComposerDraft(text, mentions)
        if (draft == local.value) return
        touched = true
        local.value = draft
        save(draft)
    }

    override fun component1(): String = value
    override fun component2(): (String) -> Unit = { value = it }
}

/**
 * The composer text of a thread ([threadId]: the person view, a merged group) or a conversation
 * (the channel view), restored from its draft and saved as it changes. Setting it to "" (after a
 * send) deletes the draft.
 */
@Composable
fun rememberDraft(api: Api, threadId: String? = null, conversationId: Long = 0): DraftState {
    // A share into an open composer reloads its draft, which then holds the shared text.
    val state = remember(api, threadId, conversationId, ShareLaunch.revision) {
        val lock = Mutex() // fair, so writes reach the core in typing order
        DraftState { draft ->
            draftScope.launch(start = CoroutineStart.UNDISPATCHED) {
                lock.withLock { runCatching { api.setComposerDraft(threadId, conversationId, draft) } }
            }
        }
    }
    LaunchedEffect(state) {
        val saved = runCatching { api.composerDraft(threadId, conversationId) }.getOrDefault(ComposerDraft())
        if (!state.touched) state.local.value = saved
    }
    return state
}

// ---- snooze ----

/** Snooze… on a thread menu, or "Change snooze time…" while a snooze is pending (views.md "Long-press menu"). */
fun snoozeMenuLabel(reminder: ReminderInfo?): String =
    if (reminder != null && reminder.dueTs > 0 && reminder.firedTs == 0L) "Change snooze time…" else "Snooze…"

/** What the thread menu's dialog is choosing. */
enum class ThreadDialog { Snooze, Labels }

/**
 * The thread actions shared by hub rows and screen headers: Snooze…, Unsnooze or Clear, Labels…,
 * Archive and Unarchive. [MenuItems] go into a menu; [Dialogs] must stay composed outside it.
 */
class ThreadActions internal constructor(private val api: Api, private val scope: CoroutineScope, private val onChanged: () -> Unit) {
    internal var dialog by mutableStateOf<Pair<String?, Pair<Long, ThreadDialog>>?>(null)
    var error by mutableStateOf<String?>(null)
        internal set

    internal fun act(block: suspend () -> Unit) {
        scope.launch {
            try { block(); error = null; onChanged() } catch (e: Exception) { error = e.message }
        }
    }

    /** Menu entries for a thread ([threadId]) or the thread of [conversationId]. */
    @Composable
    fun MenuItems(threadId: String?, conversationId: Long, archived: Boolean, reminder: ReminderInfo?, dismiss: () -> Unit) {
        if (reminder != null) {
            // Unsnooze while pending; Clear removes the mark once it has come due.
            DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Undo), text = { Text(if (reminder.firedTs > 0) "Clear" else "Unsnooze") },
                onClick = { dismiss(); act { api.clearReminder(threadId, conversationId) } })
        }
        DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Snooze), text = { Text(snoozeMenuLabel(reminder)) },
            onClick = { dismiss(); dialog = threadId to (conversationId to ThreadDialog.Snooze) })
        DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Tag), text = { Text("Labels…") }, onClick = { dismiss(); dialog = threadId to (conversationId to ThreadDialog.Labels) })
        if (archived) {
            DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Archive), text = { Text("Unarchive") }, onClick = { dismiss(); act { api.unarchive(threadId, conversationId) } })
        } else {
            DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Archive), text = { Text("Archive") }, onClick = { dismiss(); act { api.archive(threadId, conversationId) } })
        }
    }

    @Composable
    fun Dialogs() {
        val d = dialog ?: return
        val (threadId, rest) = d
        val (conversationId, mode) = rest
        if (mode == ThreadDialog.Labels) {
            LabelPickerDialog(api, threadId, conversationId, onDone = { dialog = null; onChanged() })
            return
        }
        SnoozeSheet(
            onSnooze = { ts ->
                dialog = null
                act { api.snooze(threadId, conversationId, ts) }
            },
            onDismiss = { dialog = null })
    }
}

@Composable
fun rememberThreadActions(api: Api, onChanged: () -> Unit = {}): ThreadActions {
    val scope = rememberCoroutineScope()
    return remember(api) { ThreadActions(api, scope, onChanged) }
}

/** The "…" menu in a screen header: the thread actions for a thread or a conversation's thread. */
@Composable
fun ThreadMenuButton(api: Api, threadId: String? = null, conversationId: Long = 0, extra: @Composable ((dismiss: () -> Unit) -> Unit)? = null) {
    var state by remember { mutableStateOf<ThreadState?>(null) }
    var open by remember { mutableStateOf(false) }
    val reload = remember { Channel<Unit>(CONFLATED) }
    val actions = rememberThreadActions(api) { reload.trySend(Unit) }
    LaunchedEffect(threadId, conversationId) {
        launch { api.client.events.collect { if (it.isPeopleEvent()) reload.trySend(Unit) } }
        reload.trySend(Unit)
        reload.receiveAsFlow().collect {
            state = runCatching { api.threadState(threadId, conversationId) }.getOrNull()
            delay(200)
        }
    }
    Box {
        IconButton(onClick = { open = true }) { Icon(Glyphs.More, contentDescription = "Chat actions", modifier = Modifier.size(22.dp)) }
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            val s = state
            actions.MenuItems(s?.threadId ?: threadId, conversationId, s?.archived == true, s?.reminder) { open = false }
            extra?.invoke { open = false }
        }
    }
    actions.Dialogs()
}

/** The hub row's snooze mark: "Snoozed" once due, otherwise "Snoozed until <time>". */
fun reminderLabel(r: ReminderInfo?): String? = when {
    r == null -> null
    r.firedTs > 0 -> "Snoozed"
    else -> "Snoozed until ${friendlyTime(r.dueTs, MinuteClock.now)}"
}

/** The number of pending snoozes and of pending scheduled messages, for the rail (views.md "Channel rail"). */
data class RailCounts(val snoozed: Int = 0, val scheduled: Int = 0,
    /** Pending requests, and whether Requests has anything at all (requests.md "In the hub and the rail"). */
    val requests: Int = 0, val requestsShown: Boolean = false)

/** Keeps [RailCounts] current: snoozes on hub changes, scheduled messages on their own changes. */
@Composable
fun rememberRailCounts(api: Api, profileId: String?): androidx.compose.runtime.State<RailCounts> {
    val counts = remember(api, profileId) { mutableStateOf(RailCounts()) }
    LaunchedEffect(api, profileId) {
        val refresh = Channel<Unit>(CONFLATED)
        launch { api.client.events.collect { if (it.type() in HubEvents || it.type() == "scheduled.changed" || it.type() in RequestEvents ||
            it.type() == TrackingChangedEvent) refresh.trySend(Unit) } }
        refresh.trySend(Unit)
        refresh.receiveAsFlow().collect {
            AppForeground.await() // no core reads while the app is in the background; one refresh on return
            val snoozed = runCatching { api.threads(HubFilter(snoozedOnly = true, profileId = profileId)).size }
                .getOrElse { counts.value.snoozed }
            val scheduled = runCatching { api.scheduledList(profileId).count { it.status == "pending" } }.getOrElse { counts.value.scheduled }
            val requests = runCatching { api.requests(profileId) }.getOrNull()
            counts.value = RailCounts(snoozed, scheduled, requests = requests?.count ?: counts.value.requests,
                requestsShown = requests?.let { it.requests.isNotEmpty() || it.notInContacts.isNotEmpty() } ?: counts.value.requestsShown)
            delay(2000) // at most one count every two seconds while history is syncing
        }
    }
    return counts
}
