package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive

// Person actions in mux (people.md "Hiding, blocking and forgetting", views.md "Person actions"):
// Hide, Block in mux and Forget. None of them reaches a network.

@Serializable
data class PersonMarks(val hidden: Boolean = false, val hiddenTs: Long = 0, val blocked: Boolean = false, val blockedTs: Long = 0)

@Serializable
data class MarkedPerson(
    val personId: Long = 0,
    val name: String = "",
    val avatar: String = "",
    val networks: List<String> = emptyList(),
    val identities: List<String> = emptyList(),
    val hidden: Boolean = false,
    val hiddenTs: Long = 0,
    val blocked: Boolean = false,
    val blockedTs: Long = 0,
)

@Serializable
private data class MarkedPeople(val people: List<MarkedPerson> = emptyList())

@Serializable
data class ForgetIdentity(
    val identityId: Long = 0,
    val network: String = "",
    val name: String = "",
    val handle: String = "",
    val origins: List<String> = emptyList(),
    val kept: String = "",
    val keptRelation: String = "",
)

@Serializable
data class ForgetChat(val conversationId: Long = 0, val network: String = "", val accountId: String = "", val messages: Int = 0)

@Serializable
data class ForgetPlan(
    val personId: Long = 0,
    val name: String = "",
    val identities: List<ForgetIdentity> = emptyList(),
    val chats: List<ForgetChat> = emptyList(),
)

@Serializable
data class ForgetResult(val removed: Int = 0, val kept: Int = 0, val deletedChats: List<Long> = emptyList(), val keptHidden: Boolean = false)

suspend fun Api.personMarks(personId: Long): PersonMarks =
    client.request("person.marks", buildJsonObject { put("person_id", personId) })

suspend fun Api.setPersonMark(personId: Long, mark: String, on: Boolean): PersonMarks =
    client.request("person.mark", buildJsonObject { put("person_id", personId); put("mark", mark); put("on", on) })

suspend fun Api.markedPeople(): List<MarkedPerson> = client.request<MarkedPeople>("person.marked").people

suspend fun Api.unmarkIdentities(identities: List<String>, mark: String) {
    client.call("person.unmark_identities", buildJsonObject {
        put("identities", JsonArray(identities.map { JsonPrimitive(it) })); put("mark", mark)
    })
}

suspend fun Api.forgetPlan(personId: Long): ForgetPlan =
    client.request("person.forget_plan", buildJsonObject { put("person_id", personId) })

suspend fun Api.forgetPerson(personId: Long, deleteHistory: Boolean): ForgetResult =
    client.request("person.forget", buildJsonObject { put("person_id", personId); put("delete_history", deleteHistory) })

const val MarkHidden = "hidden"
const val MarkBlocked = "blocked"

/** The Block in mux confirmation (views.md "Person actions"), naming the person's networks. */
fun blockInMuxText(name: String, networks: List<String>): String {
    val first = name.substringBefore(' ').ifBlank { "this person" }
    val nets = networks.filter { it !in EmailNetworks }.distinct().map(::networkLabel)
    val told = when (nets.size) {
        0 -> "No network is told."
        1 -> "${nets[0]} isn't told."
        else -> nets.dropLast(1).joinToString(", ") + " and " + nets.last() + " aren't told."
    }
    return "Their messages will be kept but won't notify, and their chats stay archived. $told Unblock $first any time " +
        "in Settings › People & contacts › Hidden and blocked."
}

/** Why Forget keeps an identity, as the sheet says it (views.md "Person actions"). */
fun forgetKeptReason(i: ForgetIdentity): String = when (i.kept) {
    "card" -> "In your contacts"
    "directory" -> when (i.keptRelation) {
        "connection" -> "In your ${networkLabel(i.network)} connections"
        "friend" -> "${networkLabel(i.network)} friend"
        "member" -> "Member of a ${networkLabel(i.network)} workspace"
        "address_book" -> "In your phone's contacts"
        else -> "In your ${networkLabel(i.network)} contacts"
    }
    "email" -> "You emailed them"
    "import" -> "From your ${networkLabel(i.network)} import"
    "history" -> "Has chat history"
    "groups" -> "In group chats"
    else -> "Kept"
}

