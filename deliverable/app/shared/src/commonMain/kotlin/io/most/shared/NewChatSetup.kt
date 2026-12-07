package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.builtins.MapSerializer
import kotlinx.serialization.builtins.serializer

internal const val NoEmailAccount = "No connected email sending account in this profile."

@Composable
internal fun GroupSetup(
    api: Api,
    picks: List<ChatPick>,
    profileId: String,
    options: NewGroupOptions?,
    loadError: String?,
    onRetry: () -> Unit,
    name: String,
    onName: (String) -> Unit,
    onBack: () -> Unit,
    onOpen: (Long, String) -> Unit,
    onSwitchToBlast: () -> Unit,
) {
    var error by remember(picks) { mutableStateOf<String?>(null) }
    var preference by rememberSaveable { mutableStateOf<String?>(null) }
    var progress by remember { mutableStateOf<String?>(null) }
    val busy = progress != null
    val scope = rememberCoroutineScope()

    val candidateKey: (NewGroupCandidate) -> String = { "new:${it.network}:${it.accountId}" }
    val matchKey: (NewGroupMatch) -> String = { "existing:${it.conversationId}:${it.matchKey}" }
    val available = options?.availableGroupRoutes().orEmpty()
    val matches = options?.availableGroupMatches().orEmpty()
    val unavailable = options?.candidates.orEmpty() - available.toSet()
    val existing = matches.find { matchKey(it) == preference }
    val chosen = available.find { candidateKey(it) == preference }
        ?: available.singleOrNull()?.takeIf { matches.isEmpty() && preference == null }
    var activeRecipientChoices by rememberSaveable(
        chosen?.let(candidateKey) ?: preference, stateSaver = jsonSaver(MapSerializer(Long.serializer(), String.serializer())),
    ) { mutableStateOf(emptyMap<Long, String>()) }
    val reviewedRecipients = chosen?.reviewedRecipientChoices(activeRecipientChoices)
    val nameSuggestion = suggestedGroupName(picks, options, chosen)
    val effectiveName = name.trim().ifBlank { nameSuggestion }
    val invalidName = chosen != null && chosen.groupNameAllowed && chosen.groupNameMaxLen > 0 &&
        effectiveName.encodeToByteArray().size > chosen.groupNameMaxLen
    val canCreate = !busy && chosen != null && reviewedRecipients != null && (options?.unresolvedMembers ?: 0) == 0 && !invalidName

    PlatformBackHandler(enabled = true) { if (!busy) onBack() }
    NewChatFrame(
        title = "Select network",
        onBack = { if (!busy) onBack() },
        action = progress ?: if (existing != null || (matches.isNotEmpty() && chosen == null)) "Open" else "Create group",
        actionEnabled = !busy && (existing != null || canCreate),
        onAction = action@{
            if (progress != null) return@action
            val match = existing
            if (match != null) {
                progress = "Opening…"
                error = null
                scope.launch {
                    try {
                        val result = api.openSelectedGroupMatch(match, picks, profileId)
                        check(result.conversationId == match.conversationId) { "This group is no longer available." }
                        onOpen(match.conversationId, result.title.ifBlank { match.title })
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        error = e.message ?: "Couldn’t open the group."
                        onRetry()
                    } finally { progress = null }
                }
                return@action
            }
            val route = chosen
            if (canCreate && route != null && reviewedRecipients != null) {
                progress = "Creating…"
                error = null
                scope.launch {
                    try {
                        val result = api.createSelectedGroup(route, effectiveName, picks, profileId, reviewedRecipients)
                        onOpen(result.id, result.title.ifBlank { if (route.groupNameAllowed) effectiveName else "Group" })
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        error = e.message ?: "Couldn’t create the group."
                    } finally {
                        progress = null
                    }
                }
            }
        },
    ) {
        error?.let { PickerReason(it, error = true) }
        loadError?.let {
            PickerReason(it, error = true)
            TextButton(onClick = onRetry) { Text("Retry") }
        }
        options?.reason?.takeIf { it.isNotBlank() && matches.isEmpty() }?.let { PickerReason(it) }
        if ((options?.unresolvedMembers ?: 0) > 0 && options?.reason.isNullOrBlank() && matches.isEmpty()) {
            PickerReason("${options?.unresolvedMembers} group members couldn’t be resolved. Change the selection before creating the group.")
        }
        LazyColumn(
            Modifier.weight(1f).fillMaxWidth().selectableGroup(),
            contentPadding = PaddingValues(bottom = 76.dp),
        ) {
            if (options == null && loadError == null) {
                item { PickerReason("Checking group networks…") }
            } else {
                if (matches.isNotEmpty()) item(key = "existing-groups") { SectionLabel("Existing groups") }
                items(matches, key = { matchKey(it) }) { match ->
                    ExistingGroupChoice(api, match, selected = existing == match, enabled = !busy) { preference = matchKey(match) }
                }
                if (available.isNotEmpty()) item(key = "new-group-name") {
                    Column {
                        if (matches.isNotEmpty()) SectionLabel("New group")
                        NewChatName("Group name", name, onName, nameSuggestion, enabled = !busy && existing == null && chosen?.groupNameAllowed != false)
                        if (invalidName) PickerReason("This name is too long for the selected network.", error = true)
                    }
                }
                items(available, key = { candidateKey(it) }) { route ->
                    val key = candidateKey(route)
                    Column {
                        NetworkChoice(
                            route.network, groupRouteLabel(route, LocalAccounts.current),
                            enabled = !busy, selected = route == chosen, onClick = { preference = key },
                        )
                        if (route == chosen) {
                            for (member in route.recipientsToReview(activeRecipientChoices)) {
                                GroupRecipientIdentityChoice(member, activeRecipientChoices[member.personId], enabled = !busy) { token ->
                                    preference = key
                                    activeRecipientChoices = activeRecipientChoices + (member.personId to token)
                                }
                            }
                            if (activeRecipientChoices.keys.any { person -> route.recipientOptions.none { it.personId == person } }) {
                                PickerReason("The recipients changed. Go back and check the selection.", error = true)
                            }
                        }
                    }
                }
                if (options != null && available.isEmpty() && matches.isEmpty()) {
                    item(key = "switch-to-blast") {
                        Row(
                            Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 8.dp),
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                            verticalAlignment = Alignment.Top,
                        ) {
                            Icon(MenuGlyphs.Warning, contentDescription = null, modifier = Modifier.size(18.dp),
                                tint = MaterialTheme.colorScheme.onSurfaceVariant)
                            Column {
                                Text("No network can create this group.", style = MaterialTheme.typography.bodySmall)
                                TextButton(onClick = onSwitchToBlast, enabled = !busy) { Text("Create a Blast instead") }
                            }
                        }
                    }
                }
                items(unavailable, key = { "unavailable:${candidateKey(it)}" }) { route ->
                    NetworkChoice(
                        route.network, groupRouteLabel(route, LocalAccounts.current),
                        description = route.reason.ifBlank { "Unavailable for this group" },
                        enabled = false, selected = false, onClick = {},
                    )
                }
            }
        }
    }
}

