package io.most.shared

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.lerp
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.launch

// The rail's profile switcher, the swipe indicator, and the Profile… row menu (views.md "Profiles").

/** A profile's colour; Global and All use the theme's text colour. */
@Composable
fun profileColor(p: Profile): Color =
    if (p.color.isBlank()) MaterialTheme.colorScheme.onSurface else labelColor(p.color)

@Composable
fun ProfileGlyph(p: Profile, size: Int = 24, tint: Color = profileColor(p), description: String? = p.name) {
    Icon(ProfileIcons.of(p.icon.ifBlank { p.id }), contentDescription = description, tint = tint, modifier = Modifier.size(size.dp))
}

/**
 * The rail's channels in a profile (views.md "Channel rail"): those with a thread in it, and the
 * accounts that belong to it even before they have a conversation with messages (a new Signal link).
 * The selected one always stays, so the top bar never names a channel the rail lacks.
 */
fun profileRailChannels(all: List<RailChannel>, threads: List<Thread>, profileId: String?, selected: RailChannel?,
    accounts: List<Account> = emptyList(), custom: List<Profile>? = null): List<RailChannel> =
    if (profileId == null) all
    else all.filter { c -> c.key == selected?.key || threads.any { c.matches(it) } || ownsChannel(profileId, c, accounts, custom) }

/** Whether an account behind [c] belongs to the profile: a member of it, or for Global, of no custom profile. */
private fun ownsChannel(profileId: String, c: RailChannel, accounts: List<Account>, custom: List<Profile>?): Boolean {
    if (custom == null || c.labelId != null || c.repo != null || c.filter != null || c.kind != null) return false
    val ids = c.accountId?.let { listOf(it) } ?: accounts.filter { it.network == c.network }.map { it.id }
    if (ids.isEmpty()) return false
    val claimed = custom.flatMap { it.accountIds }.toSet()
    return if (profileId == GlobalProfileId) ids.any { it !in claimed }
    else (custom.firstOrNull { p -> p.id == profileId }?.accountIds ?: emptyList()).let { own -> ids.any { it in own } }
}

/** The swipe hook for H's hub layout: none until there is a custom profile. */
fun ProfileState.swipe(): ProfileSwipe? =
    if (custom.isEmpty()) null
    else ProfileSwipe(onSwitch = { cycle(it) }, indicator = { progress -> ProfileSwipeIndicator(this, progress) })

/** The strip the hub uncovers while pulled left: the next profile, filling in its colour. */
@Composable
fun ProfileSwipeIndicator(state: ProfileState, progress: Float) {
    val next = state.peek(1)
    val p = progress.coerceIn(0f, 1f)
    val color = profileColor(next)
    Box(Modifier.fillMaxSize().background(lerp(MaterialTheme.colorScheme.surface, color, 0.18f * p)), contentAlignment = Alignment.Center) {
        Column(horizontalAlignment = Alignment.CenterHorizontally, modifier = Modifier.graphicsLayer {
            val s = 0.6f + 0.4f * p
            scaleX = s; scaleY = s; alpha = p
        }) {
            Box(Modifier.size(40.dp).clip(CircleShape).background(if (p >= 1f) color else MaterialTheme.colorScheme.surfaceVariant),
                contentAlignment = Alignment.Center) {
                ProfileGlyph(next, 22, if (p >= 1f) MaterialTheme.colorScheme.surface else color)
            }
            Text(next.name, style = MaterialTheme.typography.labelSmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
                textAlign = TextAlign.Center, modifier = Modifier.width(88.dp).padding(top = 4.dp))
        }
    }
}

