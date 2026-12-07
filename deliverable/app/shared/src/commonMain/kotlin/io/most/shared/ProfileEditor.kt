package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.AssistChip
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

// Edit profiles… and a profile's editor (views.md "Profile editor", "Matches and ambiguity",
// "Profile notifications").

/** The Business hours preset: Monday to Friday, 9:00 to 17:00. */
val BusinessHours = listOf(ProfileWindow(listOf(1, 2, 3, 4, 5), "09:00", "17:00"))
private val everyDay = listOf(1, 2, 3, 4, 5, 6, 7)
private val dayNames = listOf("Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun")

/** "HH:MM", or null when it is not a time. */
fun parseClock(v: String): Int? {
    val parts = v.trim().split(":")
    if (parts.size != 2) return null
    val h = parts[0].toIntOrNull() ?: return null
    val m = parts[1].toIntOrNull() ?: return null
    if (h !in 0..24 || m !in 0..59 || h * 60 + m > 24 * 60) return null
    return h * 60 + m
}

fun clockText(minutes: Int): String = "${(minutes / 60).toString().padStart(2, '0')}:${(minutes % 60).toString().padStart(2, '0')}"

/** A short description of a schedule, such as "Mon–Fri 09:00–17:00". */
fun scheduleSummary(ws: List<ProfileWindow>): String = ws.joinToString("; ") { w ->
    val days = w.days.sorted()
    val dayText = when {
        days == everyDay -> "Every day"
        days.size > 1 && days.zipWithNext().all { (a, b) -> b == a + 1 } -> "${dayNames[days.first() - 1]}–${dayNames[days.last() - 1]}"
        else -> days.joinToString(", ") { dayNames[it - 1] }
    }
    "$dayText ${w.start}–${w.end}"
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ProfilesScreen(api: Api, onBack: () -> Unit, onOpen: (String) -> Unit, onQuietHours: () -> Unit = {}) {
    val state = LocalProfiles.current ?: return
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf<String?>(null) }
    var creating by remember { mutableStateOf(false) }
    fun act(block: suspend () -> Unit) {
        scope.launch {
            try { block(); state.load(); error = null } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
        }
    }
    Scaffold(topBar = {
        TopAppBar(title = { Text("Profiles") }, navigationIcon = { BackIconButton(onBack) })
    }) { padding ->
        LazyColumn(Modifier.padding(padding).fillMaxSize()) {
            error?.let { item { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(12.dp)) } }
            item {
                Text("${state.global.name} holds every chat no other profile claims. Add accounts or people to a profile to move their chats there.",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.padding(12.dp))
            }
            item { ProfileListRow(state.global, onClick = { onOpen(GlobalProfileId) }) }
            val custom = state.custom
            items(custom, key = { it.id }) { p ->
                val i = custom.indexOf(p)
                ProfileListRow(p, onClick = { onOpen(p.id) },
                    onUp = if (i > 0) { { act { api.reorderProfiles(custom.map { it.id }.toMutableList().also { it.add(i - 1, it.removeAt(i)) }) } } } else null,
                    onDown = if (i < custom.lastIndex) { { act { api.reorderProfiles(custom.map { it.id }.toMutableList().also { it.add(i + 1, it.removeAt(i)) }) } } } else null)
            }
            item {
                TextButton(onClick = { creating = true }, modifier = Modifier.padding(8.dp)) {
                    Icon(Glyphs.Add, contentDescription = null, modifier = Modifier.size(18.dp)); Spacer(Modifier.width(6.dp)); Text("New profile")
                }
                HorizontalDivider()
            }
            // Quiet hours apply to every profile; their home is Settings → Notifications (views.md "Profile notifications").
            item {
                val q = state.quiet
                SettingsRow("Quiet hours",
                    (if (q.windows.isEmpty()) "Off" else q.windows.first().let { "${it.start}–${it.end}" }) + " · Set in Notifications",
                    onClick = onQuietHours, trailingIcon = SettingsGlyphs.Shortcut)
            }
        }
    }
    if (creating) {
        ProfileLookDialog(null, onDismiss = { creating = false }) { name, icon, color ->
            creating = false
            act { onOpen(api.createProfile(name, icon, color).id) }
        }
    }
}

