package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal const val CalendarDeliverySourceId = "mux:delivery-estimates"

@Serializable
internal data class CalendarDeliveryParcel(val carrier: String = "", val number: String)

@Serializable
internal data class CalendarDeliveryEstimate(
    @SerialName("conversation_id") val conversationId: Long,
    val title: String,
    val start: Long,
    val end: Long,
    @SerialName("all_day") val allDay: Boolean,
    val status: String,
    val order: String = "",
    val parcels: List<CalendarDeliveryParcel> = emptyList(),
    val source: ActivitySource? = null,
    val evidence: String,
) {
    fun occurrence(): CalendarOccurrence = CalendarOccurrence(
        eventId = conversationId.toString(),
        calendarId = CalendarDeliverySourceId,
        start = start,
        end = end,
        allDay = allDay,
        title = title,
        description = "Delivery estimate · $status",
        deliveryId = conversationId,
    )
}

internal suspend fun Api.calendarDeliveryEstimates(profileId: String?, from: Long, to: Long, zone: String): List<CalendarOccurrence> =
    client.request<List<CalendarDeliveryEstimate>>("calendar.delivery_estimates", buildJsonObject {
        put("profile_id", profileId ?: EverythingProfileId)
        put("from", from)
        put("to", to)
        put("zone", zone)
    }).map { it.occurrence() }

internal suspend fun Api.calendarDeliveryEstimate(profileId: String?, conversationId: Long, zone: String): CalendarDeliveryEstimate? =
    client.request("calendar.delivery_estimate", buildJsonObject {
        put("profile_id", profileId ?: EverythingProfileId)
        put("conversation_id", conversationId)
        put("zone", zone)
    })

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun CalendarDeliveryDetailsPage(api: Api, profileId: String?, deliveryId: Long, onBack: () -> Unit) {
    val profiles = LocalProfiles.current
    val profileReady = profiles?.loaded != false && profiles?.scopeId == profileId
    val zone = localZoneId()
    val now = MinuteClock.now
    var revision by remember(api, deliveryId, profileId) { mutableIntStateOf(0) }
    LaunchedEffect(api, deliveryId, profileId) {
        api.client.events.collect { event ->
            if (event.type() == TrackingChangedEvent || event.type() in CalendarSettingsEvents) revision++
        }
    }
    val result by produceState<Result<CalendarDeliveryEstimate?>?>(null, api, profileId, deliveryId, profileReady, zone, revision) {
        value = null
        if (profileReady) value = try {
            Result.success(api.calendarDeliveryEstimate(profileId, deliveryId, zone))
        } catch (e: Exception) {
            e.rethrowCancellation()
            Result.failure(e)
        }
    }
    val estimate = result?.getOrNull()?.takeIf { profileReady && it.end > now }
    Scaffold(topBar = { TopAppBar(title = { Text("Delivery estimate") }, navigationIcon = { BackIconButton(onBack) }) }) { padding ->
        Box(Modifier.fillMaxSize().padding(padding), contentAlignment = Alignment.TopCenter) {
            when {
                estimate != null -> CalendarDeliveryDetails(estimate, zone, now)
                profiles?.loaded != false && !profileReady -> CalendarMessage("This delivery belongs to another profile")
                result == null -> LinearProgressIndicator(Modifier.fillMaxWidth())
                result?.isFailure == true -> CalendarMessage("Delivery details could not be loaded", onRetry = { revision++ })
                else -> CalendarMessage("This estimate is no longer current")
            }
        }
    }
}

@Composable
private fun CalendarDeliveryDetails(estimate: CalendarDeliveryEstimate, zone: String, now: Long) {
    val (date, time) = calendarOccurrenceLabels(estimate.occurrence(), zone, now)
    val openSource = LocalCalendarOpenSource.current
    val source = estimate.source
    val accent = MaterialTheme.colorScheme.tertiary
    Column(Modifier.widthIn(max = 684.dp).fillMaxWidth().verticalScroll(rememberScrollState()).padding(20.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(calendarDeliveryTitle(estimate.title, delivery = true), inlineContent = calendarDeliveryIcon(accent),
            style = MaterialTheme.typography.headlineSmall)
        Text(date, style = MaterialTheme.typography.titleMedium)
        Text(if (estimate.allDay) "Time to be confirmed" else time, style = MaterialTheme.typography.bodyMedium)
        Text(estimate.status, color = accent, style = MaterialTheme.typography.labelLarge)
        if (estimate.order.isNotBlank()) TrackingRowView(TrackingRow("Order", estimate.order, copy = true))
        for (parcel in estimate.parcels) {
            TrackingRowView(TrackingRow(parcel.carrier.ifBlank { "Tracking number" }, parcel.number, copy = true))
        }
        Text(estimate.evidence, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        if (source != null) {
            Text(source.title.ifBlank { networkLabel(source.network) }, style = MaterialTheme.typography.bodyMedium)
            if (openSource != null && source.conversationId > 0) {
                FilledTonalButton(onClick = { openSource(source) }) { Text("Open source conversation") }
            }
        }
    }
}