/** The switcher list: Global and the custom profiles, then All and Edit profiles…. */
@Composable
private fun ProfileMenu(state: ProfileState, expanded: Boolean, onSelect: (String) -> Unit, onDismiss: () -> Unit) {
    DropdownMenu(expanded = expanded, onDismissRequest = onDismiss) {
        for (p in state.profiles) ProfileMenuEntry(p, p.id == state.active) { onDismiss(); onSelect(p.id) }
        HorizontalDivider()
        ProfileMenuEntry(state.everything, state.active == EverythingProfileId) { onDismiss(); onSelect(EverythingProfileId) }
        DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Edit), text = { Text("Edit profiles…") }, onClick = { onDismiss(); state.onEditProfiles(null) })
    }
}

@Composable
private fun ProfileMenuEntry(p: Profile, selected: Boolean, onClick: () -> Unit) {
    DropdownMenuItem(
        leadingIcon = { ProfileGlyph(p, 20) },
        text = { Text(p.name, fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal) },
        trailingIcon = { if (p.unreadThreads > 0) UnreadBadge(p.unreadThreads) },
        onClick = onClick,
    )
}

@Composable
private fun UnreadBadge(n: Int) {
    Box(Modifier.clip(CircleShape).background(MaterialTheme.colorScheme.primary).padding(horizontal = 5.dp, vertical = 1.dp)) {
        Text(if (n > 99) "99+" else "$n", color = MaterialTheme.colorScheme.onPrimary, fontSize = 10.sp)
    }
}

