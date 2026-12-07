package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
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
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.joinAll
import kotlinx.coroutines.launch

/** The group profile's per-conversation translation settings, shared with the composer. */
@Composable
fun TranslationSettingsSection(api: Api, conversationIds: List<Long>) {
    if (!LanguageTools.translation.available || conversationIds.isEmpty()) return
    val st = api.itemTextState
    LaunchedEffect(conversationIds) { st.loadGlobal(); conversationIds.forEach { st.loadConversation(it) } }
    val prefs = st.conversationPrefs[conversationIds.first()] ?: emptyMap()
    fun set(key: String, value: String) = conversationIds.forEach { st.setConversation(it, key, value) }
    val targets = availableTargets()

    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp)) {
        HorizontalDivider()
        Text("Translation", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 8.dp))

        Text("Incoming", style = MaterialTheme.typography.labelLarge, modifier = Modifier.padding(top = 8.dp))
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text("From ")
            Choice(prefs[TranslatePrefs.INCOMING_FROM]?.let { languageName(it) } ?: "Detect",
                listOf<String?>(null) + availableSources().sortedBy { languageName(it) }, { it?.let { l -> languageName(l) } ?: "Detect" }) {
                set(TranslatePrefs.INCOMING_FROM, it ?: "")
            }
            Text(" to ")
            Choice(languageName(prefs[TranslatePrefs.INCOMING_TO] ?: st.translationTarget()), targets.sortedBy { languageName(it) }, { languageName(it) }) {
                set(TranslatePrefs.INCOMING_TO, it)
            }
        }
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Text("Always translate incoming", Modifier.weight(1f))
            Switch(checked = prefs[TranslatePrefs.INCOMING] == "1", onCheckedChange = { set(TranslatePrefs.INCOMING, if (it) "1" else "") })
        }

        Text("Outgoing", style = MaterialTheme.typography.labelLarge, modifier = Modifier.padding(top = 8.dp))
        val sendTo = prefs[TranslatePrefs.SEND] ?: prefs[TranslatePrefs.SEND_LAST]
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text("From ")
            Choice(prefs[TranslatePrefs.SEND_FROM]?.let { languageName(it) } ?: "Detect",
                listOf<String?>(null) + targets.sortedBy { languageName(it) }, { it?.let { l -> languageName(l) } ?: "Detect" }) {
                set(TranslatePrefs.SEND_FROM, it ?: "")
            }
            Text(" to ")
            Choice(sendTo?.let { languageName(it) } ?: "Choose", targets.sortedBy { languageName(it) }, { languageName(it) }) {
                set(TranslatePrefs.SEND_LAST, it)
                if (prefs[TranslatePrefs.SEND] != null) set(TranslatePrefs.SEND, it)
            }
        }
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Text("Always translate when sending", Modifier.weight(1f))
            Switch(checked = prefs[TranslatePrefs.SEND] != null, enabled = sendTo != null,
                onCheckedChange = { on -> set(TranslatePrefs.SEND, if (on) sendTo ?: "" else "") })
        }
    }
}

/** One pair for both directions, applied to the person's existing 1:1 conversations. */
@Composable
internal fun ContactTranslationDialog(
    api: Api,
    conversationIds: List<Long>,
    inferredLanguage: String?,
    onDismiss: () -> Unit,
) {
    val st = api.itemTextState
    var loading by remember(conversationIds) { mutableStateOf(true) }
    var saving by remember(conversationIds) { mutableStateOf(false) }
    var saveError by remember(conversationIds) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    var choice by remember(conversationIds) { mutableStateOf<ContactTranslationSettings?>(null) }
    LaunchedEffect(api, conversationIds) {
        st.loadGlobal()
        conversationIds.mapNotNull(st::loadConversation).joinAll()
        if (conversationIds.all { it in st.conversationPrefs }) {
            val loaded = conversationIds.map { ContactTranslationSettings.from(st.conversationPrefs.getValue(it)) }
            choice = loaded.first().copy(theirLanguage = loaded.firstNotNullOfOrNull { it.theirLanguage })
        }
        loading = false
    }
    val preferences = choice
    val defaultLanguage = st.translationTarget()
    val languages = availableTargets().sortedBy(::languageName)
    val inferredTarget = inferredLanguage?.takeIf { it in languages }
    AlertDialog(
        onDismissRequest = { if (!saving) onDismiss() },
        title = { Text("Translation") },
        text = {
            if (saving) {
                Text("Saving…")
            } else if (preferences == null) {
                Text(if (loading) "Loading…" else "Couldn’t load translation settings")
            } else {
                val mine = preferences.myLanguage ?: defaultLanguage
                val theirs = preferences.effectiveLanguage(inferredTarget)
                val canTranslateToThem = theirs != null && theirs != mine
                val automatic = (preferences.automaticTarget ?: inferredTarget)?.let { "Automatic · ${languageName(it)}" }
                    ?: "Automatic · Detect from message"
                Column(Modifier.fillMaxWidth()) {
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        Text("My language", Modifier.weight(1f))
                        Choice(languageName(mine), languages, ::languageName) {
                            choice = preferences.copy(myLanguage = it)
                        }
                    }
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        Text("Their language", Modifier.weight(1f))
                        Choice(preferences.theirLanguage?.let(::languageName) ?: automatic,
                            listOf(null) + languages, { it?.let(::languageName) ?: automatic }) {
                            choice = preferences.copy(theirLanguage = it, automaticTarget = null)
                        }
                    }
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        Text("Always translate incoming", Modifier.weight(1f))
                        Switch(checked = preferences.alwaysIncoming, onCheckedChange = {
                            choice = preferences.copy(alwaysIncoming = it)
                        })
                    }
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        Text("Always translate when sending", Modifier.weight(1f))
                        Switch(checked = canTranslateToThem && preferences.alwaysOutgoing, enabled = canTranslateToThem,
                            onCheckedChange = { choice = preferences.copy(alwaysOutgoing = it) })
                    }
                    if (saveError) Text("Couldn’t save all translation settings. Try again.", color = MaterialTheme.colorScheme.error)
                }
            }
        },
        confirmButton = {
            if (preferences != null) TextButton(enabled = !saving, onClick = {
                saving = true
                saveError = false
                scope.launch {
                    try {
                        val values = preferences.preferences(defaultLanguage, inferredTarget)
                        for (id in conversationIds) st.saveConversationPrefs(id, values)
                        onDismiss()
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        saveError = true
                    } finally {
                        saving = false
                    }
                }
            }) { Text("Save") }
        },
        dismissButton = { TextButton(onClick = onDismiss, enabled = !saving) { Text("Cancel") } },
    )
}

@Composable
private fun <T> Choice(label: String, options: List<T>, name: (T) -> String, onPick: (T) -> Unit) {
    var open by remember { mutableStateOf(false) }
    Box {
        Text(label, color = MaterialTheme.colorScheme.primary, modifier = Modifier.clickable { open = true }.padding(vertical = 8.dp))
        DropdownMenu(expanded = open, onDismissRequest = { open = false }, modifier = Modifier.heightIn(max = 360.dp)) {
            for (o in options) DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Translate), text = { Text(name(o)) }, onClick = { open = false; onPick(o) })
        }
    }
}
