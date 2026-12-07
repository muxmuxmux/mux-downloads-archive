package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
internal data class CalendarAudienceSelection(
    val personIds: Set<Long> = emptySet(),
    val groupIds: Set<Long> = emptySet(),
    val manualEmails: List<String> = emptyList(),
) {
    val isEmpty get() = personIds.isEmpty() && groupIds.isEmpty() && manualEmails.isEmpty()
}

@Serializable
internal data class CalendarAudienceChoice(
    val selection: CalendarAudienceSelection = CalendarAudienceSelection(),
    val excluded: Map<String, Long> = emptyMap(),
    val manualPeople: Map<String, CalendarManualGuest> = emptyMap(),
    val emailOverrides: Map<String, String> = emptyMap(),
    val chatOverrides: Map<String, CalendarAudienceChatDestination> = emptyMap(),
) {
    fun selecting(next: CalendarAudienceSelection): CalendarAudienceChoice {
        val readded = next.personIds - selection.personIds
        val hasSeats = next.personIds.isNotEmpty() || next.groupIds.isNotEmpty()
        return copy(selection = next, excluded = excluded.filterValues { it !in readded },
            manualPeople = manualPeople.filterKeys { address -> next.manualEmails.any { it.equals(address, ignoreCase = true) } },
            emailOverrides = emailOverrides.takeIf { hasSeats }.orEmpty(),
            chatOverrides = chatOverrides.takeIf { hasSeats }.orEmpty())
    }

    fun excluding(row: CalendarAudienceRow): CalendarAudienceChoice = clearingDestination(row.key).copy(
        selection = selection.copy(personIds = selection.personIds - row.personId,
            manualEmails = selection.manualEmails.filterNot { it.equals(row.address, ignoreCase = true) }),
        excluded = if (row.key.isBlank()) excluded else excluded + (row.key to row.personId),
        manualPeople = manualPeople - row.address.lowercase(),
    )

    fun clearingDestination(key: String): CalendarAudienceChoice =
        copy(emailOverrides = emailOverrides - key, chatOverrides = chatOverrides - key)

    fun usingKnownEmail(row: CalendarAudienceRow, address: String): CalendarAudienceChoice {
        val exact = row.availableEmails.firstOrNull { it.equals(address, ignoreCase = true) } ?: return this
        if (row.key.isBlank()) return this
        val next = clearingDestination(row.key)
        return next.copy(emailOverrides = next.emailOverrides + (row.key to exact))
    }

    fun usingChat(row: CalendarAudienceRow, destination: CalendarAudienceChatDestination): CalendarAudienceChoice {
        if (row.key.isBlank() || row.availableChats.none { it.destination == destination }) return this
        val next = clearingDestination(row.key)
        return next.copy(chatOverrides = next.chatOverrides + (row.key to destination))
    }

    fun usingManualEmail(row: CalendarAudienceRow, address: String): CalendarAudienceChoice {
        val next = excluding(row)
        return next.copy(selection = next.selection.copy(
            manualEmails = (next.selection.manualEmails + address).distinctBy(String::lowercase),
        ), manualPeople = next.manualPeople + (address.lowercase() to CalendarManualGuest(row.name, row.avatar)))
    }

    fun removingEmail(address: String): CalendarAudienceChoice = copy(
        selection = selection.copy(manualEmails = selection.manualEmails.filterNot { it.equals(address, ignoreCase = true) }),
        manualPeople = manualPeople - address.lowercase(),
    )
}

@Serializable
internal data class CalendarManualGuest(val name: String, val avatar: String = "")

@Serializable
internal data class CalendarAudienceChatDestination(val conversationId: Long, val network: String, val accountId: String)

@Serializable
internal data class CalendarAudienceRoute(
    val conversationId: Long,
    val network: String,
    val accountId: String,
    val label: String = "",
    val accountLabel: String = "",
) {
    val destination get() = CalendarAudienceChatDestination(conversationId, network, accountId)
    val usable get() = conversationId > 0 && network.isNotBlank() && accountId.isNotBlank()
}