/** How Forget learned an identity it removes. */
fun forgetRemovedReason(i: ForgetIdentity): String =
    if ("lookup" in i.origins) "Looked up by you" else if ("search" in i.origins) "Found by search" else "Chat only"

/** Whether an identity stays, given the history switch. */
fun forgetKeeps(i: ForgetIdentity, deleteHistory: Boolean): Boolean = i.kept.isNotEmpty() && !(deleteHistory && i.kept == "history")

/** "2 chats · 48 messages". */
fun forgetChatsLine(chats: List<ForgetChat>): String {
    val messages = chats.sumOf { it.messages }
    val c = if (chats.size == 1) "1 chat" else "${chats.size} chats"
    val m = if (messages == 1) "1 message" else "$messages messages"
    return "$c · $m"
}

private sealed interface PersonDialog {
    data class Block(val personId: Long, val name: String, val networks: List<String>) : PersonDialog
    data class Forget(val personId: Long, val name: String) : PersonDialog
}

/**
 * The In mux person actions for menus, and their dialogs. [notify] shows a snackbar with an optional
 * Undo; [onForgotten] closes any view of the person after Forget.
 */
class PersonActions(
    private val api: Api,
    private val scope: CoroutineScope,
    private val notify: (message: String, undo: (suspend () -> Unit)?) -> Unit,
    private val onForgotten: (Long) -> Unit = {},
) {
    private var dialog by mutableStateOf<PersonDialog?>(null)
    /** Bumped after every change, so menus reload the marks. */
    var revision by mutableIntStateOf(0)
        private set

    private fun changed() { revision++ }

    fun hide(personId: Long, name: String) = scope.launch {
        val err = runAction { api.setPersonMark(personId, MarkHidden, true) }
        changed()
        if (err != null) notify(err, null) else notify("Hid ${name.ifBlank { "this person" }}") {
            api.setPersonMark(personId, MarkHidden, false); changed()
        }
    }

    fun unhide(personId: Long) = scope.launch {
        notify(runAction { api.setPersonMark(personId, MarkHidden, false) } ?: "Unhidden", null)
        changed()
    }

    fun unblock(personId: Long) = scope.launch {
        notify(runAction { api.setPersonMark(personId, MarkBlocked, false) } ?: "Unblocked in mux", null)
        changed()
    }

    fun askBlock(personId: Long, name: String, networks: List<String>) { dialog = PersonDialog.Block(personId, name, networks) }
    fun askForget(personId: Long, name: String) { dialog = PersonDialog.Forget(personId, name) }

    /** Hide or Unhide, Block in mux or Unblock in mux, and Forget…, for a person's menu. */
    @Composable
    fun MenuItems(personId: Long, name: String, networks: List<String>, dismiss: () -> Unit, withHeader: Boolean = true) {
        if (personId <= 0) return
        val marks by produceState<PersonMarks?>(null, personId, revision) {
            value = try { api.personMarks(personId) } catch (e: Exception) { e.rethrowCancellation(); null }
        }
        val m = marks ?: return
        if (withHeader) MenuSectionLabel("In mux")
        DropdownMenuItem(leadingIcon = menuIcon(if (m.hidden) Glyphs.Eye else Glyphs.EyeOff),
            text = { Text(if (m.hidden) "Unhide" else "Hide") },
            onClick = { dismiss(); if (m.hidden) unhide(personId) else hide(personId, name) })
        DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Block),
            text = { Text(if (m.blocked) "Unblock in mux" else "Block in mux") },
            onClick = { dismiss(); if (m.blocked) unblock(personId) else askBlock(personId, name, networks) })
        DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Delete), text = { Text("Forget…") },
            onClick = { dismiss(); askForget(personId, name) })
    }

    /** Hide and Forget… for a hub row's or search result's long-press menu. */
    @Composable
    fun QuickItems(personId: Long, name: String, dismiss: () -> Unit) {
        if (personId <= 0) return
        DropdownMenuItem(leadingIcon = menuIcon(Glyphs.EyeOff), text = { Text("Hide") },
            onClick = { dismiss(); hide(personId, name) })
        DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Delete), text = { Text("Forget…") },
            onClick = { dismiss(); askForget(personId, name) })
    }

    @Composable
    fun Dialog() {
        when (val d = dialog) {
            null -> {}
            is PersonDialog.Block -> AlertDialog(
                onDismissRequest = { dialog = null },
                title = { Text("Block ${d.name.ifBlank { "this person" }} in mux?") },
                text = { Text(blockInMuxText(d.name, d.networks)) },
                confirmButton = {
                    TextButton(onClick = {
                        dialog = null
                        scope.launch {
                            notify(runAction { api.setPersonMark(d.personId, MarkBlocked, true) } ?: "Blocked in mux", null)
                            changed()
                        }
                    }) { Text("Block in mux") }
                },
                dismissButton = { TextButton(onClick = { dialog = null }) { Text("Cancel") } },
            )
            is PersonDialog.Forget -> ForgetDialog(api, d.personId, d.name, onDismiss = { dialog = null }) { result ->
                dialog = null
                changed()
                notify("Forgot ${d.name.ifBlank { "this person" }}" + if (result.keptHidden) " · what's kept is hidden" else "", null)
                // A forgotten person's synthetic voice goes too (safety.md "Synthetic voices").
                VoiceCloning.engine.deleteVoice(d.personId)
                onForgotten(d.personId)
            }
        }
    }
}

