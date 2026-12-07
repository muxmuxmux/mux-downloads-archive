package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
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
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Checkbox
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FloatingActionButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.Channel.Factory.CONFLATED
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// User labels on chats and people (views.md "Labels"): the API, the Labels screen, the label picker
// and the dots and rail entries that show them.

@Serializable
data class Label(val id: Long, val name: String = "", val color: String = "gray", val threads: Int = 0)

@Serializable
data class LabelList(val labels: List<Label> = emptyList(), val colors: List<String> = emptyList())

/** The fixed palette, in the core's order (store.LabelColors). */
val labelPalette = listOf("red", "orange", "yellow", "green", "teal", "blue", "purple", "gray")

fun labelColor(name: String): Color = when (name) {
    "red" -> Color(0xFFE5484D)
    "orange" -> Color(0xFFF76B15)
    "yellow" -> Color(0xFFE2B714)
    "green" -> Color(0xFF30A46C)
    "teal" -> Color(0xFF12A594)
    "blue" -> Color(0xFF3E63DD)
    "purple" -> Color(0xFF8E4EC6)
    else -> Color(0xFF8B8D98)
}

suspend fun Api.labels(): List<Label> = client.request<LabelList>("labels.list").labels

suspend fun Api.createLabel(name: String, color: String): Label =
    client.request("labels.create", buildJsonObject { put("name", name); put("color", color) })

suspend fun Api.updateLabel(id: Long, name: String, color: String) {
    client.call("labels.update", buildJsonObject { put("id", id); put("name", name); put("color", color) })
}

suspend fun Api.deleteLabel(id: Long) {
    client.call("labels.delete", buildJsonObject { put("id", id) })
}

suspend fun Api.setThreadLabels(threadId: String?, conversationId: Long, labelIds: List<Long>): ThreadState =
    client.request("thread.set_labels", JsonObject(
        (if (!threadId.isNullOrEmpty()) mapOf("thread_id" to JsonPrimitive(threadId)) else mapOf("conversation_id" to JsonPrimitive(conversationId))) +
            ("label_ids" to JsonArray(labelIds.map { JsonPrimitive(it) })),
    ))

@Composable
fun LabelDot(color: String, size: Int = 8) {
    Box(Modifier.size(size.dp).clip(CircleShape).background(labelColor(color)))
}

/** A hub row's labels: one small dot per label, after the network glyphs. */
@Composable
fun LabelDots(colors: List<String>) {
    if (colors.isEmpty()) return
    Row(horizontalArrangement = Arrangement.spacedBy(3.dp), verticalAlignment = Alignment.CenterVertically,
        modifier = Modifier.padding(start = 6.dp)) {
        for (c in colors) LabelDot(c, 7)
    }
}

/** The rail's Labels section entries (views.md "Channel rail"). */
fun labelRailChannels(labels: List<Label>): List<RailChannel> =
    labels.map { RailChannel("label:${it.id}", it.name, network = "", labelId = it.id, color = it.color) }

/** The colour choices, as a row of dots. */
@Composable
private fun ColorChoices(selected: String, onPick: (String) -> Unit) {
    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        for (c in labelPalette) {
            Box(Modifier.size(28.dp).clip(CircleShape).background(labelColor(c))
                .then(if (c == selected) Modifier.border(3.dp, MaterialTheme.colorScheme.onSurface, CircleShape) else Modifier)
                .clickable { onPick(c) })
        }
    }
}

/** Create or edit one label: name and colour. */
@Composable
fun LabelEditDialog(initial: Label?, onSave: (name: String, color: String) -> Unit, onDelete: (() -> Unit)? = null, onDismiss: () -> Unit) {
    var name by remember { mutableStateOf(initial?.name ?: "") }
    var color by remember { mutableStateOf(initial?.color ?: labelPalette[5]) }
    var confirmDelete by remember { mutableStateOf(false) }
    if (confirmDelete && initial != null && onDelete != null) {
        AlertDialog(onDismissRequest = { confirmDelete = false },
            title = { Text("Delete “${initial.name}”?") },
            text = { Text("The label is removed from ${initial.threads} chats. No chat is deleted.") },
            confirmButton = { TextButton(onClick = onDelete) { Text("Delete") } },
            dismissButton = { TextButton(onClick = { confirmDelete = false }) { Text("Cancel") } })
        return
    }
    AlertDialog(onDismissRequest = onDismiss,
        title = { Text(if (initial == null) "New label" else "Edit label") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
                OutlinedTextField(value = name, onValueChange = { name = it.take(40) }, singleLine = true, label = { Text("Name") })
                ColorChoices(color) { color = it }
                if (initial != null && onDelete != null) {
                    TextButton(onClick = { confirmDelete = true }) { Text("Delete label", color = MaterialTheme.colorScheme.error) }
                }
            }
        },
        confirmButton = { TextButton(enabled = name.isNotBlank(), onClick = { onSave(name.trim(), color) }) { Text("Save") } },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } })
}

/** What labels are for, at the top of the Labels screen and in an empty Labels… picker (views.md "Labels"). */
const val LabelsExplainer = "Labels are your own tags for chats and people, like Family or Climbing. A label works " +
    "across every network, so labelling a person tags their WhatsApp, Telegram and email together. Use them to " +
    "filter the inbox from the sidebar, or as the recipient list for a broadcast. Labels stay on this device and " +
    "never reach the networks."

