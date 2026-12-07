package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.filter
import kotlinx.coroutines.launch
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

private suspend fun Api.getCalendarNotice(profileId: String, dispatchId: Long): Broadcast =
    client.request("calendar.direct_notice_get", buildJsonObject {
        put("profile_id", profileId)
        put("dispatch_id", dispatchId)
    })

private suspend fun Api.retryCalendarNotice(profileId: String, dispatchId: Long, recipientId: Long): Broadcast =
    client.request("calendar.direct_notice_retry", buildJsonObject {
        put("profile_id", profileId)
        put("dispatch_id", dispatchId)
        put("recipient_ids", longs(listOf(recipientId)))
    })

/** Retry the pre-send check of a notice that needs attention, or cancel just that notice. */
private suspend fun Api.leaveCalendarNoticeAttention(profileId: String, dispatchId: Long, recipientId: Long, recheck: Boolean): Broadcast =
    client.request(if (recheck) "calendar.direct_notice_recheck" else "calendar.direct_notice_cancel", buildJsonObject {
        put("profile_id", profileId)
        put("dispatch_id", dispatchId)
        put("recipient_ids", longs(listOf(recipientId)))
    })

internal data class CalendarNoticeStatus(
    val text: String, val sent: Boolean = false, val canRetry: Boolean = false, val needsAttention: Boolean = false,
)

internal fun calendarNoticeStatus(recipient: BroadcastRecipient): CalendarNoticeStatus = when {
    recipient.status == "uncertain" || recipient.itemStatus == "uncertain" -> CalendarNoticeStatus("Delivery unconfirmed")
    recipient.itemStatus == "read" -> CalendarNoticeStatus("Read", sent = true)
    recipient.itemStatus == "delivered" -> CalendarNoticeStatus("Delivered", sent = true)
    recipient.itemStatus == "sent" -> CalendarNoticeStatus("Sent", sent = true)
    recipient.itemStatus == "failed" || recipient.status == "failed" -> CalendarNoticeStatus("Failed",
        canRetry = recipient.itemStatus == "failed" || recipient.itemNativeId.isBlank())
    recipient.status == "cancelled" -> CalendarNoticeStatus("Cancelled")
    recipient.status == "attention" ->
        CalendarNoticeStatus(deliveryLabelWithReason(DeliveryLabel.NeedsAttention, recipient.error), needsAttention = true)
    recipient.status == "queued" || recipient.status == "waiting" ->
        CalendarNoticeStatus(deliveryLabelWithReason(DeliveryLabel.Waiting, recipient.error))
    else -> CalendarNoticeStatus("Sending")
}

@Composable
internal fun CalendarAudienceDeliveryPage(
    api: Api, profileId: String?, dispatchId: Long, initial: Broadcast?, proof: CalendarSavedNoticeProof?,
    saving: Boolean, saveMessage: String, onDone: () -> Unit,
) {
    val profiles = LocalProfiles.current
    val activeProfile = profiles?.loaded == true && profiles.activeProfile.id == profileId
    val activeNow by rememberUpdatedState(activeProfile)
    var status by remember(initial, dispatchId) { mutableStateOf(initial) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf("") }
    val scope = rememberCoroutineScope()

    LaunchedEffect(api, profileId, activeProfile, dispatchId) {
        if (!activeProfile || profileId == null || dispatchId <= 0) return@LaunchedEffect
        coroutineScope {
            val updates = Channel<Unit>(Channel.CONFLATED)
            launch(start = CoroutineStart.UNDISPATCHED) {
                api.client.events.filter { it.type() == "broadcasts.changed" || it.type() == "item.changed" }
                    .collect { updates.trySend(Unit) }
            }
            updates.trySend(Unit)
            for (update in updates) {
                try {
                    status = api.getCalendarNotice(profileId, dispatchId)
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    error = "Could not refresh notice status."
                }
            }
        }
    }

    fun retry(recipient: BroadcastRecipient) {
        if (busy || profileId == null || proof == null || !activeProfile || !calendarNoticeStatus(recipient).canRetry) return
        busy = true
        error = ""
        scope.launch {
            try {
                if (CalendarHook.verifyNoticeProof?.invoke(proof) == true && activeNow) {
                    status = api.retryCalendarNotice(profileId, dispatchId, recipient.id)
                } else error = "The event changed or is unavailable. Retry is paused."
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = "Could not retry this notice. Check its status."
            } finally {
                busy = false
            }
        }
    }
    fun leaveAttention(recipient: BroadcastRecipient, recheck: Boolean) {
        if (busy || profileId == null || !activeProfile || !calendarNoticeStatus(recipient).needsAttention) return
        busy = true
        error = ""
        scope.launch {
            try {
                status = api.leaveCalendarNoticeAttention(profileId, dispatchId, recipient.id, recheck)
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = "Could not update this notice. Check its status."
            } finally {
                busy = false
            }
        }
    }
    PlatformBackHandler(enabled = LocalScreenActive.current && (saving || busy)) {}
    CalendarEditorFrame("Event saved", onBack = { if (!saving && !busy) onDone() }, action = {
        TextButton(enabled = !saving && !busy, onClick = onDone) { Text("Done") }
    }) { padding ->
        LazyColumn(Modifier.fillMaxSize().padding(padding).padding(horizontal = 20.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp)) {
            if (saving || busy) item { LinearProgressIndicator(Modifier.fillMaxWidth()) }
            if (saveMessage.isNotBlank()) item { Text(saveMessage) }
            if (error.isNotBlank()) item { Text(error, color = MaterialTheme.colorScheme.error) }
            if (saving && dispatchId <= 0) item { Text("Checking direct notices…") }
            val visible = status.takeIf { activeProfile }
            if (visible != null) {
                item { Text("${visible.recipients.count { calendarNoticeStatus(it).sent }} of ${visible.total} sent",
                    style = MaterialTheme.typography.titleMedium) }
                items(visible.recipients, key = { it.id }) { recipient ->
                    val delivery = calendarNoticeStatus(recipient)
                    Row(Modifier.fillMaxWidth().padding(vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                        Column(Modifier.weight(1f)) {
                            Text(recipient.name.ifBlank { "Recipient" })
                            Text("${networkLabel(recipient.network)} · ${delivery.text}", style = MaterialTheme.typography.bodySmall)
                        }
                        if (delivery.canRetry && proof != null) {
                            TextButton(enabled = !busy, onClick = { retry(recipient) }) { Text("Retry") }
                        }
                        if (delivery.needsAttention) {
                            TextButton(enabled = !busy, onClick = { leaveAttention(recipient, true) }) { Text("Retry") }
                            TextButton(enabled = !busy, onClick = { leaveAttention(recipient, false) }) { Text("Cancel") }
                        }
                    }
                }
            } else if (!saving && saveMessage.isBlank() && dispatchId <= 0) {
                item { Text("The event is on your calendar.") }
            }
        }
    }
}