/** The rail's bottom slot presents the profiles directly when it widens. */
@Composable
fun ProfileSwitcher(state: ProfileState, onSelect: (String) -> Unit) {
    if (LocalRailLabels.current >= 0.85f) ExpandedProfileSwitcher(state, onSelect)
    else CompactProfileSwitcher(state, onSelect)
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun CompactProfileSwitcher(state: ProfileState, onSelect: (String) -> Unit) {
    var open by remember { mutableStateOf(false) }
    val p = state.activeProfile
    Box {
        Column(
            Modifier.fillMaxWidth().combinedClickable(
                onClick = { open = true },
                onLongClick = { state.onEditProfiles(if (p.id == EverythingProfileId) null else p.id) },
            ).padding(vertical = 6.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Box {
                Box(Modifier.size(40.dp).clip(RoundedCornerShape(12.dp)).background(MaterialTheme.colorScheme.surfaceVariant),
                    contentAlignment = Alignment.Center) { ProfileGlyph(p, 22) }
                val others = state.profiles.filter { it.id != state.active }.sumOf { it.unreadThreads }
                // A dot when another profile has unread chats, so they are not missed.
                if (others > 0) Box(Modifier.align(Alignment.TopEnd).size(9.dp).clip(CircleShape).background(MaterialTheme.colorScheme.primary))
            }
            Text(p.name.take(8), style = MaterialTheme.typography.labelSmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
                textAlign = TextAlign.Center, modifier = Modifier.padding(horizontal = 4.dp, vertical = 2.dp))
        }
        ProfileMenu(state, open, onSelect) { open = false }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun ExpandedProfileSwitcher(state: ProfileState, onSelect: (String) -> Unit) {
    val tileWidth = 64.dp * LocalDensity.current.fontScale.coerceIn(1f, 2f)
    val profiles = listOf(state.everything) + state.profiles.ifEmpty { listOf(state.global) }
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        FlowRow(
            Modifier.fillMaxWidth().heightIn(max = maxHeight * 0.45f)
                .verticalScroll(rememberScrollState()).padding(horizontal = 4.dp, vertical = 2.dp),
            horizontalArrangement = Arrangement.Start,
            verticalArrangement = Arrangement.spacedBy(4.dp),
            maxItemsInEachRow = 4,
        ) {
            for (p in profiles) key(p.id) {
                val active = p.id == state.active
                Column(
                    Modifier.widthIn(min = 48.dp, max = tileWidth).heightIn(min = 48.dp)
                        .clip(RoundedCornerShape(10.dp))
                        .combinedClickable(
                            role = Role.Tab,
                            onClick = { onSelect(p.id) },
                            onLongClickLabel = if (p.id == EverythingProfileId) "Edit profiles" else "Edit profile",
                            onLongClick = { state.onEditProfiles(p.id.takeUnless { it == EverythingProfileId }) },
                        ).semantics { selected = active }
                        .padding(horizontal = 2.dp, vertical = 4.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                ) {
                    Box(Modifier.size(32.dp)
                        .background(if (active) MaterialTheme.colorScheme.secondaryContainer else MaterialTheme.colorScheme.surfaceVariant,
                            RoundedCornerShape(10.dp)), contentAlignment = Alignment.Center) {
                        ProfileGlyph(p, 20, description = null)
                    }
                    Text(p.name, style = MaterialTheme.typography.labelSmall, maxLines = 2, overflow = TextOverflow.Ellipsis,
                        fontWeight = if (active) FontWeight.SemiBold else null, textAlign = TextAlign.Center)
                }
            }
        }
    }
}

/** The Profile… entry of a hub row's long-press menu and its dialog (views.md "Profile on a row"). */
class ProfileActions(private val api: Api, private val state: ProfileState?, private val launch: (suspend () -> Unit) -> Unit) {
    var picking by mutableStateOf<String?>(null)
    var current by mutableStateOf<ThreadProfiles?>(null)
    var error by mutableStateOf<String?>(null)

    @Composable
    fun MenuItem(threadId: String, dismiss: () -> Unit) {
        if (state == null || state.custom.isEmpty()) return
        DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Layers), text = { Text("Profile…") }, onClick = {
            dismiss()
            current = null
            picking = threadId
            launch { current = api.profilesOfThread(threadId) }
        })
    }

    @Composable
    fun Dialogs() {
        val tid = picking ?: return
        val s = state ?: return
        val cur = current
        fun choose(profileId: String) {
            picking = null
            launch { api.assignThread(tid, profileId); s.refresh() }
        }
        AlertDialog(
            onDismissRequest = { picking = null },
            title = { Text("Profile") },
            text = {
                Column {
                    if (cur == null) Text("Loading…") else {
                        ProfileChoice("Automatic", ProfileIcons.Everything, null, cur.assigned.isEmpty(),
                            "Members decide: " + cur.profiles.joinToString { id -> s.profile(id)?.name ?: id }) { choose("") }
                        for (p in s.profiles) {
                            val claim = cur.claims.firstOrNull { it.profileId == p.id }
                            val why = when {
                                claim?.byAccount == true && claim.byPerson -> "account and person"
                                claim?.byAccount == true -> "through an account"
                                claim?.byPerson == true -> "through the person"
                                p.id in cur.excluded -> "excluded"
                                else -> null
                            }
                            ProfileChoice(p.name, ProfileIcons.of(p.icon.ifBlank { p.id }), profileColor(p), cur.assigned == p.id, why) { choose(p.id) }
                        }
                    }
                    error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
                }
            },
            confirmButton = { TextButton(onClick = { picking = null }) { Text("Close") } },
        )
    }
}

@Composable
private fun ProfileChoice(name: String, icon: androidx.compose.ui.graphics.vector.ImageVector, tint: Color?, selected: Boolean,
    note: String?, onClick: () -> Unit) {
    Row(Modifier.fillMaxWidth().clickable(onClick = onClick).padding(vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
        RadioButton(selected = selected, onClick = onClick)
        Icon(icon, contentDescription = null, tint = tint ?: MaterialTheme.colorScheme.onSurface, modifier = Modifier.size(20.dp))
        Column(Modifier.padding(start = 8.dp)) {
            Text(name)
            if (note != null) Text(note, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

@Composable
fun rememberProfileActions(api: Api): ProfileActions {
    val state = LocalProfiles.current
    val scope = rememberCoroutineScope()
    val actions = remember(api, state) {
        lateinit var a: ProfileActions
        a = ProfileActions(api, state) { block ->
            scope.launch {
                try { block() } catch (e: Exception) { e.rethrowCancellation(); a.error = e.message }
            }
        }
        a
    }
    return actions
}