/** How to add the first label, on the Labels screen while there is none. */
const val LabelsHint = "Long-press a chat → Labels… to add one, or tap New label."

/**
 * Labels… for a thread: every label with a check box, and New label…. Saving makes the checked
 * labels exactly the thread's labels.
 */
@Composable
fun LabelPickerDialog(api: Api, threadId: String?, conversationId: Long, onDone: () -> Unit) {
    var all by remember { mutableStateOf<List<Label>?>(null) }
    var checked by remember { mutableStateOf<Set<Long>>(emptySet()) }
    var creating by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(threadId, conversationId) {
        try {
            all = api.labels()
            checked = api.threadState(threadId, conversationId).labels.toSet()
        } catch (e: Exception) {
            e.rethrowCancellation(); error = e.message; all = emptyList()
        }
    }
    if (creating) {
        LabelEditDialog(null, onDismiss = { creating = false }, onSave = { name, color ->
            scope.launch {
                try {
                    val l = api.createLabel(name, color)
                    all = (all ?: emptyList()) + l
                    checked = checked + l.id
                    creating = false
                } catch (e: Exception) { e.rethrowCancellation(); error = e.message; creating = false }
            }
        })
        return
    }
    AlertDialog(onDismissRequest = onDone,
        title = { Text("Labels") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState())) {
                error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
                val list = all
                if (list == null) Text("Loading…")
                else if (list.isEmpty()) Text("No labels yet. $LabelsExplainer", style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
                for (l in list.orEmpty()) {
                    Row(Modifier.fillMaxWidth().clickable { checked = if (l.id in checked) checked - l.id else checked + l.id },
                        verticalAlignment = Alignment.CenterVertically) {
                        Checkbox(checked = l.id in checked, onCheckedChange = { checked = if (it) checked + l.id else checked - l.id })
                        LabelDot(l.color, 10)
                        Text("  " + l.name)
                    }
                }
                TextButton(onClick = { creating = true }) { Text("New label…") }
            }
        },
        confirmButton = {
            TextButton(onClick = {
                scope.launch {
                    try { api.setThreadLabels(threadId, conversationId, checked.toList()); onDone() }
                    catch (e: Exception) { e.rethrowCancellation(); error = e.message }
                }
            }) { Text("Save") }
        },
        dismissButton = { TextButton(onClick = onDone) { Text("Cancel") } })
}

/** The Labels screen (views.md "Labels"): create, rename, recolour and delete labels. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun LabelsScreen(api: Api, onBack: () -> Unit, onOpenLabel: (Label) -> Unit = {}) {
    var labels by remember { mutableStateOf<List<Label>?>(null) }
    var editing by remember { mutableStateOf<Label?>(null) }
    var creating by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val refresh = remember { Channel<Unit>(CONFLATED) }
    LaunchedEffect(api) {
        launch { api.client.events.collect { if (it.type() == "hub.changed") refresh.trySend(Unit) } }
        refresh.trySend(Unit)
        refresh.receiveAsFlow().collect {
            labels = try { api.labels() } catch (e: Exception) { e.rethrowCancellation(); error = e.message; labels ?: emptyList() }
            delay(300)
        }
    }
    fun act(block: suspend () -> Unit) {
        scope.launch {
            try { block(); error = null; editing = null; creating = false; refresh.trySend(Unit) }
            catch (e: Exception) { e.rethrowCancellation(); error = e.message }
        }
    }
    Scaffold(topBar = {
        TopAppBar(title = { Text("Labels") }, navigationIcon = { BackIconButton(onBack) })
    }, floatingActionButton = {
        FloatingActionButton(onClick = { creating = true }) { Icon(Glyphs.Add, contentDescription = "New label", modifier = Modifier.size(24.dp)) }
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize()) {
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(12.dp)) }
            val list = labels
            // What labels are for, always at the top (views.md "Labels").
            Text(LabelsExplainer, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(horizontal = 16.dp, vertical = 12.dp))
            when {
                list == null -> Text("Loading…", modifier = Modifier.padding(16.dp))
                list.isEmpty() -> Text(LabelsHint, style = MaterialTheme.typography.bodyMedium,
                    modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
                else -> LazyColumn(Modifier.fillMaxSize()) {
                    items(list, key = { it.id }) { l ->
                        Row(Modifier.fillMaxWidth().clickable { onOpenLabel(l) }.padding(horizontal = 16.dp, vertical = 12.dp),
                            verticalAlignment = Alignment.CenterVertically) {
                            LabelDot(l.color, 14)
                            Spacer(Modifier.width(12.dp))
                            Column(Modifier.weight(1f)) {
                                Text(l.name)
                                Text(if (l.threads == 1) "1 chat" else "${l.threads} chats", style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant)
                            }
                            TextButton(onClick = { editing = l }) { Text("Edit") }
                        }
                        HorizontalDivider(thickness = 0.5.dp)
                    }
                }
            }
        }
    }
    if (creating) LabelEditDialog(null, onDismiss = { creating = false }, onSave = { n, c -> act { api.createLabel(n, c) } })
    editing?.let { l ->
        LabelEditDialog(l, onDismiss = { editing = null },
            onSave = { n, c -> act { api.updateLabel(l.id, n, c) } },
            onDelete = { act { api.deleteLabel(l.id) } })
    }
}
