package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DatePicker
import androidx.compose.material3.DatePickerDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TimeInput
import androidx.compose.material3.rememberDatePickerState
import androidx.compose.material3.rememberTimePickerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.builtins.serializer

@Composable
internal fun CalendarChooser(
    settings: CalendarWorkspace,
    onChange: suspend (String, Boolean?) -> CalendarWorkspace,
    onSubscriptionChange: suspend (CalendarSubscriptionAction) -> CalendarWorkspace,
    requestPhoneAccess: Boolean,
    onDismiss: () -> Unit,
) {
    val scope = rememberCoroutineScope()
    var busy by remember { mutableStateOf(false) }
    var message by remember { mutableStateOf("") }
    var addFromLink by remember { mutableStateOf(false) }
    var editSubscription by remember { mutableStateOf<String?>(null) }
    var removeSubscription by remember { mutableStateOf<String?>(null) }
    var subscriptionError by remember { mutableStateOf<String?>(null) }
    fun apply(id: String, shown: Boolean?) {
        if (busy) return
        busy = true
        message = ""
        scope.launch {
            try {
                onChange(id, shown)
            } catch (e: Exception) {
                e.rethrowCancellation()
                message = "Calendar setting could not be saved"
            } finally {
                busy = false
            }
        }
    }
    fun updateSubscription(action: CalendarSubscriptionAction, failure: String, inDialog: Boolean, done: () -> Unit = {}) {
        if (busy) return
        busy = true
        message = ""
        subscriptionError = null
        scope.launch {
            try {
                onSubscriptionChange(action)
                done()
            } catch (e: Exception) {
                e.rethrowCancellation()
                if (inDialog) subscriptionError = failure else message = failure
            } finally {
                busy = false
            }
        }
    }
    AlertDialog(onDismissRequest = { if (!busy) onDismiss() }, title = { Text("Calendars") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                if (message.isNotBlank()) CalendarFormError(message)
                CalendarAddSubscriptionButton(enabled = !busy, onFromLink = { subscriptionError = null; addFromLink = true })
                if (requestPhoneAccess) PhoneCalendarCard(Modifier.padding(bottom = 6.dp))
                for ((account, calendars) in calendarAccountGroups(settings.calendars.filterNot { it.subscription })) {
                    CalendarAccountHeading(account, Modifier.padding(top = 12.dp, bottom = 2.dp))
                    for (calendar in calendars) {
                        Row(Modifier.fillMaxWidth().padding(vertical = 3.dp), verticalAlignment = Alignment.CenterVertically) {
                            CalendarColorDot(calendar)
                            Column(Modifier.weight(1f).padding(horizontal = 8.dp)) {
                                Text(calendar.label, style = MaterialTheme.typography.bodyMedium)
                                if (settings.defaultId == calendar.id) Text("Default for new events",
                                    style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.primary)
                                else if (!calendar.writable) Text("Read-only", style = MaterialTheme.typography.labelSmall)
                            }
                            Switch(checked = calendar.shown, enabled = !busy,
                                onCheckedChange = { apply(calendar.id, it) })
                        }
                    }
                }
                val subscriptions = settings.calendars.filter { it.subscription }
                if (subscriptions.isNotEmpty()) CalendarAccountHeading("Subscriptions", Modifier.padding(top = 12.dp, bottom = 2.dp))
                for (calendar in subscriptions) {
                    Row(Modifier.fillMaxWidth().padding(vertical = 3.dp), verticalAlignment = Alignment.CenterVertically) {
                        CalendarColorDot(calendar)
                        Column(Modifier.weight(1f).padding(horizontal = 8.dp)) {
                            Text(calendar.label, style = MaterialTheme.typography.bodyMedium)
                            CalendarSubscriptionStatus(calendar)
                        }
                        Switch(checked = calendar.shown, enabled = !busy, onCheckedChange = { apply(calendar.id, it) },
                            modifier = Modifier.semantics { contentDescription = "Show ${calendar.label}" })
                        CalendarSubscriptionMenu(calendar, enabled = !busy, onRefresh = {
                            updateSubscription(CalendarSubscriptionAction.Refresh(calendar.id), "Could not refresh this calendar.", inDialog = false)
                        }, onEdit = {
                            subscriptionError = null
                            editSubscription = calendar.id
                        }, onRemove = {
                            subscriptionError = null
                            removeSubscription = calendar.id
                        })
                    }
                }
                if (settings.writable.isNotEmpty()) {
                    HorizontalDivider(Modifier.padding(top = 8.dp))
                    CalendarOption("Default for new events", settings.defaultId, settings.writable.map { it.id to it.label },
                        enabled = !busy, onChange = { apply(it, null) })
                }
            }
        }, confirmButton = { TextButton(enabled = !busy, onClick = onDismiss) { Text("Done") } },
    )
    if (addFromLink) CalendarSubscriptionLinkDialog(busy, subscriptionError, onAdd = { address ->
        updateSubscription(CalendarSubscriptionAction.Add(address), "Could not add this calendar. Check the link and try again.",
            inDialog = true) { addFromLink = false }
    }, onDismiss = { addFromLink = false })
    settings.calendars.firstOrNull { it.subscription && it.id == editSubscription }?.let { calendar ->
        CalendarSubscriptionEditDialog(calendar, busy, subscriptionError, onSave = { name, color ->
            updateSubscription(CalendarSubscriptionAction.Edit(calendar.id, name, color), "Could not save the calendar name and colour.",
                inDialog = true) { editSubscription = null }
        }, onDismiss = { editSubscription = null })
    }
    settings.calendars.firstOrNull { it.subscription && it.id == removeSubscription }?.let { calendar ->
        CalendarSubscriptionRemoveDialog(calendar, busy, subscriptionError, onRemove = {
            updateSubscription(CalendarSubscriptionAction.Remove(calendar.id), "Could not remove this calendar.",
                inDialog = true) { removeSubscription = null }
        }, onDismiss = { removeSubscription = null })
    }
}