@Composable
private fun ProfileListRow(p: Profile, onClick: () -> Unit, onUp: (() -> Unit)? = null, onDown: (() -> Unit)? = null) {
    Row(Modifier.fillMaxWidth().clickable(onClick = onClick).padding(horizontal = 12.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically) {
        ProfileGlyph(p)
        Column(Modifier.weight(1f).padding(start = 12.dp)) {
            Text(p.name, fontWeight = FontWeight.SemiBold)
            val bits = buildList {
                if (!p.builtin) add("${p.accountIds.size} accounts · ${p.personIds.size} people")
                add(notificationSummary(p))
            }
            Text(bits.joinToString(" · "), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        if (onUp != null || onDown != null) {
            TextButton(onClick = { onUp?.invoke() }, enabled = onUp != null) { Text("Up") }
            TextButton(onClick = { onDown?.invoke() }, enabled = onDown != null) { Text("Down") }
        }
    }
}


private fun nowMs(): Long = nowMillis()
/** The top bar's chip with the active profile, Global included, while there is a custom profile (views.md "Top bar"). */

fun notificationSummary(p: Profile): String {
    val now = nowMs()
    return when {
        p.notify == "off" -> "Notifications off"
        p.mutedUntil == -1L -> "Muted"
        p.mutedUntil > now -> "Muted for now"
        p.schedule.isNotEmpty() -> scheduleSummary(p.schedule) + ", " + when (p.outside) {
            "silent" -> "silent outside"
            "summary" -> "summarised outside"
            else -> "muted outside"
        }
        p.notify == "silent" -> "Silent"
        else -> "Notifications on"
    }
}

/** Quiet hours for every profile (views.md "Profile notifications"). */
@Composable
internal fun QuietHoursSection(q: QuietHours, onSave: (QuietHours) -> Unit) {
    val on = q.windows.isNotEmpty()
    var start by remember(q) { mutableStateOf(q.windows.firstOrNull()?.start ?: "22:00") }
    var end by remember(q) { mutableStateOf(q.windows.firstOrNull()?.end ?: "07:00") }
    Column(Modifier.padding(12.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                Text("Quiet hours", fontWeight = FontWeight.SemiBold)
                Text("Every day; applies to every profile. Calls still come through.", style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            Switch(checked = on, onCheckedChange = { checked ->
                onSave(if (checked) QuietHours(listOf(ProfileWindow(everyDay, start, end)), q.mode) else QuietHours(emptyList(), q.mode))
            })
        }
        if (on) {
            TimeRange(start, end) { s, e ->
                start = s; end = e
                if (parseClock(s) != null && parseClock(e) != null) onSave(QuietHours(listOf(ProfileWindow(everyDay, s, e)), q.mode))
            }
            ModeChips(q.mode, listOf("silent" to "Silent", "summary" to "Summarised", "mute" to "Muted")) { m ->
                onSave(q.copy(mode = m))
            }
        }
    }
}

@Composable
private fun TimeRange(start: String, end: String, onChange: (String, String) -> Unit) {
    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(vertical = 6.dp)) {
        OutlinedTextField(start, { onChange(it, end) }, singleLine = true, label = { Text("From") },
            isError = parseClock(start) == null, modifier = Modifier.width(110.dp))
        Text("  to  ")
        OutlinedTextField(end, { onChange(start, it) }, singleLine = true, label = { Text("To") },
            isError = parseClock(end) == null, modifier = Modifier.width(110.dp))
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ModeChips(selected: String, options: List<Pair<String, String>>, onPick: (String) -> Unit) {
    FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        for ((v, label) in options) FilterChip(selected = selected == v, onClick = { onPick(v) }, label = { Text(label) })
    }
}

/** Name, icon and colour of a new or existing profile. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ProfileLookDialog(initial: Profile?, onDismiss: () -> Unit, onSave: (name: String, icon: String, color: String) -> Unit) {
    var name by remember { mutableStateOf(initial?.name ?: "") }
    var icon by remember { mutableStateOf(initial?.icon?.ifBlank { null } ?: ProfileIcons.choices.first().first) }
    var color by remember { mutableStateOf(initial?.color?.ifBlank { null } ?: labelPalette[5]) }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(if (initial == null) "New profile" else "Edit profile") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                OutlinedTextField(name, { name = it }, singleLine = true, label = { Text("Name") }, placeholder = { Text("Work") })
                FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    for ((key, vector) in ProfileIcons.choices) {
                        Box(Modifier.size(36.dp).clip(RoundedCornerShape(10.dp))
                            .background(if (key == icon) MaterialTheme.colorScheme.secondaryContainer else MaterialTheme.colorScheme.surfaceVariant)
                            .clickable { icon = key }, contentAlignment = Alignment.Center) {
                            Icon(vector, contentDescription = key, tint = labelColor(color), modifier = Modifier.size(20.dp))
                        }
                    }
                }
                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    for (c in labelPalette) {
                        Box(Modifier.size(28.dp).clip(CircleShape).background(labelColor(c))
                            .then(if (c == color) Modifier.border(3.dp, MaterialTheme.colorScheme.onSurface, CircleShape) else Modifier)
                            .clickable { color = c })
                    }
                }
            }
        },
        confirmButton = { TextButton(onClick = { onSave(name.trim(), icon, color) }, enabled = name.isNotBlank()) { Text("Save") } },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}

/** One profile's editor (views.md "Profile editor"). Global has no members or Delete; it lists its assigned chats. */
@OptIn(ExperimentalMaterial3Api::class, ExperimentalLayoutApi::class)
@Composable
fun ProfileEditScreen(api: Api, profileId: String, onBack: () -> Unit, onOpenThread: (Thread) -> Unit = {}) {
    val state = LocalProfiles.current ?: return
    val accounts = LocalAccounts.current.filter { it.kind != "contacts" }
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf<String?>(null) }
    var matches by remember { mutableStateOf<List<ProfileMatch>?>(null) }
    var people by remember { mutableStateOf<Map<Long, PersonDetail>>(emptyMap()) }
    var editingLook by remember { mutableStateOf(false) }
    var confirmDelete by remember { mutableStateOf(false) }
    var addingPerson by remember { mutableStateOf(false) }
    val p = state.profile(profileId)
    val words = scopeWords(accounts)

    suspend fun reload() {
        state.load()
        matches = api.profileMatches(profileId)
        val ids = state.profile(profileId)?.personIds.orEmpty()
        people = ids.associateWith { id -> people[id] ?: api.person(id) }
    }
    fun act(block: suspend () -> Unit) {
        scope.launch {
            try { block(); reload(); error = null } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
        }
    }
    LaunchedEffect(profileId) {
        try { reload() } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
        // Matches follow members and other profiles (views.md "Matches and ambiguity").
        api.client.events.collect { evt ->
            if (evt.type() == "profiles.changed" || evt.type() == "people.changed") {
                delay(300)
                try { matches = api.profileMatches(profileId) } catch (e: Exception) { e.rethrowCancellation() }
            }
        }
    }
    if (p == null) {
        Scaffold(topBar = { TopAppBar(title = { Text("Profile") }, navigationIcon = { BackIconButton(onBack) }) }) { padding ->
            Text(if (state.loaded) "This profile no longer exists." else "Loading…", modifier = Modifier.padding(padding).padding(16.dp))
        }
        return
    }
    fun save(updated: Profile) = act { api.updateProfile(updated) }

    Scaffold(topBar = {
        TopAppBar(title = {
            Row(verticalAlignment = Alignment.CenterVertically) {
                ProfileGlyph(p); Spacer(Modifier.width(8.dp)); Text(p.name, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }, navigationIcon = { BackIconButton(onBack) }, actions = {
            TextButton(onClick = { editingLook = true }) { Text("Edit") }
        })
    }) { padding ->
        LazyColumn(Modifier.padding(padding).fillMaxSize()) {
            error?.let { item { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(12.dp)) } }
            if (!p.builtin) {
                item { SectionLabel("Accounts") }
                items(accounts, key = { "acct-${it.id}" }) { a ->
                    val member = a.id in p.accountIds
                    val notes = scopeNotes(ProfileScope(a.id), p, state.custom, words)
                    Row(Modifier.fillMaxWidth().clickable { act { api.setProfileAccount(p.id, a.id, !member) } }
                        .padding(horizontal = 12.dp, vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                        NetworkIcon(a.network, 22)
                        Column(Modifier.weight(1f).padding(start = 12.dp)) {
                            Text("${networkLabel(a.network)} · ${shortAccountName(a)}", maxLines = 1, overflow = TextOverflow.Ellipsis)
                            ScopeNoteLines(notes)
                        }
                        Switch(checked = member, onCheckedChange = { act { api.setProfileAccount(p.id, a.id, it) } })
                    }
                }
                item { SectionLabel("People") }
                items(p.personIds, key = { "person-$it" }) { id ->
                    val person = people[id]
                    Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                        Avatar(person?.displayName ?: "…", "", person?.avatar ?: "", api, size = 32)
                        Text(person?.displayName ?: "…", modifier = Modifier.weight(1f).padding(start = 12.dp))
                        TextButton(onClick = { act { api.setProfilePerson(p.id, id, false) } }) { Text("Remove") }
                    }
                }
                item { TextButton(onClick = { addingPerson = true }, modifier = Modifier.padding(horizontal = 4.dp)) { Text("Add person…") } }
                repoMemberItems(api, p, accounts, ::act, state.custom, words)
            }
            item { SectionLabel(if (p.builtin) "Chats assigned to ${p.name}" else "Matches") }
            val list = matches
            when {
                list == null -> item { Text("Loading…", modifier = Modifier.padding(12.dp)) }
                list.isEmpty() -> item {
                    Text(if (p.builtin) "No chat is assigned to ${p.name}. Use Profile… on a chat to keep it here."
                    else "Nothing yet. Add an account or a person.", style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(12.dp))
                }
                else -> {
                    val ambiguous = list.count { it.ambiguous }
                    if (ambiguous > 0) item {
                        Text("$ambiguous ${if (ambiguous == 1) "chat is" else "chats are"} also in another profile that holds the same scope or the person. Choose where each belongs.",
                            color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall,
                            modifier = Modifier.padding(horizontal = 12.dp, vertical = 4.dp))
                    }
                    items(list, key = { "match-${it.threadId}" }) { m ->
                        MatchRow(m, p, state, accounts, words, onOpen = {
                            onOpenThread(Thread(id = m.threadId, kind = m.kind, personId = m.personId,
                                conversationId = m.threadId.removePrefix("c:").toLongOrNull() ?: 0L, title = m.title))
                        }, act = ::act, api = api)
                        HorizontalDivider(thickness = 0.5.dp)
                    }
                }
            }
            item { SectionLabel("Notifications") }
            item { NotificationSettings(p, ::save) }
            if (!p.builtin) item {
                HorizontalDivider(Modifier.padding(top = 12.dp))
                TextButton(onClick = { confirmDelete = true }, modifier = Modifier.padding(8.dp)) {
                    Text("Delete profile", color = MaterialTheme.colorScheme.error)
                }
            }
        }
    }
    if (editingLook) {
        ProfileLookDialog(p, onDismiss = { editingLook = false }) { name, icon, color ->
            editingLook = false
            save(p.copy(name = name, icon = icon, color = color))
        }
    }
    if (confirmDelete) {
        AlertDialog(onDismissRequest = { confirmDelete = false },
            title = { Text("Delete “${p.name}”?") },
            text = { Text("Its chats go back to other profiles or ${state.global.name}. No chat, person or account is deleted.") },
            confirmButton = { TextButton(onClick = {
                confirmDelete = false
                scope.launch {
                    try { api.deleteProfile(p.id); state.load(); onBack() } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
                }
            }) { Text("Delete") } },
            dismissButton = { TextButton(onClick = { confirmDelete = false }) { Text("Cancel") } })
    }
    if (addingPerson) {
        AddPersonDialog(api, exclude = p.personIds.toSet(), onDismiss = { addingPerson = false }) { id ->
            addingPerson = false
            act { api.setProfilePerson(p.id, id, true) }
        }
    }
}

/** One thread of a profile's matches, with why it is there and the one-tap resolutions. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun MatchRow(m: ProfileMatch, p: Profile, state: ProfileState, accounts: List<Account>, words: ScopeWords, onOpen: () -> Unit,
    act: (suspend () -> Unit) -> Unit, api: Api) {
    fun accountName(id: String) = accounts.firstOrNull { it.id == id }?.let { "${networkLabel(it.network)} · ${shortAccountName(it)}" } ?: id
    val bg = if (m.ambiguous) MaterialTheme.colorScheme.errorContainer.copy(alpha = 0.35f) else MaterialTheme.colorScheme.surface
    var menu by remember { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth().background(bg).clickable(onClick = onOpen).padding(horizontal = 12.dp, vertical = 8.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Avatar(m.title.ifBlank { "?" }, m.networks.firstOrNull() ?: "", m.avatar, api, size = 36)
            Column(Modifier.weight(1f).padding(start = 12.dp)) {
                Text(m.title.ifBlank { "Untitled" }, fontWeight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
                val why = when {
                    m.excluded -> "Excluded"
                    m.reason != "assigned" && m.outranks.isNotEmpty() -> outranksText(m, state.profiles, words) ?: ""
                    m.reason == "assigned" -> "Assigned here"
                    m.reason == "person" -> "Through the person"
                    m.reason == "repository" -> "Through " + m.repos.joinToString()
                    m.reason == "both" -> "Through " + buildList {
                        if (m.personId != null) add("the person")
                        addAll(m.repos)
                        addAll(m.accountIds.map { accountName(it) })
                    }.joinToString(" and ")
                    else -> "Through " + m.accountIds.joinToString { accountName(it) }
                }
                Text(why, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                for (o in m.others) {
                    val other = state.profile(o.profileId)?.name ?: o.profileId
                    if (m.ambiguous) {
                        // Say why it conflicts (views.md "Matches and ambiguity").
                        Text(conflictText(p.name, m, other, o, words), style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.error)
                        continue
                    }
                    val how = buildList {
                        if (o.byPerson) add("the person")
                        if (o.byAccount) add(o.accountIds.joinToString { accountName(it) })
                        if (o.byRepo) add(o.repos.joinToString())
                    }.joinToString(" and ")
                    Text("Also in $other through $how", style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
            if (!m.ambiguous) Box {
                IconButton(onClick = { menu = true }) { Icon(Glyphs.More, contentDescription = "More", modifier = Modifier.size(20.dp)) }
                DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                    when {
                        m.assigned -> DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Undo), text = { Text("Undo assignment") }, onClick = { menu = false; act { api.assignThread(m.threadId, "") } })
                        m.excluded -> DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Add), text = { Text("Include again") }, onClick = { menu = false; act { api.excludeThread(m.threadId, p.id, false) } })
                        else -> {
                            if (!p.builtin) DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Check), text = { Text("Keep in ${p.name}") }, onClick = { menu = false; act { api.assignThread(m.threadId, p.id) } })
                            DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Folder), text = { Text("Move to ${state.global.name}") }, onClick = { menu = false; act { api.assignThread(m.threadId, GlobalProfileId) } })
                            if (!p.builtin) DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Block), colors = destructiveMenuColors(), text = { Text("Exclude") }, onClick = { menu = false; act { api.excludeThread(m.threadId, p.id, true) } })
                        }
                    }
                }
            }
        }
        if (m.ambiguous) {
            // One-tap resolutions (views.md "Matches and ambiguity").
            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.padding(start = 48.dp, top = 4.dp)) {
                AssistChip(onClick = { act { api.assignThread(m.threadId, p.id) } }, label = { Text("Keep in ${p.name}") })
                for (o in m.others) {
                    val other = state.profile(o.profileId) ?: continue
                    AssistChip(onClick = { act { api.assignThread(m.threadId, other.id) } }, label = { Text("Move to ${other.name}") })
                }
                AssistChip(onClick = { act { api.assignThread(m.threadId, GlobalProfileId) } }, label = { Text("Move to ${state.global.name}") })
                AssistChip(onClick = { act { api.excludeThread(m.threadId, p.id, true) } }, label = { Text("Exclude") })
            }
        }
    }
}

/** A profile's notification settings (views.md "Profile notifications"). */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun NotificationSettings(p: Profile, onSave: (Profile) -> Unit) {
    Column(Modifier.padding(horizontal = 12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        ModeChips(p.notify, listOf("on" to "On", "silent" to "Silent", "off" to "Off")) { onSave(p.copy(notify = it)) }
        val now = nowMs()
        val muted = p.mutedUntil == -1L || p.mutedUntil > now
        Text(if (muted) (if (p.mutedUntil == -1L) "Muted until turned back on" else "Muted for now") else "Mute for…",
            style = MaterialTheme.typography.labelLarge)
        FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            if (muted) AssistChip(onClick = { onSave(p.copy(mutedUntil = 0)) }, label = { Text("Unmute") })
            else {
                AssistChip(onClick = { onSave(p.copy(mutedUntil = now + 3_600_000)) }, label = { Text("1 hour") })
                AssistChip(onClick = { onSave(p.copy(mutedUntil = tomorrowAt(8))) }, label = { Text("Until 8:00 tomorrow") })
                AssistChip(onClick = { onSave(p.copy(mutedUntil = -1)) }, label = { Text("Until I turn it back on") })
            }
        }
        val hasSchedule = p.schedule.isNotEmpty()
        Row(verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                Text("Schedule", style = MaterialTheme.typography.labelLarge)
                Text(if (hasSchedule) scheduleSummary(p.schedule) else "Notifies at any time", style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            Switch(checked = hasSchedule, onCheckedChange = { onSave(p.copy(schedule = if (it) BusinessHours else emptyList())) })
        }
        if (hasSchedule) {
            val w = p.schedule.first()
            FlowRow(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                for (d in 1..7) FilterChip(selected = d in w.days, label = { Text(dayNames[d - 1]) }, onClick = {
                    val days = if (d in w.days) w.days - d else (w.days + d).sorted()
                    if (days.isNotEmpty()) onSave(p.copy(schedule = listOf(w.copy(days = days)) + p.schedule.drop(1)))
                })
            }
            var start by remember(w) { mutableStateOf(w.start) }
            var end by remember(w) { mutableStateOf(w.end) }
            TimeRange(start, end) { s, e ->
                start = s; end = e
                if (parseClock(s) != null && parseClock(e) != null) onSave(p.copy(schedule = listOf(w.copy(start = s, end = e)) + p.schedule.drop(1)))
            }
            Text("Outside the schedule", style = MaterialTheme.typography.labelLarge)
            ModeChips(p.outside, listOf("mute" to "Muted", "silent" to "Silent", "summary" to "Summarised")) { onSave(p.copy(outside = it)) }
        }
        Spacer(Modifier.size(12.dp))
    }
}

/** 8:00 tomorrow in the device's zone, in ms. */

private fun tomorrowAt(hour: Int): Long = localTimeOf(nowMillis(), 1, hour, 0)

/** Adds a person member: a contact search. */
@Composable
private fun AddPersonDialog(api: Api, exclude: Set<Long>, onDismiss: () -> Unit, onPick: (Long) -> Unit) {
    var query by remember { mutableStateOf("") }
    var results by remember { mutableStateOf<List<PersonSummary>>(emptyList()) }
    LaunchedEffect(query) {
        delay(200)
        results = try { api.searchPeopleCandidates(query, null, PeopleCandidateMode.Contacts, limit = 20).filter { !it.isSelf && it.id !in exclude } }
        catch (e: Exception) { e.rethrowCancellation(); emptyList() }
    }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Add person") },
        text = {
            Column {
                SharedSearchField(query, { query = it }, "Search contacts")
                LazyColumn(Modifier.padding(top = 8.dp).fillMaxWidth().size(width = 320.dp, height = 320.dp)) {
                    items(results, key = { it.id }) { ps ->
                        CandidatePersonRow(ps, api, onClick = { onPick(ps.id) }, showIdentities = true)
                    }
                }
            }
        },
        confirmButton = { TextButton(onClick = onDismiss) { Text("Close") } },
    )
}

/** Names accounts in scope notes: the network alone while it has one account, else with the account. */
fun scopeWords(accounts: List<Account>): ScopeWords = ScopeWords { id ->
    val a = accounts.firstOrNull { it.id == id }
    when {
        a == null -> id
        accounts.count { it.network == a.network } > 1 -> "${networkLabel(a.network)} · ${shortAccountName(a)}"
        else -> networkLabel(a.network)
    }
}

/** The scope notes under an account, organization or repository row (views.md "Profile editor"). */
@Composable
fun ScopeNoteLines(notes: List<ScopeNote>) {
    for (n in notes) Text(n.text, style = MaterialTheme.typography.bodySmall,
        color = if (n.conflict) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
}