@Serializable
internal data class CalendarAudienceRow(
    val key: String,
    val personId: Long = 0L,
    val name: String = "",
    val avatar: String = "",
    val address: String = "",
    val route: CalendarAudienceRoute? = null,
    val reason: String = "",
    val text: String = "",
    val emailOptions: List<String> = emptyList(),
    val chatOptions: List<CalendarAudienceRoute> = emptyList(),
    val staleChoice: Boolean = false,
) {
    val email get() = calendarGuestEmail(address).takeUnless { staleChoice }
    val chat get() = route?.takeIf { !staleChoice && email == null && it.usable }
    val unresolved get() = email == null && chat == null
    val availableEmails get() = (emailOptions + listOfNotNull(email)).mapNotNull(::calendarGuestEmail).distinctBy(String::lowercase)
    val availableChats get() = (chatOptions + listOfNotNull(chat)).filter { it.usable }.distinctBy { it.destination }
}

@Serializable
internal data class CalendarAudienceResult(
    val snapshotId: String = "",
    val rows: List<CalendarAudienceRow> = emptyList(),
    val attendeeEmails: List<String> = emptyList(),
    val hiddenCount: Int = 0,
    val incomplete: Boolean = false,
    val text: String = "",
) {
    val hasChat get() = rows.any { it.chat != null }
    val noticeText get() = (listOf(text) + rows.filter { it.chat != null }.map { it.text })
        .filter { it.isNotBlank() }.distinct().singleOrNull()

    fun matchesReview(review: CalendarAudienceResult): Boolean =
        snapshotId == review.snapshotId && matchesDestinations(review) && noticeText == review.noticeText

    fun matchesDestinations(other: CalendarAudienceResult): Boolean =
        attendeeEmails.map(String::lowercase).toSet() == other.attendeeEmails.map(String::lowercase).toSet() &&
            hiddenCount == other.hiddenCount && incomplete == other.incomplete &&
            rows.map { it.key to Triple(it.email?.lowercase(), it.chat?.destination, it.staleChoice) }.toSet() ==
            other.rows.map { it.key to Triple(it.email?.lowercase(), it.chat?.destination, it.staleChoice) }.toSet()

    fun guests(existing: List<CalendarGuest>): List<CalendarGuest> = attendeeEmails.map { email ->
        val label = existing.firstOrNull { it.email.equals(email, ignoreCase = true) }?.name
            ?: rows.firstOrNull { it.email.equals(email, ignoreCase = true) }?.name.orEmpty()
        CalendarGuest(email, label)
    }
}

internal data class CalendarAudienceRequest(
    val profileId: String, val calendar: WorkspaceCalendar, val choice: CalendarAudienceChoice,
    val existing: List<CalendarGuest>, val canInvite: Boolean, val edit: Boolean,
)

internal data class CalendarAudienceTime(val title: String, val start: Long, val end: Long, val allDay: Boolean, val tz: String)
internal data class CalendarAudienceDisplay(
    val request: CalendarAudienceRequest, val time: CalendarAudienceTime?, val result: CalendarAudienceResult?, val error: Boolean = false,
)

internal suspend fun Api.reviewCalendarAudience(
    request: CalendarAudienceRequest, time: CalendarAudienceTime? = null, resolveOnly: Boolean = time == null,
): CalendarAudienceResult = client.request("calendar.audience_review", calendarAudienceParams(request, time, resolveOnly))

internal fun calendarAudienceParams(request: CalendarAudienceRequest, time: CalendarAudienceTime?, resolveOnly: Boolean): JsonObject =
    buildJsonObject {
        put("profile_id", request.profileId)
        put("calendar_account_id", request.calendar.accountId)
        put("calendar_id", request.calendar.id)
        put("person_ids", longs(request.choice.selection.personIds.sorted()))
        put("group_ids", longs(request.choice.selection.groupIds.sorted()))
        val manual = if (request.canInvite) (request.existing.map { it.email } + request.choice.selection.manualEmails)
            .distinctBy(String::lowercase) else emptyList()
        put("manual_emails", JsonArray(manual.map(::JsonPrimitive)))
        put("excluded_keys", JsonArray(request.choice.excluded.keys.map(::JsonPrimitive)))
        if (request.choice.emailOverrides.isNotEmpty()) {
            put("email_overrides", buildJsonObject { request.choice.emailOverrides.forEach { (key, address) -> put(key, address) } })
        }
        if (request.choice.chatOverrides.isNotEmpty()) {
            put("chat_overrides", buildJsonObject {
                request.choice.chatOverrides.forEach { (key, route) ->
                    put(key, buildJsonObject {
                        put("conversation_id", route.conversationId)
                        put("network", route.network)
                        put("account_id", route.accountId)
                    })
                }
            })
        }
        put("can_invite", request.canInvite)
        put("edit", request.edit)
        if (resolveOnly) put("resolve_only", true)
        if (time != null) {
            put("title", time.title)
            put("start", time.start)
            put("end", time.end)
            put("all_day", time.allDay)
            put("tz", time.tz)
        }
    }