@Composable
private fun CalendarColorDot(calendar: WorkspaceCalendar?) {
    Box(Modifier.size(9.dp).clip(CircleShape).background(calendarColor(calendar)))
}

@Composable
private fun CalendarAccountHeading(account: String, modifier: Modifier) {
    Text(account, modifier = modifier, style = MaterialTheme.typography.titleSmall, maxLines = 2,
        overflow = TextOverflow.Ellipsis)
}

@Composable
internal fun CalendarEditor(
    api: Api, profileId: String?, settings: CalendarWorkspace, date: Long, today: Long, zone: String,
    edit: CalendarEditOption? = null, onDismiss: () -> Unit, calendarError: String? = null,
    gridDraft: CalendarGridDraft? = null,
) {
    val writable = settings.writable
    val scope = rememberCoroutineScope()
    val profiles = LocalProfiles.current
    val initialCalendarId = rememberSaveable { edit?.calendar?.id ?: settings.defaultId }
    var calendarId by rememberSaveable { mutableStateOf(initialCalendarId) }
    val calendar = writable.firstOrNull {
        it.id == calendarId && (edit == null || it.accountId == edit.calendar.accountId)
    }
    var guests by rememberSaveable(stateSaver = jsonSaver(ListSerializer(CalendarGuest.serializer()))) {
        mutableStateOf(edit?.guests.orEmpty())
    }
    var choice by rememberSaveable(stateSaver = jsonSaver(CalendarAudienceChoice.serializer())) {
        mutableStateOf(CalendarAudienceChoice())
    }
    var selectingPeople by rememberSaveable { mutableStateOf(false) }
    var choosingDestination by rememberSaveable { mutableStateOf<String?>(null) }
    val guestAccess by produceState<CalendarGuestAccess?>(edit?.guestAccess, calendar, edit) {
        value = edit?.guestAccess
        if (calendar != null && edit == null) value = try {
            CalendarHook.guestAccess?.invoke(calendar) ?: CalendarGuestAccess(false)
        } catch (e: Exception) {
            e.rethrowCancellation()
            CalendarGuestAccess(false)
        }
    }
    val canInvite = calendar != null && guestAccess?.canInvite == true
    val canSendNotices = edit == null && calendar != null && guestAccess?.directNotices == true && profileId != null
    val organizer = guestAccess?.owner.orEmpty().lowercase()
    val request = if (calendar == null || profileId == null || choice.selection.isEmpty) null
    else CalendarAudienceRequest(profileId, calendar, choice, guests, canInvite, edit != null)
    var summary by rememberSaveable { mutableStateOf(edit?.title.orEmpty()) }
    var location by rememberSaveable { mutableStateOf(edit?.location.orEmpty()) }
    var description by rememberSaveable { mutableStateOf(edit?.description.orEmpty()) }
    var allDay by rememberSaveable { mutableStateOf(edit?.allDay ?: false) }
    val defaultStart = rememberSaveable { if (date == today) minOf(22, zoneParts(nowMillis(), zone).hour + 1) * 60 else 9 * 60 }
    val startParts = edit?.let { zoneParts(it.start, it.startZone) }
    val endParts = edit?.let { zoneParts(it.end, it.endZone) }
    val seed = gridDraft?.takeIf { edit == null && it.times(zone) != null }
    val initialDayStart = startParts?.epochDay ?: seed?.day ?: date
    val initialDayEnd = when {
        endParts == null -> seed?.endDay ?: date
        edit?.allDay == true -> endParts.epochDay - 1
        else -> endParts.epochDay
    }
    val initialStart = if (edit?.allDay == false && startParts != null) startParts.hour * 60 + startParts.minute else seed?.startMinute ?: defaultStart
    val initialEnd = if (edit?.allDay == false && endParts != null) endParts.hour * 60 + endParts.minute else seed?.endClockMinute ?: defaultStart + 60
    val startZone = if (allDay) "UTC" else edit?.takeUnless { it.allDay }?.startZone ?: zone
    val endZone = if (allDay) "UTC" else edit?.takeUnless { it.allDay }?.endZone ?: zone
    var dayStart by rememberSaveable { mutableLongStateOf(initialDayStart) }
    var dayEnd by rememberSaveable { mutableLongStateOf(initialDayEnd) }
    var timeStart by rememberSaveable { mutableIntStateOf(initialStart) }
    var timeEnd by rememberSaveable { mutableIntStateOf(initialEnd) }
    var alerts by rememberSaveable(stateSaver = jsonSaver(ListSerializer(Int.serializer()))) {
        mutableStateOf(edit?.alerts.orEmpty())
    }
    var input by remember { mutableStateOf<CalendarInput?>(null) }
    var saving by remember { mutableStateOf(false) }
    var message by remember { mutableStateOf("") }
    var saveOutcomeUnknown by rememberSaveable { mutableStateOf(false) }
    var eventSaved by rememberSaveable { mutableStateOf(false) }
    var dispatchId by rememberSaveable { mutableStateOf(0L) }
    var dispatch by remember { mutableStateOf<Broadcast?>(null) }
    var noticeProof by remember { mutableStateOf<CalendarSavedNoticeProof?>(null) }
    var confirmDiscard by rememberSaveable { mutableStateOf(false) }
    var retryAudience by remember { mutableIntStateOf(0) }
    var reviewedInline by remember { mutableStateOf<Pair<CalendarAudienceTime?, CalendarAudienceDisplay>?>(null) }
    val startChanged = edit == null || allDay != edit.allDay || dayStart != initialDayStart || (!allDay && timeStart != initialStart)
    val endChanged = edit == null || allDay != edit.allDay || dayEnd != initialDayEnd || (!allDay && timeEnd != initialEnd)
    val titleValid = summary.isNotBlank() || (edit != null && summary == edit.title)
    val start = if (!startChanged) edit!!.start else calendarDraftTime(dayStart, if (allDay) 0 else timeStart, startZone, allDay)
    val finish = if (!endChanged) edit!!.end else calendarDraftTime(if (allDay) dayEnd + 1 else dayEnd,
        if (allDay) 0 else timeEnd, endZone, allDay)
    val audienceTime = if (start == null || finish == null || finish <= start || summary.isBlank()) null
    else if (allDay) CalendarAudienceTime(summary.trim(), zoneMillis(dayStart, 0, 0, zone),
        zoneMillis(dayEnd + 1, 0, 0, zone), true, zone)
    else CalendarAudienceTime(summary.trim(), start, finish, false, startZone)
    val lookupTime = audienceTime.takeIf { canSendNotices }
    val resolved by produceState<CalendarAudienceDisplay?>(null, api, request, lookupTime, retryAudience) {
        if (request == null) {
            value = null
            return@produceState
        }
        try {
            delay(180)
            value = CalendarAudienceDisplay(request, lookupTime, api.reviewCalendarAudience(request, lookupTime, resolveOnly = true))
        } catch (e: Exception) {
            e.rethrowCancellation()
            value = CalendarAudienceDisplay(request, lookupTime, null, error = true)
        }
    }
    val explicitReview = reviewedInline?.takeIf { (time, shown) -> time == audienceTime && shown.request == request }?.second
    val display = explicitReview ?: resolved?.takeIf { it.request == request && it.time == lookupTime }
    val visibleAudience = display?.result
    val validAudience = request == null || (visibleAudience != null && visibleAudience.rows.none { it.unresolved } &&
        (canInvite || choice.selection.manualEmails.isEmpty()) &&
        (visibleAudience.attendeeEmails.isEmpty() || canInvite) && (!visibleAudience.hasChat || canSendNotices))
    val dirty = summary != edit?.title.orEmpty() || location != edit?.location.orEmpty() ||
        description != edit?.description.orEmpty() || allDay != (edit?.allDay ?: false) ||
        dayStart != initialDayStart || dayEnd != initialDayEnd || timeStart != initialStart || timeEnd != initialEnd ||
        alerts != edit?.alerts.orEmpty() || guests != edit?.guests.orEmpty() || !choice.selection.isEmpty ||
        calendarId != initialCalendarId
    fun close() {
        if (saving) return
        if (dirty && !saveOutcomeUnknown) confirmDiscard = true else onDismiss()
    }

    if (eventSaved) {
        CalendarAudienceDeliveryPage(api, profileId, dispatchId, dispatch, noticeProof, saving, message, onDismiss)
        return
    }
    PlatformBackHandler(enabled = LocalScreenActive.current && (dirty || saving)) { close() }
    if (selectingPeople && profileId != null) {
        CalendarPeoplePicker(api, profileId, choice.selection, canInvite, organizer,
            onBack = { selectingPeople = false }, onAdd = { next ->
                choice = choice.selecting(next)
                reviewedInline = null
                message = ""
                selectingPeople = false
            })
        return
    }

    fun save() {
        if (saving || saveOutcomeUnknown || calendar == null || !validAudience) return
        if (start == null || finish == null) {
            message = "Choose a time that exists on this date"
            return
        }
        if (finish <= start && (startChanged || endChanged)) {
            message = "The event must end after it starts"
            return
        }
        val write = CalendarHook.write ?: return
        val draft = CalendarDraft(
            calendar.id, summary, start, finish, startZone, endZone, allDay, location, description, alerts,
            calendar.accountName, calendar.accountType, guests, edit?.let { CalendarEditRequest(it, startChanged, endChanged) },
            calendarAccountId = calendar.accountId,
        )
        saving = true
        message = ""
        scope.launch {
            try {
                val review = if (request == null || audienceTime == null) null else api.reviewCalendarAudience(request, audienceTime)
                if (request != null) {
                    if (review == null || review.snapshotId.isBlank() || visibleAudience == null) {
                        message = "Enter a title and time to review invitations."
                        return@launch
                    }
                    if (!review.matchesDestinations(visibleAudience) || (review.hasChat && review.noticeText != visibleAudience.noticeText)) {
                        reviewedInline = audienceTime to CalendarAudienceDisplay(request, lookupTime, review)
                        message = "The invitation review changed. Check the guest list and save again."
                        return@launch
                    }
                    if (review.rows.any { it.unresolved } || (review.hasChat && (!canSendNotices || review.noticeText == null)) ||
                        (review.attendeeEmails.isNotEmpty() && !canInvite)) {
                        message = "Choose the final destinations before saving."
                        return@launch
                    }
                }
                if (!CalendarHook.allowWriting()) {
                    message = "Allow calendar editing in Android to save this event"
                    return@launch
                }
                val checked = if (review == null || profileId == null) null else api.validateCalendarAudience(profileId, review.snapshotId)
                if (profiles != null && profiles.activeProfile.id != profileId) {
                    message = "Return to the profile that opened this event."
                    return@launch
                }
                if (review != null && (checked == null || !checked.matchesReview(review))) {
                    reviewedInline = null
                    retryAudience++
                    message = "The invitation review changed. Check the guest list and save again."
                    return@launch
                }
                val direct = checked?.hasChat == true
                val native = if (checked == null) draft else draft.copy(
                    guests = checked.guests(draft.guests + request?.choice?.selection?.manualEmails.orEmpty().map { address ->
                        CalendarGuest(address, request?.choice?.manualPeople?.get(address.lowercase())?.name.orEmpty())
                    }),
                    notice = if (direct && profileId != null) CalendarNoticeSaveRequest(profileId, checked.snapshotId, checked.attendeeEmails) else null,
                    requireInvitationSupport = checked.attendeeEmails.isNotEmpty(),
                )
                val result = write(native)
                if (!direct) {
                    onDismiss()
                    return@launch
                }
                eventSaved = true
                noticeProof = result.noticeProof
                val delivery = finishCalendarAudienceSave(requireNotNull(profileId), requireNotNull(checked), result,
                    verify = { CalendarHook.verifyNoticeProof?.invoke(it) == true &&
                        (profiles == null || profiles.activeProfile.id == profileId) },
                    confirm = { profile, snapshot -> api.confirmCalendarAudience(profile, snapshot) })
                if (!delivery.verified) {
                    message = "The event was saved. Direct notices were paused because the saved event could not be verified."
                    return@launch
                }
                val receipt = delivery.dispatch
                dispatch = receipt
                dispatchId = receipt?.id ?: 0L
                if (receipt == null) message = "The event was saved. Direct notice delivery is unconfirmed."
            } catch (e: Exception) {
                e.rethrowCancellation()
                if ((e as? CalendarWriteProblem)?.outcomeUnknown == true) saveOutcomeUnknown = true
                if (eventSaved) message = "The event was saved. Direct notice delivery is unconfirmed."
                else {
                    if (request != null && e !is CalendarWriteProblem) {
                        reviewedInline = null
                        retryAudience++
                    }
                    message = (e as? CalendarWriteProblem)?.message
                        ?: if (request != null) "The invitation review could not finish. Check the guest list and try again."
                        else "Could not save the event. Check that the calendar still allows editing and alerts."
                }
            } finally {
                saving = false
            }
        }
    }
    CalendarEditorFrame(
        if (edit == null) "New event" else "Edit event", onBack = ::close,
        action = {
            TextButton(onClick = ::save, enabled = !saving && !saveOutcomeUnknown && titleValid && calendar != null && validAudience) {
                Text(if (saving) "Saving…" else if (visibleAudience?.rows?.isNotEmpty() == true || visibleAudience?.attendeeEmails?.isNotEmpty() == true) "Save and invite" else "Save")
            }
        },
    ) { padding ->
        Box(Modifier.fillMaxSize().padding(padding).imePadding(), contentAlignment = Alignment.TopCenter) {
            Column(Modifier.widthIn(max = 620.dp).fillMaxWidth().verticalScroll(rememberScrollState())
                .padding(horizontal = 20.dp, vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                if (calendarError != null) CalendarFormError(calendarError)
                OutlinedTextField(summary, { summary = it }, label = { Text("Title") }, singleLine = true, enabled = !saving,
                    modifier = Modifier.fillMaxWidth())
                if (edit == null) CalendarWritableOption(calendarId, writable, enabled = !saving, onChange = { calendarId = it })
                else {
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                        CalendarColorDot(edit.calendar)
                        Text(edit.calendar.label)
                    }
                    if (edit.scope != CalendarEditScope.Single) Text(edit.scope.label, style = MaterialTheme.typography.labelLarge)
                    if (calendar == null) CalendarFormError("This calendar is no longer available in this profile.")
                }
                if (edit?.scope == CalendarEditScope.Series) {
                    Text("The recurring schedule stays the same.", style = MaterialTheme.typography.bodySmall)
                    CalendarHook.editEvent?.let { launch ->
                        TextButton(onClick = { launch(edit.source.eventId, edit.source.providerStart, edit.source.providerEnd) }) {
                            Text("Edit schedule in phone calendar")
                        }
                    }
                } else {
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        Text("All day", modifier = Modifier.weight(1f))
                        Switch(allDay, { allDay = it }, enabled = !saving)
                    }
                    CalendarEditorWhen("Starts", dayStart, timeStart, allDay,
                        onDate = { if (!saving) input = CalendarInput.StartDate }, onTime = { if (!saving) input = CalendarInput.StartTime })
                    CalendarEditorWhen("Ends", dayEnd, timeEnd, allDay,
                        onDate = { if (!saving) input = CalendarInput.EndDate }, onTime = { if (!saving) input = CalendarInput.EndTime })
                    if (!allDay && (startZone != zone || endZone != zone)) CalendarDetailLine("Time zone",
                        if (startZone == endZone) startZone else "$startZone → $endZone")
                }
                OutlinedTextField(location, { location = it }, label = { Text("Location") }, singleLine = true, enabled = !saving,
                    modifier = Modifier.fillMaxWidth())
                OutlinedTextField(description, { description = it }, label = { Text("Description") }, maxLines = 4, enabled = !saving,
                    modifier = Modifier.fillMaxWidth())
                for (alert in alerts) Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    Text(calendarReminderLabel(alert), modifier = Modifier.weight(1f))
                    TextButton(onClick = { alerts = alerts - alert }, enabled = !saving) { Text("Remove") }
                }
                CalendarOption("Alerts", "", listOf(0, 5, 10, 15, 30, 60, 1440).filterNot { it in alerts }.map {
                    it.toString() to calendarReminderLabel(it)
                }, enabled = !saving, placeholder = "Add alert", onChange = { alerts = (alerts + it.toInt()).sortedDescending() })
                Text("People", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                val resolvedRows = visibleAudience?.rows.orEmpty()
                val known = resolvedRows.mapNotNullTo(mutableSetOf()) { it.email?.lowercase() }
                val manualRows = (guests.map { it.email } + choice.selection.manualEmails).distinctBy(String::lowercase)
                    .filterNot { it.lowercase() in known }
                for (address in manualRows) {
                    val manual = choice.manualPeople[address.lowercase()]
                    val name = guests.firstOrNull { it.email.equals(address, ignoreCase = true) }?.name
                        ?: manual?.name.orEmpty()
                    val supported = canInvite || choice.selection.manualEmails.none { it.equals(address, ignoreCase = true) }
                    CalendarAudienceLine(api, CalendarAudienceRow("existing/$address", name = name.ifBlank { address },
                        avatar = manual?.avatar.orEmpty(), address = if (supported) address else "",
                        reason = if (supported) "" else "This calendar cannot invite by email."),
                        onRemove = if (!saving && (edit == null || guestAccess?.allowed == true)) ({
                            guests = guests.filterNot { it.email.equals(address, ignoreCase = true) }
                            choice = choice.removingEmail(address)
                            reviewedInline = null
                        }) else null, onDestination = null)
                }
                for (row in resolvedRows) {
                    val override = row.key in choice.emailOverrides || row.key in choice.chatOverrides
                    val canChoose = !saving && row.key.isNotBlank() && (override ||
                        canInvite && (row.personId > 0 || row.staleChoice || row.availableEmails.size > 1) ||
                        canSendNotices && row.availableChats.isNotEmpty())
                    CalendarAudienceLine(api, row, onRemove = if (!saving) ({
                        guests = guests.filterNot { it.email.equals(row.address, ignoreCase = true) }
                        choice = choice.excluding(row)
                        reviewedInline = null
                        message = ""
                    }) else null, onDestination = if (canChoose) ({ choosingDestination = row.key }) else null)
                }
                if (request != null && visibleAudience == null && display?.error != true) LinearProgressIndicator(Modifier.fillMaxWidth())
                if (display?.error == true) TextButton(onClick = { retryAudience++ }, enabled = !saving) { Text("Retry guest lookup") }
                if ((visibleAudience?.hiddenCount ?: 0) > 0 || visibleAudience?.incomplete == true) {
                    Text(calendarIncompleteAudience(visibleAudience), style = MaterialTheme.typography.bodySmall)
                }
                if (profileId != null && (canInvite || canSendNotices)) {
                    TextButton(enabled = !saving, onClick = { selectingPeople = true }) { Text("Add people") }
                }
                if (visibleAudience?.attendeeEmails?.isNotEmpty() == true || edit?.mayNotifyGuests == true) {
                    Text("Your calendar service may notify email guests when the event is saved.",
                        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                visibleAudience?.takeIf { it.hasChat }?.noticeText?.let {
                    Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                if (message.isNotBlank()) CalendarFormError(message)
            }
        }
    }
    if (confirmDiscard) AlertDialog(
        onDismissRequest = { confirmDiscard = false }, title = { Text("Discard changes?") },
        confirmButton = { TextButton(onClick = onDismiss) { Text("Discard") } },
        dismissButton = { TextButton(onClick = { confirmDiscard = false }) { Text("Keep editing") } },
    )
    visibleAudience?.rows?.firstOrNull { it.key == choosingDestination }?.let { row ->
        fun use(next: CalendarAudienceChoice) {
            choice = next
            reviewedInline = null
            message = ""
            choosingDestination = null
        }
        CalendarAudienceDestinationPicker(row, organizer, canInvite, canSendNotices,
            hasOverride = row.key in choice.emailOverrides || row.key in choice.chatOverrides,
            onKnownEmail = { use(choice.usingKnownEmail(row, it)) },
            onChat = { use(choice.usingChat(row, it)) },
            onManualEmail = { use(choice.usingManualEmail(row, it)) },
            onReset = { use(choice.clearingDestination(row.key)) },
            onDismiss = { choosingDestination = null })
    }
    when (input) {
        CalendarInput.StartDate -> CalendarEditorDate(dayStart, onDismiss = { input = null }) { next ->
            dayEnd += next - dayStart
            dayStart = next
        }
        CalendarInput.EndDate -> CalendarEditorDate(dayEnd, onDismiss = { input = null }) { dayEnd = it }
        CalendarInput.StartTime -> CalendarEditorTime(timeStart, onDismiss = { input = null }) {
            timeStart = it
            if (dayStart == dayEnd && timeEnd <= it) {
                timeEnd = (it + 60) % 1440
                if (timeEnd < it) dayEnd += 1
            }
        }
        CalendarInput.EndTime -> CalendarEditorTime(timeEnd, onDismiss = { input = null }) { timeEnd = it }
        null -> Unit
    }
}

private enum class CalendarInput { StartDate, EndDate, StartTime, EndTime }

internal fun calendarDraftTime(day: Long, minutes: Int, zone: String, allDay: Boolean): Long? {
    val instant = zoneMillis(day, minutes / 60, minutes % 60, zone)
    if (allDay) return instant
    val loc = zoneParts(instant, zone)
    return instant.takeIf { loc.epochDay == day && loc.hour * 60 + loc.minute == minutes }
}

@Composable
private fun CalendarDetailLine(label: String, text: String) {
    Column {
        Text(label, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Text(text, style = MaterialTheme.typography.bodyMedium)
    }
}

private fun calendarReminderLabel(minutes: Int): String = when (minutes) {
    0 -> "At start"
    60 -> "1 hour before"
    1440 -> "1 day before"
    else -> "$minutes min before"
}

@Composable
private fun CalendarEditorWhen(label: String, day: Long, minutes: Int, allDay: Boolean, onDate: () -> Unit, onTime: () -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Text(label, modifier = Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium)
        val parts = calendarDateParts(day)
        TextButton(onClick = onDate) {
            Text("${CalendarMonths[parts.month - 1].take(3)} ${parts.day}", maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        if (!allDay) TextButton(onClick = onTime) { Text("${minutes / 60}:${(minutes % 60).toString().padStart(2, '0')}") }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun CalendarEditorDate(day: Long, onDismiss: () -> Unit, onSet: (Long) -> Unit) {
    val state = rememberDatePickerState(initialSelectedDateMillis = day * CalendarDayMs)
    DatePickerDialog(onDismissRequest = onDismiss,
        confirmButton = {
            TextButton(onClick = { state.selectedDateMillis?.let { onSet(it / CalendarDayMs) }; onDismiss() }) { Text("Set date") }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    ) { DatePicker(state = state) }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun CalendarEditorTime(minutes: Int, onDismiss: () -> Unit, onSet: (Int) -> Unit) {
    val state = rememberTimePickerState(initialHour = minutes / 60, initialMinute = minutes % 60, is24Hour = true)
    AlertDialog(onDismissRequest = onDismiss, title = { Text("Time") }, text = { TimeInput(state) },
        confirmButton = {
            TextButton(onClick = { onSet(state.hour * 60 + state.minute); onDismiss() }) { Text("Set time") }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}

@Composable
private fun CalendarOption(
    label: String, selection: String, options: List<Pair<String, String>>, enabled: Boolean = true,
    placeholder: String = "Choose", onChange: (String) -> Unit,
) {
    val current = options.firstOrNull { it.first == selection }?.second ?: placeholder
    CalendarOptionMenu(label, current, enabled && options.isNotEmpty(), onChange) { select ->
        for ((key, text) in options) {
            DropdownMenuItem(text = { Text(text) }, onClick = { select(key) },
                trailingIcon = if (key == selection) ({ Icon(Glyphs.Check, contentDescription = "Selected") }) else null)
        }
    }
}

@Composable
private fun CalendarWritableOption(selection: String, calendars: List<WorkspaceCalendar>, enabled: Boolean, onChange: (String) -> Unit) {
    val groups = remember(calendars) { calendarAccountGroups(calendars) }
    val selected = calendars.firstOrNull { it.id == selection }
    val account = groups.firstOrNull { group -> group.calendars.any { it.id == selection } }
    CalendarOptionMenu(
        "Calendar", selected?.label?.ifBlank { "Calendar" } ?: "Choose", enabled && calendars.isNotEmpty(),
        onChange, selected, account?.label,
    ) { select ->
        for ((name, choices) in groups) {
            CalendarAccountHeading(name, Modifier.padding(start = 12.dp, end = 12.dp, top = 10.dp, bottom = 2.dp))
            for (calendar in choices) {
                DropdownMenuItem(
                    text = { Text(calendar.label.ifBlank { "Calendar" }) },
                    onClick = { select(calendar.id) },
                    leadingIcon = { CalendarColorDot(calendar) },
                    trailingIcon = if (calendar.id == selection) ({ Icon(Glyphs.Check, contentDescription = "Selected") }) else null,
                )
            }
        }
    }
}

@Composable
private fun CalendarOptionMenu(
    label: String,
    current: String,
    enabled: Boolean,
    onChange: (String) -> Unit,
    calendar: WorkspaceCalendar? = null,
    account: String? = null,
    content: @Composable ColumnScope.((String) -> Unit) -> Unit,
) {
    var open by remember { mutableStateOf(false) }
    Box(Modifier.fillMaxWidth()) {
        Row(Modifier.fillMaxWidth().clip(MaterialTheme.shapes.small)
            .clickable(enabled = enabled) { open = true }.padding(vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                Text(label, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    if (calendar != null) CalendarColorDot(calendar)
                    Text(current, style = MaterialTheme.typography.bodyLarge, maxLines = 2, overflow = TextOverflow.Ellipsis)
                }
                if (account != null) Text(account, style = MaterialTheme.typography.labelSmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            Spacer(Modifier.size(8.dp))
            Icon(Glyphs.ArrowDown, contentDescription = null, modifier = Modifier.size(16.dp))
        }
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            content { key ->
                open = false
                onChange(key)
            }
        }
    }
}

@Composable
private fun CalendarFormError(message: String) {
    Text(message, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodyMedium)
}
