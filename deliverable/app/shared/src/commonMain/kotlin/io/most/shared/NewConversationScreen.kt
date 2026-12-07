package io.most.shared

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarDuration
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.SnackbarResult
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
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
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.builtins.MapSerializer
import kotlinx.serialization.builtins.serializer

@Composable
internal fun NewConversationScreen(
    api: Api,
    onBack: () -> Unit,
    onOpenConversation: (Long, String) -> Unit,
    onOpenPerson: (Long) -> Unit,
    onOpenTypedEmail: (Screen.Person) -> Unit,
    onOpenGroup: (Long) -> Unit,
    onOpenProfile: (Long) -> Unit,
    onOpenBlast: (Long) -> Unit,
    initialMode: NewChatMode? = null,
) {
    val profileId = LocalProfiles.current?.scopeId ?: EverythingProfileId
    var picks by rememberSaveable(profileId, stateSaver = jsonSaver(ListSerializer(ChatPick.serializer()))) {
        mutableStateOf(emptyList<ChatPick>())
    }
    var addedPhones by rememberSaveable(profileId, stateSaver = jsonSaver(MapSerializer(String.serializer(), ChatPick.serializer()))) {
        mutableStateOf(emptyMap<String, ChatPick>())
    }
    var manualMode by rememberSaveable { mutableStateOf(initialMode?.name) }
    var setupMode by rememberSaveable(profileId) { mutableStateOf<String?>(null) }
    var query by rememberSaveable { mutableStateOf("") }
    var groupName by rememberSaveable { mutableStateOf("") }
    var blastName by rememberSaveable { mutableStateOf("") }
    var showInfo by remember { mutableStateOf(false) }
    val searchKey = chatPickerQueryKey(query)
    val listState = rememberLazyListState()
    val pickerResults = rememberChatPickerResults(api, searchKey, profileId)
    var pendingTopQuery by rememberSaveable { mutableStateOf<String?>(null) }
    val settledQuery = searchKey.takeIf { pickerResults.settled }
    LaunchedEffect(pendingTopQuery, settledQuery) {
        if (shouldAnchorChatPicker(pendingTopQuery, settledQuery)) {
            listState.requestScrollToItem(0)
            pendingTopQuery = null
        }
    }
    val availableAccounts = LocalAccounts.current.map { Triple(it.id, it.loginId, it.state) }
    val scope = rememberCoroutineScope()
    var progress by remember { mutableStateOf<String?>(null) }
    val busy = progress != null
    var checkAgain by remember { mutableStateOf(0) }
    val audience = picks.map { it.threadId }
    val hasSelection = picks.isNotEmpty()
    val canTryGroup = hasSelection && chatSelectionProblem(NewChatMode.Group, picks) == null
    var groupOptions by remember(api, audience, profileId, availableAccounts, checkAgain) { mutableStateOf<NewGroupOptions?>(null) }
    var groupError by remember(api, audience, profileId, availableAccounts, checkAgain) { mutableStateOf<String?>(null) }
    LaunchedEffect(api, audience, profileId, availableAccounts, checkAgain) {
        if (!canTryGroup) return@LaunchedEffect
        try {
            groupOptions = api.newGroupOptions(picks, profileId)
        } catch (e: Exception) {
            e.rethrowCancellation()
            groupError = "Couldn’t check group networks."
        }
    }
    val groupAvailable = groupOptions?.let { it.availableGroupRoutes().isNotEmpty() || it.availableGroupMatches().isNotEmpty() }
    var blastOptions by remember(api, audience, profileId, availableAccounts, checkAgain) { mutableStateOf<BlastCandidates?>(null) }
    var blastError by remember(api, audience, profileId, availableAccounts, checkAgain) { mutableStateOf<String?>(null) }
    val blastAvailable = blastOptions?.canRouteAudience(picks)
    val manual = manualMode?.let { NewChatMode.valueOf(it) }
    val mode = selectedChatMode(manual, picks, groupAvailable, blastAvailable)
    val enabledModes = NewChatMode.entries.filterTo(mutableSetOf()) { canPickChatMode(it, picks, groupAvailable, blastAvailable) }
    LaunchedEffect(manual, mode) {
        if (manual != null && manual != mode) manualMode = null
    }
    val checkBlast = hasSelection && (mode == NewChatMode.Blast || setupMode == NewChatMode.Blast.name) &&
        chatSelectionProblem(NewChatMode.Blast, picks) == null
    LaunchedEffect(api, audience, profileId, availableAccounts, checkAgain, checkBlast) {
        if (!checkBlast || blastOptions != null) return@LaunchedEffect
        blastError = null
        try {
            blastOptions = api.blastCandidates(picks, profileId)
        } catch (e: Exception) {
            e.rethrowCancellation()
            blastError = "Couldn’t check Blast routes."
        }
    }
    var actionError by remember(audience, mode, profileId) { mutableStateOf<String?>(null) }
    val retry: () -> Unit = { checkAgain++ }
    val backFromSetup = { setupMode = null }

    fun addPhone(pick: ChatPick) {
        if (progress != null || pick.phone.isBlank()) return
        progress = "Adding…"
        actionError = null
        scope.launch {
            try {
                val recipient = api.addPhoneRecipient(pick.phone, profileId).chatPick()
                check(recipient.id > 0) { "Couldn’t add the phone recipient." }
                addedPhones = addedPhones + (pick.phone to recipient)
                picks = selectAddedPhone(picks, pick, recipient)
            } catch (e: Exception) {
                e.rethrowCancellation()
                actionError = e.message ?: "Couldn’t add the phone recipient."
            } finally {
                progress = null
            }
        }
    }

    when (setupMode) {
        NewChatMode.Group.name -> {
            GroupSetup(api, picks, profileId, groupOptions, groupError, retry, groupName, { groupName = it },
                backFromSetup, onOpenConversation, onSwitchToBlast = {
                    manualMode = NewChatMode.Blast.name
                    setupMode = NewChatMode.Blast.name
                })
            return
        }
        NewChatMode.Blast.name -> {
            BlastSetup(api, picks, profileId, blastOptions, blastError, retry, blastName, { blastName = it }, backFromSetup, onOpenBlast)
            return
        }
    }

    val problem = chatSelectionProblem(mode, picks)
    val groupRoute = groupOptions?.quickGroupRoute()
    val blastMembers = blastOptions?.directBlastMembers(picks)
    val routeError = when (mode) {
        NewChatMode.Conversation -> null
        NewChatMode.Group -> groupError
        NewChatMode.Blast -> blastError
    }
    val checking = hasSelection && problem == null && routeError == null && when (mode) {
        NewChatMode.Group -> groupOptions == null
        NewChatMode.Blast -> blastOptions == null
        NewChatMode.Conversation -> false
    }
    val action = progress ?: when {
        mode == NewChatMode.Conversation -> "Open"
        mode == NewChatMode.Group && groupRoute != null -> "Create group"
        mode == NewChatMode.Blast && blastMembers != null -> "Create blast"
        else -> "Next"
    }
    val selectedPick = picks.singleOrNull()
    val profileFallback = selectedPick?.takeIf { actionError != null && !it.literal && !it.group }
    PlatformBackHandler(enabled = busy) {}

    ChatPicker(
        api = api,
        picks = picks,
        addedPhones = addedPhones,
        mode = mode,
        enabledModes = enabledModes,
        query = query,
        results = pickerResults,
        listState = listState,
        problem = problem,
        routeError = routeError,
        actionError = actionError,
        onRetry = retry,
        onViewContact = profileFallback?.let { { onOpenProfile(it.id) } },
        action = action,
        actionEnabled = hasSelection && !busy && problem == null && routeError == null && !checking,
        busy = busy,
        onBack = { if (!busy) onBack() },
        onQuery = { value ->
            val next = chatPickerQueryKey(value)
            if (next != chatPickerQueryKey(query)) {
                pendingTopQuery = next
                listState.requestScrollToItem(0)
            }
            query = value
        },
        onMode = { manualMode = it.name },
        onToggle = { pick ->
            when {
                picks.any { it.threadId == pick.threadId } -> picks = picks.filterNot { it.threadId == pick.threadId }
                pick.phone.isNotBlank() && (mode != NewChatMode.Conversation || picks.isNotEmpty()) -> addPhone(pick)
                else -> picks = picks + pick
            }
        },
        onAddPhone = ::addPhone,
        onAction = action@{
            if (!hasSelection || progress != null || problem != null || routeError != null || checking) return@action
            selectedPick?.typedEmailConversation(mode)?.let {
                onOpenTypedEmail(it)
                return@action
            }
            if ((mode == NewChatMode.Group && groupRoute == null) || (mode == NewChatMode.Blast && blastMembers == null)) {
                setupMode = mode.name
                return@action
            }
            progress = if (mode == NewChatMode.Conversation) "Opening…" else "Creating…"
            actionError = null
            scope.launch {
                try {
                    when (mode) {
                        NewChatMode.Conversation -> {
                            val pick = checkNotNull(selectedPick)
                            val chat = api.openPickedChat(pick, profileId)
                            when {
                                chat.personId != null -> onOpenPerson(chat.personId)
                                chat.groupId != null -> onOpenGroup(chat.groupId)
                                chat.conversationId != null -> onOpenConversation(chat.conversationId, chat.title.ifBlank { pick.title })
                                else -> actionError = "This chat is unavailable in this profile."
                            }
                        }
                        NewChatMode.Group -> {
                            val route = checkNotNull(groupRoute)
                            val name = groupName.trim().ifBlank { suggestedGroupName(picks, groupOptions, route) }
                            val result = api.createSelectedGroup(route, name, picks, profileId)
                            onOpenConversation(result.id, result.title.ifBlank { if (route.groupNameAllowed) name else "Group" })
                        }
                        NewChatMode.Blast -> {
                            val name = blastName.trim().ifBlank { suggestedChatName(picks, mode) }
                            onOpenBlast(api.saveBlast(null, name, checkNotNull(blastMembers), profileId).id)
                        }
                    }
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    actionError = e.message ?: "Couldn’t ${if (mode == NewChatMode.Conversation) "open the chat" else "create the chat"}."
                    if (mode != NewChatMode.Conversation) retry()
                } finally {
                    progress = null
                }
            }
        },
        onInfo = { showInfo = true },
    )
    if (showInfo) {
        AlertDialog(
            onDismissRequest = { showInfo = false },
            title = { Text("Blast or Group?") },
            text = { Text("A Blast sends a separate message to each selected chat across networks. " +
                "A Group is one shared conversation where everyone can see and reply to each other.") },
            confirmButton = { TextButton(onClick = { showInfo = false }) { Text("Done") } },
        )
    }
}