internal suspend fun Api.validateCalendarAudience(profileId: String, snapshotId: String): CalendarAudienceResult =
    client.request("calendar.audience_validate", buildJsonObject {
        put("profile_id", profileId)
        put("snapshot_id", snapshotId)
    })

internal suspend fun Api.confirmCalendarAudience(profileId: String, snapshotId: String): Broadcast? =
    client.request("calendar.audience_confirm", buildJsonObject {
        put("profile_id", profileId)
        put("review_id", snapshotId)
    })

internal data class CalendarAudienceDeliveryReceipt(val verified: Boolean, val dispatch: Broadcast? = null)

internal suspend fun finishCalendarAudienceSave(
    profileId: String, review: CalendarAudienceResult, saved: CalendarSaveResult,
    verify: suspend (CalendarSavedNoticeProof) -> Boolean,
    confirm: suspend (String, String) -> Broadcast?,
): CalendarAudienceDeliveryReceipt {
    val proof = saved.noticeProof
    if (proof == null || !review.hasChat || review.snapshotId.isBlank() ||
        proof.eventId != saved.eventId || proof.request.profileId != profileId ||
        proof.request.operationId != review.snapshotId ||
        proof.verifiedAttendees?.map(String::lowercase)?.toSet() != review.attendeeEmails.map(String::lowercase).toSet() ||
        !verify(proof)) return CalendarAudienceDeliveryReceipt(false)
    return CalendarAudienceDeliveryReceipt(true, confirm(profileId, review.snapshotId))
}

internal fun calendarIncompleteAudience(result: CalendarAudienceResult?): String = when (val count = result?.hiddenCount ?: 0) {
    0 -> "Some group membership could not be verified."
    1 -> "1 group member could not be included."
    else -> "$count group members could not be included."
}