/** A small, untappable group title inside a menu ("In mux"). */
@Composable
fun MenuSectionLabel(text: String) {
    Text(text, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(horizontal = 16.dp, vertical = 6.dp))
}

/** The Forget confirmation sheet (views.md "Person actions"): what is removed and kept, and the history switch. */
@Composable
private fun ForgetDialog(api: Api, personId: Long, name: String, onDismiss: () -> Unit, onDone: (ForgetResult) -> Unit) {
    val scope = rememberCoroutineScope()
    var plan by remember(personId) { mutableStateOf<ForgetPlan?>(null) }
    var error by remember(personId) { mutableStateOf<String?>(null) }
    var deleteHistory by remember(personId) { mutableStateOf(false) }
    var busy by remember(personId) { mutableStateOf(false) }
    LaunchedEffect(personId) {
        error = runAction { plan = api.forgetPlan(personId) }
    }
    val who = name.ifBlank { plan?.name.orEmpty() }.ifBlank { "this person" }
    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        title = { Text("Forget $who?") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                val p = plan
                when {
                    error != null -> Text(error.orEmpty(), color = MaterialTheme.colorScheme.error)
                    p == null -> Text("Checking what mux knows…")
                    else -> {
                        val removed = p.identities.filterNot { forgetKeeps(it, deleteHistory) }
                        val kept = p.identities.filter { forgetKeeps(it, deleteHistory) }
                        Text("Removed", style = MaterialTheme.typography.titleSmall)
                        for (i in removed) Text("${networkLabel(i.network)} · ${i.handle.ifBlank { i.name }} — ${forgetRemovedReason(i)}",
                            style = MaterialTheme.typography.bodySmall)
                        Text("Graph data and suggestions about them", style = MaterialTheme.typography.bodySmall)
                        if (kept.isNotEmpty()) {
                            Text("Kept", style = MaterialTheme.typography.titleSmall)
                            for (i in kept) Text("${networkLabel(i.network)} · ${i.handle.ifBlank { i.name }} — ${forgetKeptReason(i)}",
                                style = MaterialTheme.typography.bodySmall)
                            Text("What's kept stays hidden.", style = MaterialTheme.typography.bodySmall,
                                color = MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                        if (p.chats.isNotEmpty()) {
                            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                                Column(Modifier.weight(1f)) {
                                    Text("Also delete chat history on this device", style = MaterialTheme.typography.bodyMedium)
                                    val nets = p.chats.map { networkLabel(it.network) }.distinct().joinToString(", ")
                                    Text("${forgetChatsLine(p.chats)} · Chats stay on $nets", style = MaterialTheme.typography.bodySmall,
                                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                                }
                                Switch(deleteHistory, onCheckedChange = { deleteHistory = it }, enabled = !busy)
                            }
                        }
                        Text("This can't be undone.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
                    }
                }
            }
        },
        confirmButton = {
            TextButton(enabled = plan != null && !busy, onClick = {
                busy = true
                scope.launch {
                    var result: ForgetResult? = null
                    error = runAction { result = api.forgetPerson(personId, deleteHistory) }
                    busy = false
                    result?.let(onDone)
                }
            }) { Text("Forget", color = MaterialTheme.colorScheme.error) }
        },
        dismissButton = { TextButton(enabled = !busy, onClick = onDismiss) { Text("Cancel") } },
    )
}

/** "Hidden · 2 Dec" or "Blocked in mux · 2 Dec". */
fun markedLine(p: MarkedPerson): String = buildList {
    if (p.blocked) add("Blocked in mux" + if (p.blockedTs > 0) " · " + shortDate(p.blockedTs) else "")
    if (p.hidden) add("Hidden" + if (p.hiddenTs > 0) " · " + shortDate(p.hiddenTs) else "")
}.joinToString(" · ")

/** Settings → People & contacts → Hidden and blocked (views.md "Settings"). */
@Composable
fun HiddenAndBlockedPage(api: Api, onOpenProfile: (Long) -> Unit) {
    val scope = rememberCoroutineScope()
    var reload by remember { mutableIntStateOf(0) }
    var error by remember { mutableStateOf<String?>(null) }
    val people by produceState<List<MarkedPerson>?>(null, reload) {
        value = try { api.markedPeople() } catch (e: Exception) { e.rethrowCancellation(); error = e.message; emptyList() }
    }
    fun undo(p: MarkedPerson, mark: String) = scope.launch {
        error = runAction {
            if (p.personId > 0) api.setPersonMark(p.personId, mark, false) else api.unmarkIdentities(p.identities, mark)
        }
        reload++
    }
    Column(Modifier.fillMaxWidth()) {
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(16.dp)) }
        val list = people
        when {
            list == null -> {}
            list.isEmpty() -> Text("No hidden or blocked people", modifier = Modifier.padding(16.dp),
                color = MaterialTheme.colorScheme.onSurfaceVariant)
            else -> for (p in list) {
                Row(Modifier.fillMaxWidth().clickable(enabled = p.personId > 0) { onOpenProfile(p.personId) }
                    .padding(horizontal = 16.dp, vertical = 10.dp), verticalAlignment = Alignment.CenterVertically) {
                    Avatar(p.name, p.networks.firstOrNull().orEmpty(), p.avatar, api, size = 40)
                    Spacer(Modifier.width(12.dp))
                    Column(Modifier.weight(1f)) {
                        Text(p.name.ifBlank { "Unknown" }, style = MaterialTheme.typography.bodyLarge, maxLines = 1)
                        Text((p.networks.map(::networkLabel) + markedLine(p)).joinToString(" · "),
                            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 2)
                    }
                    if (p.blocked) TextButton(onClick = { undo(p, MarkBlocked) }) { Text("Unblock") }
                    if (p.hidden) TextButton(onClick = { undo(p, MarkHidden) }) { Text("Unhide") }
                }
            }
        }
    }
}