private data class ChatPickerResults(
    val people: List<PersonSummary>?,
    val groups: List<Thread>?,
    val email: EmailAddressOption?,
    val emailPending: Boolean,
    val emailError: Boolean,
    val peopleError: String?,
    val groupsError: String?,
) {
    val settled: Boolean get() = (people != null || peopleError != null) && (groups != null || groupsError != null) && !emailPending
}

@Composable
private fun rememberChatPickerResults(api: Api, query: String, profileId: String): ChatPickerResults {
    var people by remember(api, profileId, query) { mutableStateOf<List<PersonSummary>?>(null) }
    var groups by remember(api, profileId) { mutableStateOf<List<Thread>?>(null) }
    var peopleError by remember(api, profileId, query) { mutableStateOf<String?>(null) }
    var groupsError by remember(api, profileId) { mutableStateOf<String?>(null) }
    val accounts = LocalAccounts.current
    var email by remember(api, query, profileId, accounts) { mutableStateOf<EmailAddressOption?>(null) }
    var emailPending by remember(api, query, profileId, accounts) { mutableStateOf('@' in query) }
    var emailError by remember(api, query, profileId, accounts) { mutableStateOf(false) }
    LaunchedEffect(api) {
        try { api.triggerDirectory("new_conversation") } catch (e: Exception) { e.rethrowCancellation() }
    }
    LaunchedEffect(api, profileId) {
        try {
            groups = api.threads(HubFilter(kinds = listOf("group"), profileId = profileId.takeUnless { it == EverythingProfileId }), limit = 400)
                .filter { it.conversationKind == "group" || it.groupId != 0L }
        } catch (e: Exception) {
            e.rethrowCancellation()
            groupsError = "Couldn’t load existing groups."
        }
    }
    LaunchedEffect(api, profileId, query) {
        if (query.isNotBlank()) delay(220)
        try {
            people = api.searchPeopleCandidates(query, profileId, PeopleCandidateMode.NewConversation, limit = 80)
                .filterNot { it.isSelf }
        } catch (e: Exception) {
            e.rethrowCancellation()
            peopleError = "Couldn’t load people."
        }
    }
    LaunchedEffect(api, query, profileId, accounts) {
        if ('@' !in query) return@LaunchedEffect
        delay(220)
        try {
            email = api.emailAddressDetails(query, profileId)?.let { details ->
                details.compose.copy(contactName = details.contact?.name.orEmpty(), contactAvatar = details.contact?.avatar.orEmpty())
            }
        } catch (e: Exception) {
            e.rethrowCancellation()
            emailError = true
        }
        emailPending = false
    }
    return ChatPickerResults(people, groups, email, emailPending, emailError, peopleError, groupsError)
}