@Composable
internal fun CalendarPeoplePicker(
    api: Api, profileId: String, existing: CalendarAudienceSelection, canInvite: Boolean, organizer: String,
    onBack: () -> Unit, onAdd: (CalendarAudienceSelection) -> Unit,
) {
    var query by rememberSaveable { mutableStateOf("") }
    var selection by rememberSaveable(profileId, stateSaver = jsonSaver(CalendarAudienceSelection.serializer())) { mutableStateOf(existing) }
    var retainedPeople by remember(api, profileId) { mutableStateOf<List<ChatPick>>(emptyList()) }
    val term = query.trim()
    var peopleError by remember(api, profileId, term) { mutableStateOf(false) }
    var groupsError by remember(api, profileId) { mutableStateOf(false) }
    val people by key(api, profileId, term) {
        produceState<List<PersonSummary>?>(null) {
            if (term.isNotEmpty()) delay(190)
            value = try {
                api.searchPeopleCandidates(term, profileId, PeopleCandidateMode.Audience, limit = 80)
            } catch (e: Exception) {
                e.rethrowCancellation()
                peopleError = true
                emptyList()
            }
        }
    }
    val groupThreads by key(api, profileId) {
        produceState<List<Thread>?>(null) {
            value = try {
                api.threads(HubFilter(kinds = listOf("group"), profileId = profileId))
                    .filter { it.groupId != 0L || it.conversationKind == "group" }
            } catch (e: Exception) {
                e.rethrowCancellation()
                groupsError = true
                emptyList()
            }
        }
    }
    val typed = if (canInvite) calendarGuestEmail(term)?.takeUnless { it.equals(organizer, ignoreCase = true) } else null
    LaunchedEffect(people, selection.personIds) {
        val current = people.orEmpty().filter { it.id in selection.personIds }.map { it.chatPick() }
        retainedPeople = (current + retainedPeople.filter { it.id in selection.personIds }).distinctBy(ChatPick::id)
    }
    val selectedIds = selection.personIds.map { "p:$it" } + selection.groupIds.map { "c:$it" } +
        selection.manualEmails.map { "email:${it.lowercase()}" }
    fun groupPick(group: Thread): ChatPick? {
        val id = group.groupId.takeIf { it > 0 } ?: group.conversationId
        return if (id <= 0) null else ChatPick(id, group.title.ifBlank { "Unnamed group" }, group = true,
            avatar = group.avatar, networks = group.networks)
    }
    val groups = remember(groupThreads, term) { matchingGroupTitles(groupThreads.orEmpty(), term) }.mapNotNull(::groupPick)
    val emailPicks = selection.manualEmails.map { ChatPick(0, it, email = it) }
    val matches = listOfNotNull(typed?.let { ChatPick(0, it, email = it) }) + people.orEmpty().map { it.chatPick() } + groups
    val retained = retainedPeople + groupThreads.orEmpty().mapNotNull(::groupPick) + emailPicks +
        selection.personIds.map { ChatPick(it, "Selected contact") } +
        selection.groupIds.map { ChatPick(it, "Selected group", group = true) }
    val rows = retainedSearchRows(matches, selectedIds, retained.distinctBy(ChatPick::threadId), ChatPick::threadId)
    PlatformBackHandler(enabled = LocalScreenActive.current, onBack = onBack)
    NewChatFrame(title = "Add people", onBack = onBack, action = "Add", actionEnabled = selection != existing,
        onAction = { onAdd(selection) }) {
        SharedSearchField(query, { query = it }, if (canInvite) "Search people, groups, or email" else "Search people or groups",
            modifier = Modifier.padding(horizontal = 12.dp, vertical = 4.dp))
        if (selectedIds.isNotEmpty()) PickerReason("${selectedIds.size} selected")
        LazyColumn(Modifier.fillMaxSize().padding(bottom = 72.dp)) {
            items(rows, key = ChatPick::threadId) { row ->
                val checked = row.threadId in selectedIds
                ChatPickRow(api, row.title, row.avatar, row.networks, checked, {
                    selection = when {
                        row.email.isNotBlank() -> selection.copy(
                            manualEmails = if (checked) selection.manualEmails.filterNot { it.equals(row.email, ignoreCase = true) }
                                else selection.manualEmails + row.email,
                        )
                        row.group -> selection.copy(groupIds = if (checked) selection.groupIds - row.id else selection.groupIds + row.id)
                        else -> {
                            retainedPeople = if (checked) retainedPeople.filterNot { it.id == row.id } else retainedPeople + row
                            selection.copy(personIds = if (checked) selection.personIds - row.id else selection.personIds + row.id)
                        }
                    }
                }, description = when {
                    row.email.isNotBlank() -> "Email address"
                    row.group -> "Group"
                    else -> null
                })
            }
            if (people == null || groupThreads == null) item { LinearProgressIndicator(Modifier.fillMaxWidth()) }
            if (peopleError || groupsError) item { PickerReason("Some local contacts or groups could not be loaded.", error = true) }
            if (people?.isEmpty() == true && groups.isEmpty() && typed == null && !peopleError && !groupsError) {
                item { PickerReason("No matching people or groups") }
            }
        }
    }
}

internal fun calendarAudienceRouteLabel(accounts: List<Account>, route: CalendarAudienceRoute): String {
    val network = networkLabel(route.network)
    val account = route.accountLabel.ifBlank { accountLabel(accounts, route.accountId).orEmpty() }
    return listOf(network, account, route.label).filter(String::isNotBlank).distinct().joinToString(" · ")
}