@Composable
private fun GroupRecipientIdentityChoice(
    member: NewGroupRecipientOptions, selected: String?, enabled: Boolean, onChoose: (String) -> Unit,
) {
    Column(Modifier.fillMaxWidth().padding(start = 48.dp, end = 12.dp, bottom = 6.dp).selectableGroup()) {
        val name = member.name.ifBlank { "Recipient" }
        Text("Recipient for $name", style = MaterialTheme.typography.labelMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(vertical = 4.dp))
        for (option in member.options) {
            val checked = option.recipientKey == selected
            val label = option.label.ifBlank { option.address.ifBlank { "Recipient" } }
            Row(
                Modifier.fillMaxWidth().selectable(checked, enabled = enabled, role = Role.RadioButton,
                    onClick = { onChoose(option.recipientKey) }).padding(vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                RadioButton(checked, onClick = null, enabled = enabled)
                Column(Modifier.weight(1f)) {
                    Text(label, style = MaterialTheme.typography.bodyMedium)
                    if (option.address.isNotBlank() && option.address != label) {
                        Text(option.address, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                }
            }
        }
    }
}

@Composable
private fun ExistingGroupChoice(api: Api, match: NewGroupMatch, selected: Boolean, enabled: Boolean, onClick: () -> Unit) {
    val title = match.title.ifBlank { "Unnamed group" }
    val network = match.displayName.ifBlank { networkLabel(match.network) }
    val account = match.accountLabel.ifBlank { accountLabel(LocalAccounts.current, match.accountId).orEmpty() }
    val source = listOf(network, account).filter { it.isNotBlank() }.distinct().joinToString(" · ")
    val recipients = match.recipients.mapNotNull { recipient ->
        val exact = recipient.address.ifBlank { recipient.label }.takeIf { it.isNotBlank() } ?: return@mapNotNull null
        listOf(recipient.name, exact).filter { it.isNotBlank() }.distinct().joinToString(" · ")
    }.distinct().joinToString("   ·   ")
    Row(
        Modifier.fillMaxWidth().selectable(selected, enabled = enabled, role = Role.RadioButton, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(9.dp),
    ) {
        RadioButton(selected, onClick = null, enabled = enabled)
        GroupPicture(title, match.avatar, emptyList(), api, size = 36, networks = listOf(match.network))
        Column(Modifier.weight(1f)) {
            Text(title, maxLines = 1, overflow = TextOverflow.Ellipsis, fontWeight = FontWeight.Medium)
            Text(source, maxLines = 1, overflow = TextOverflow.Ellipsis,
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            if (recipients.isNotBlank()) Text(recipients, maxLines = 2, overflow = TextOverflow.Ellipsis,
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

@Composable
internal fun BlastSetup(
    api: Api,
    picks: List<ChatPick>,
    profileId: String,
    candidates: BlastCandidates?,
    loadError: String?,
    onRetry: () -> Unit,
    name: String,
    onName: (String) -> Unit,
    onBack: () -> Unit,
    onSaved: (Long) -> Unit,
) {
    var overrideRoutes by rememberSaveable(stateSaver = jsonSaver(MapSerializer(String.serializer(), String.serializer()))) {
        mutableStateOf(emptyMap<String, String>())
    }
    var preferredRoutes by rememberSaveable(stateSaver = jsonSaver(MapSerializer(String.serializer(), String.serializer()))) {
        mutableStateOf(emptyMap<String, String>())
    }
    var preferred by rememberSaveable { mutableStateOf<String?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()

    val recipients = candidates?.recipients.orEmpty()
    val people = recipients.filter { it.kind == "person" }
    val groups = recipients.filterNot { it.kind == "person" }
    val pickedById = picks.associateBy { it.threadId }
    val networks = preferredBlastNetworks(recipients)
    val routes = recipients.associate { it.threadId to blastPickerRoute(it, overrideRoutes, preferredRoutes) }
    val missing = routes.values.count { it == null }
    val changedPicks = candidates != null && !candidates.hasExactAudience(picks)
    val suggestion = suggestedChatName(picks, NewChatMode.Blast)
    val canSave = !busy && !changedPicks && recipients.isNotEmpty() && missing == 0

    PlatformBackHandler(enabled = true) { if (!busy) onBack() }
    NewChatFrame(
        title = "Select network",
        onBack = { if (!busy) onBack() },
        action = if (busy) "Creating…" else "Create blast",
        actionEnabled = canSave,
        onAction = {
            if (canSave) {
                busy = true
                val members = recipients.map { recipient ->
                    val id = recipient.threadId
                    val pinned = recipient.kind != "person" || id in overrideRoutes || id in preferredRoutes
                    if (pinned) checkNotNull(routes[id]).blastMember(id) else BlastMember(id)
                }
                scope.launch {
                    try {
                        onSaved(api.saveBlast(null, name.trim().ifBlank { suggestion }, members, profileId).id)
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        error = e.message ?: "Couldn’t create the Blast."
                    } finally {
                        busy = false
                    }
                }
            }
        },
    ) {
        NewChatName("Blast name", name, onName, suggestion, enabled = !busy)
        error?.let { PickerReason(it, error = true) }
        loadError?.let {
            PickerReason(it, error = true)
            TextButton(onClick = onRetry) { Text("Retry") }
        }
        if (changedPicks) PickerReason("The selection changed. Go back and check the audience.", error = true)
        LazyColumn(Modifier.weight(1f).fillMaxWidth(), contentPadding = PaddingValues(bottom = 76.dp)) {
            item(key = "preferred") {
                SectionLabel("Preferred network")
                when {
                    candidates == null && loadError == null -> PickerReason("Checking routes…")
                    candidates != null && networks.isEmpty() -> PickerReason(
                        if (people.isEmpty() && groups.isNotEmpty()) "Choose each existing group chat below." else "No eligible direct routes.",
                    )
                    networks.isNotEmpty() -> Column(Modifier.selectableGroup()) {
                        NetworkChoice(null, "Automatic", enabled = !busy, selected = preferred == null, onClick = {
                            preferred = null
                            preferredRoutes = emptyMap()
                        })
                        for (network in networks) {
                            NetworkChoice(network, networkLabel(network), enabled = !busy, selected = preferred == network,
                                onClick = {
                                    preferred = network
                                    preferredRoutes = preferredBlastRoutes(recipients, preferredRoutes, network)
                                })
                        }
                    }
                }
                if (missing > 0) PickerReason("${missing} ${if (missing == 1) "route needs" else "routes need"} a choice or an eligible chat.")
            }

            if (recipients.isNotEmpty()) item(key = "recipients") { SectionLabel("Recipients") }
            items(recipients, key = { it.threadId }) { recipient ->
                val id = recipient.threadId
                BlastPickerRecipient(
                    api = api, recipient = recipient, picked = pickedById[id],
                    selected = routes[id], explicit = overrideRoutes[id],
                    preferredRoute = blastPickerRoute(recipient, emptyMap(), preferredRoutes),
                    preferredNetwork = preferred, enabled = !busy,
                    onPick = { route ->
                        overrideRoutes = if (route == null) overrideRoutes - id else overrideRoutes + (id to route)
                    },
                )
            }
        }
    }
}

@Composable
private fun BlastPickerRecipient(
    api: Api,
    recipient: BroadcastPreviewRecipient,
    picked: ChatPick?,
    selected: BroadcastChannel?,
    explicit: String?,
    preferredRoute: BroadcastChannel?,
    preferredNetwork: String?,
    enabled: Boolean,
    onPick: (String?) -> Unit,
) {
    val person = recipient.kind == "person"
    var expanded by remember(recipient.threadId) { mutableStateOf(false) }
    val accounts = LocalAccounts.current
    val name = (if (person) recipient.name.ifBlank { picked?.title.orEmpty() } else picked?.title.orEmpty().ifBlank { recipient.name })
        .ifBlank { "Unavailable recipient" }
    val avatar = if (person) recipient.avatar.ifBlank { picked?.avatar.orEmpty() }
    else picked?.avatar.orEmpty().ifBlank { recipient.avatar }
    val label: (BroadcastChannel) -> String = { blastPickerLabel(accounts, it, name) }
    val hasChoices = recipient.channels.isNotEmpty()
    val canExpand = enabled && (hasChoices || recipient.unavailableChannels.isNotEmpty())
    Box(Modifier.fillMaxWidth()) {
        Row(
            Modifier.fillMaxWidth().clickable(enabled = canExpand,
                onClickLabel = if (hasChoices) "Choose chat route" else "View unavailable routes") { expanded = true }
                .padding(start = 12.dp, end = 16.dp, top = 9.dp, bottom = 9.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Avatar(name, selected?.network.orEmpty(), avatar, api, size = 40)
            Spacer(Modifier.width(12.dp))
            Column(Modifier.weight(1f)) {
                Text(name, fontWeight = FontWeight.Medium)
                Text(
                    selected?.let(label) ?: recipient.reason.ifBlank { if (person) "No eligible chat" else "Choose a group chat" },
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            if (canExpand) Icon(SettingsGlyphs.Chevron, contentDescription = null, modifier = Modifier.size(18.dp).rotate(90f),
                tint = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        DropdownMenu(expanded = expanded && canExpand, onDismissRequest = { expanded = false },
            modifier = Modifier.widthIn(max = 300.dp).heightIn(max = 320.dp)) {
            if (person && preferredRoute != null) {
                val usePreference = when {
                    preferredNetwork == null -> "Use automatic"
                    preferredRoute.network == preferredNetwork -> "Use preferred network"
                    else -> "Use available fallback"
                }
                DropdownMenuItem(
                    text = {
                        Column {
                            Text(usePreference)
                            Text(label(preferredRoute), style = MaterialTheme.typography.bodySmall,
                                color = MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                    },
                    leadingIcon = { NetworkIcon(preferredRoute.network, 18) },
                    trailingIcon = menuCheck(explicit == null),
                    onClick = { expanded = false; onPick(null) },
                )
            }
            for (channel in recipient.channels) {
                DropdownMenuItem(
                    text = { Text(label(channel)) },
                    leadingIcon = { NetworkIcon(channel.network, 18) },
                    trailingIcon = menuCheck(channel == selected && (!person || explicit != null)),
                    onClick = { expanded = false; onPick(channel.pickerKey) },
                )
            }
            for (channel in recipient.unavailableChannels) {
                DropdownMenuItem(
                    text = {
                        Column {
                            Text(networkLabel(channel.network))
                            Text(channel.reason, style = MaterialTheme.typography.bodySmall)
                        }
                    },
                    leadingIcon = { NetworkIcon(channel.network, 18) },
                    enabled = false,
                    onClick = {},
                )
            }
        }
    }
    HorizontalDivider(thickness = 0.5.dp)
}

internal fun blastPickerLabel(accounts: List<Account>, channel: BroadcastChannel, recipientName: String): String {
    val account = accountLabel(accounts, channel.accountId) ?: channel.accountLabel.ifBlank { null }
    val destination = channel.address.ifBlank { channel.title }.takeIf { it.isNotBlank() && it != recipientName }
    return listOfNotNull(networkLabel(channel.network), account, destination).joinToString(" · ")
}

@Composable
private fun NewChatName(label: String, name: String, onName: (String) -> Unit, suggestion: String, enabled: Boolean) {
    SectionLabel(label)
    OutlinedTextField(
        value = name,
        onValueChange = onName,
        enabled = enabled,
        singleLine = true,
        placeholder = { Text(suggestion) },
        modifier = Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp).semantics { contentDescription = label },
    )
}

private fun groupRouteLabel(route: NewGroupCandidate, accounts: List<Account>): String =
    if (route.groupType == "space") {
        "${networkLabel(route.network)} Space" + (accountLabel(accounts, route.accountId)?.let { " · $it" } ?: "")
    } else {
        networkWithAccount(accounts, route.network, route.accountId)
    }

@Composable
private fun NetworkChoice(
    network: String?,
    title: String,
    description: String? = null,
    enabled: Boolean,
    selected: Boolean,
    onClick: () -> Unit,
) {
    Row(
        Modifier.fillMaxWidth().selectable(selected, enabled = enabled, role = Role.RadioButton, onClick = onClick)
            .alpha(if (enabled) 1f else 0.48f).padding(horizontal = 12.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        RadioButton(selected = selected, onClick = null, enabled = enabled)
        Spacer(Modifier.width(8.dp))
        if (network == null) Spacer(Modifier.width(20.dp)) else NetworkIcon(network, 20)
        Column(Modifier.weight(1f).padding(start = 10.dp)) {
            Text(title, fontWeight = FontWeight.Medium)
            description?.takeIf { it.isNotBlank() }?.let {
                Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
    }
}