@Composable
private fun ChatPicker(
    api: Api,
    picks: List<ChatPick>,
    addedPhones: Map<String, ChatPick>,
    mode: NewChatMode,
    enabledModes: Set<NewChatMode>,
    query: String,
    results: ChatPickerResults,
    listState: LazyListState,
    problem: String?,
    routeError: String?,
    actionError: String?,
    onRetry: () -> Unit,
    onViewContact: (() -> Unit)?,
    action: String,
    actionEnabled: Boolean,
    busy: Boolean,
    onBack: () -> Unit,
    onQuery: (String) -> Unit,
    onMode: (NewChatMode) -> Unit,
    onToggle: (ChatPick) -> Unit,
    onAddPhone: (ChatPick) -> Unit,
    onAction: () -> Unit,
    onInfo: () -> Unit,
) {
    val accounts = LocalAccounts.current
    val (people, groups, email, emailPending, emailError, peopleError, groupsError) = results
    val matchingGroups = remember(groups, query) { matchingGroupTitles(groups.orEmpty(), query) }
    val emailPick = email?.let { target ->
        val network = accounts.firstOrNull { it.id == target.defaultAccountId }?.network
        ChatPick(0, target.contactName.ifBlank { target.address }, email = target.address,
            avatar = target.contactAvatar, networks = listOfNotNull(network))
    }
    val phonePick = typedChatPhone(query)?.let { addedPhones[it] ?: ChatPick(0, query.trim(), phone = it) }
    val matches = buildList {
        if (emailPick != null) add(emailPick)
        for (person in people.orEmpty()) add(person.chatPick())
        if (phonePick != null) add(phonePick)
        for (group in matchingGroups) {
            val id = group.groupId.takeIf { it > 0 } ?: group.conversationId
            if (id > 0) add(ChatPick(id, group.title.ifBlank { "Unnamed group" }, group = true,
                avatar = group.avatar, networks = group.networks, mergedGroup = group.groupId > 0))
        }
    }
    val selected = picks.mapTo(HashSet()) { it.threadId }
    val rows = visibleChatPicks(picks, matches)
    val snackbar = remember { SnackbarHostState() }
    LaunchedEffect(actionError, routeError, onViewContact != null) {
        val message = actionError ?: routeError ?: return@LaunchedEffect
        val label = when {
            actionError != null && onViewContact != null -> "View contact"
            actionError == null && routeError != null -> "Retry"
            else -> null
        }
        val result = snackbar.showSnackbar(message, actionLabel = label, withDismissAction = label != null,
            duration = if (label != null) SnackbarDuration.Indefinite else SnackbarDuration.Long)
        if (result == SnackbarResult.ActionPerformed) {
            if (actionError != null) onViewContact?.invoke() else onRetry()
        }
    }

    NewChatFrame("New chat", onBack, action = action, actionEnabled = actionEnabled, onAction = onAction, snackbar = snackbar) {
        NewChatModes(mode, if (busy) emptySet() else enabledModes, onMode, onInfo)
        SharedSearchField(
            query, onQuery, "Search people, groups, email, or phone",
            modifier = Modifier.padding(horizontal = 12.dp, vertical = 4.dp),
            enabled = !busy,
        )
        LazyColumn(Modifier.weight(1f).fillMaxWidth(), state = listState, contentPadding = PaddingValues(bottom = 76.dp)) {
            items(rows, key = { it.threadId }) { pick ->
                val checked = pick.threadId in selected
                val unavailableEmail = pick.threadId == emailPick?.threadId && email?.canCompose == false
                val description = when {
                    unavailableEmail -> NoEmailAccount
                    pick.email.isNotBlank() -> pick.email.takeIf { it != pick.title } ?: "New email"
                    pick.phone.isNotBlank() -> if (!checked && (mode != NewChatMode.Conversation || picks.isNotEmpty())) {
                        "Add phone recipient"
                    } else "Phone number"
                    pick.group -> "Group chat"
                    else -> null
                }
                ChatPickRow(api, pick.title, pick.avatar, pick.networks, checked, { onToggle(pick) },
                    description = description, enabled = !busy, phoneRow = pick.phone.isNotBlank(),
                    onAddPhone = if (checked && pick.phone.isNotBlank()) ({ onAddPhone(pick) }) else null)
                HorizontalDivider(thickness = 0.5.dp)
            }
            problem?.let { reason -> item { PickerReason(reason) } }
            if (emailError) item { PickerReason("Couldn’t check email options.", error = true) }
            peopleError?.let { message -> item { PickerReason(message) } }
            groupsError?.let { message -> item { PickerReason(message) } }
            if (matches.isEmpty() && !emailError) {
                item {
                    when {
                        emailPending || people == null && peopleError == null || groups == null && groupsError == null -> PickerReason("Loading…")
                        peopleError == null && groupsError == null -> PickerReason(
                            if (picks.isEmpty()) "No recipients found." else "No other recipients found.",
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun NewChatModes(mode: NewChatMode, enabledModes: Set<NewChatMode>, onMode: (NewChatMode) -> Unit, onInfo: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().selectableGroup().padding(horizontal = 12.dp, vertical = 4.dp)
            .height(IntrinsicSize.Min),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        for (choice in NewChatMode.entries) {
            val selected = choice == mode
            val enabled = choice in enabledModes
            val shape = RoundedCornerShape(14.dp)
            val icon = when (choice) {
                NewChatMode.Group -> Glyphs.Group
                NewChatMode.Blast -> Glyphs.Megaphone
                NewChatMode.Conversation -> Glyphs.Compose
            }
            Surface(
                modifier = Modifier.weight(1f).fillMaxHeight()
                    .alpha(if (enabled || selected) 1f else 0.45f)
                    .selectable(selected, enabled = enabled, role = Role.RadioButton, onClick = { onMode(choice) }),
                shape = shape,
                color = if (selected) MaterialTheme.colorScheme.primaryContainer else MaterialTheme.colorScheme.surface,
                border = if (selected) null else BorderStroke(1.dp, MaterialTheme.colorScheme.outlineVariant),
            ) {
                Column(
                    Modifier.padding(horizontal = 3.dp, vertical = 8.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(3.dp, Alignment.CenterVertically),
                ) {
                    Icon(icon, contentDescription = null, modifier = Modifier.size(18.dp))
                    Text(choice.label, style = MaterialTheme.typography.labelMedium, textAlign = TextAlign.Center)
                }
            }
        }
        IconButton(onClick = onInfo) {
            Icon(MenuGlyphs.Info, contentDescription = "Explain groups and Blasts", modifier = Modifier.size(20.dp))
        }
    }
}

@Composable
internal fun CandidatePersonRow(
    person: PersonSummary, api: Api, onClick: () -> Unit,
    selected: Boolean? = null, enabled: Boolean = true, showIdentities: Boolean = false,
) {
    val description = if (showIdentities) identityRows(person.identities).joinToString(" · ") {
        "${networkLabel(it.network)} ${it.name}"
    }.ifBlank { null } else null
    PersonSearchRow(
        api, person.displayName.ifBlank { "Unknown" }, person.avatar, person.networks, onClick,
        selected = selected, description = description, enabled = enabled,
    )
}

@Composable
internal fun ChatPickRow(
    api: Api, name: String, avatar: String, networks: List<String>, checked: Boolean, onToggle: () -> Unit,
    description: String? = null, enabled: Boolean = true,
    phoneRow: Boolean = false,
    onAddPhone: (() -> Unit)? = null,
) {
    PersonSearchRow(
        api, name, avatar, networks, onToggle,
        selected = checked,
        description = description,
        enabled = enabled,
        modifier = if (phoneRow) Modifier.heightIn(min = 66.dp) else Modifier,
        trailing = if (onAddPhone != null) {
            {
                IconButton(onClick = onAddPhone, enabled = enabled) {
                    Icon(Glyphs.Add, contentDescription = "Add phone recipient", modifier = Modifier.size(20.dp))
                }
            }
        } else if (phoneRow) {
            { Spacer(Modifier.width(48.dp)) }
        } else null,
    )
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun NewChatFrame(
    title: String,
    onBack: () -> Unit,
    action: String? = null,
    actionEnabled: Boolean = false,
    onAction: () -> Unit = {},
    snackbar: SnackbarHostState? = null,
    content: @Composable ColumnScope.() -> Unit,
) {
    Scaffold(
        modifier = Modifier.imePadding(),
        topBar = { TopAppBar(title = { Text(title) }, navigationIcon = { BackIconButton(onBack) }) },
        snackbarHost = { if (snackbar != null) SnackbarHost(snackbar) },
        floatingActionButton = {
            action?.let { label ->
                Button(onClick = onAction, enabled = actionEnabled, elevation = ButtonDefaults.buttonElevation(defaultElevation = 3.dp)) {
                    Text(label)
                }
            }
        },
    ) { padding ->
        Column(Modifier.padding(padding).fillMaxSize(), content = content)
    }
}

@Composable
internal fun PickerReason(text: String, error: Boolean = false) {
    Text(text, style = MaterialTheme.typography.bodySmall,
        color = if (error) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(horizontal = 12.dp, vertical = 6.dp))
}