@Composable
internal fun CalendarAudienceLine(api: Api, row: CalendarAudienceRow, onRemove: (() -> Unit)?, onDestination: (() -> Unit)?) {
    val accounts = LocalAccounts.current
    val name = row.name.ifBlank { row.email ?: "Guest" }
    val detail = row.email?.let { "Calendar · $it" } ?: row.chat?.let { chosen ->
        calendarAudienceRouteLabel(accounts, row.chatOptions.firstOrNull { it.destination == chosen.destination } ?: chosen)
    } ?: row.reason.ifBlank { if (row.staleChoice) "Choose the destination again." else "No eligible email or chat" }
    Row(Modifier.fillMaxWidth().padding(vertical = 4.dp), verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        Avatar(name, "", row.avatar, api, size = 36)
        Column(Modifier.weight(1f)) {
            Text(name, style = MaterialTheme.typography.bodyMedium)
            Text(detail, style = MaterialTheme.typography.bodySmall,
                color = if (row.unresolved) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
        }
        if (onDestination != null) TextButton(onClick = onDestination,
            modifier = Modifier.semantics { contentDescription = "Change destination for $name" }) { Text("Change") }
        if (onRemove != null) IconButton(onClick = onRemove) {
            Icon(Glyphs.Close, contentDescription = "Remove $name", modifier = Modifier.size(18.dp))
        }
    }
}

@Composable
internal fun CalendarAudienceDestinationPicker(
    row: CalendarAudienceRow,
    organizer: String,
    canInvite: Boolean,
    canSendNotices: Boolean,
    hasOverride: Boolean,
    onKnownEmail: (String) -> Unit,
    onChat: (CalendarAudienceChatDestination) -> Unit,
    onManualEmail: (String) -> Unit,
    onReset: () -> Unit,
    onDismiss: () -> Unit,
) {
    val accounts = LocalAccounts.current
    var enteringEmail by rememberSaveable(row.key) { mutableStateOf(false) }
    var typed by rememberSaveable(row.key) { mutableStateOf("") }
    val email = calendarGuestEmail(typed)?.takeUnless { it.equals(organizer, ignoreCase = true) }
    val emailOptions = row.availableEmails.filterNot { it.equals(organizer, ignoreCase = true) }.takeIf { canInvite }.orEmpty()
    val chatOptions = row.availableChats.takeIf { canSendNotices }.orEmpty()

    AlertDialog(onDismissRequest = onDismiss, title = { Text(row.name.ifBlank { "Guest destination" }) }, text = {
        Column(Modifier.heightIn(max = 360.dp).verticalScroll(rememberScrollState()),
            verticalArrangement = Arrangement.spacedBy(4.dp)) {
            if (row.staleChoice) {
                Text(row.reason.ifBlank { "This destination is no longer available. Choose another." },
                    color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
            }
            if (emailOptions.isNotEmpty()) {
                Text("Calendar invitation", style = MaterialTheme.typography.labelLarge)
                for (address in emailOptions) {
                    CalendarDestinationOption(address, selected = address.equals(row.email, ignoreCase = true)) {
                        onKnownEmail(address)
                    }
                }
            }
            if (chatOptions.isNotEmpty()) {
                Text("Chat notice", style = MaterialTheme.typography.labelLarge)
                for (route in chatOptions) {
                    CalendarDestinationOption(calendarAudienceRouteLabel(accounts, route), selected = row.chat?.destination == route.destination) {
                        onChat(route.destination)
                    }
                }
            }
            if (canInvite) {
                if (enteringEmail) {
                    OutlinedTextField(typed, { typed = it }, Modifier.fillMaxWidth(), label = { Text("Email address") }, singleLine = true)
                } else {
                    TextButton(onClick = { enteringEmail = true }) { Text("Enter another email") }
                }
            }
            if (hasOverride) TextButton(onClick = onReset) { Text("Use default") }
        }
    }, confirmButton = {
        if (enteringEmail && canInvite) TextButton(enabled = email != null, onClick = { email?.let(onManualEmail) }) { Text("Use email") }
    }, dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } })
}

@Composable
private fun CalendarDestinationOption(label: String, selected: Boolean, onClick: () -> Unit) {
    Row(Modifier.fillMaxWidth().selectable(selected, role = Role.RadioButton, onClick = onClick).padding(vertical = 9.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        RadioButton(selected, onClick = null)
        Text(label, style = MaterialTheme.typography.bodyMedium)
    }
}
