package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.material3.FilterChip
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

// Sending and showing locations and calendar events (views.md "Attachments and emoji").

/** One choice of the location sheet (location-sharing.md "Sending"). */
enum class LocationOption(val label: String) {
    Current("Send current location"),
    Pick("Share a location"),
    Live("Share live location"),
}

/**
 * What the composer's Location entry offers for a chat's media: a point (current or picked) where
 * the network takes locations, live where it keeps one moving. Empty hides the entry.
 */
fun locationOptions(media: MediaFeatures?): List<LocationOption> = buildList {
    if (media == null) return@buildList
    if (media.location) { add(LocationOption.Current); add(LocationOption.Pick) }
    if (media.liveLocation) add(LocationOption.Live)
}

/** The primary button of the location sheet: "Send" for a point, "Share for 1 h" for live. */
fun locationPrimaryLabel(option: LocationOption, liveDurationS: Long, sending: Boolean): String = when {
    sending -> if (option == LocationOption.Live) "Sharing…" else "Sending…"
    option == LocationOption.Live && liveDurationS == LiveUntilStopped -> "Share until I stop"
    option == LocationOption.Live -> "Share for " + (LiveDurations.firstOrNull { it.second == liveDurationS }?.first ?: "1 h")
    else -> "Send"
}

/**
 * The location sheet behind the composer's one Location entry: Send current location, Share a
 * location (pan or search the map, the pin in its centre) and, where the network keeps it moving,
 * Share live location with 15 min, 1 h or 8 h. The map fills what is left, so the choices and the
 * primary button always stay on screen, above the keyboard and the navigation bar.
 */
@Composable
fun LocationSheet(
    services: DeviceServices,
    options: List<LocationOption>,
    sending: Boolean,
    untilStopped: Boolean = false,
    incognito: Boolean = false,
    onSendPoint: (Double, Double, String) -> Unit,
    onShareLive: (Double, Double, Long) -> Unit,
    onError: (String) -> Unit,
    onDismiss: () -> Unit,
) {
    if (options.isEmpty()) return
    val scope = rememberCoroutineScope()
    var option by remember { mutableStateOf(options.first()) }
    var liveDurationS by remember { mutableStateOf(3600L) }
    // The phone's own position, read once when the sheet opens; the pin for Current and Live.
    var here by remember { mutableStateOf<Pair<Double, Double>?>(null) }
    var locating by remember { mutableStateOf(true) }
    var camera by remember { mutableStateOf(MapCamera(30.0, 0.0, MinZoom)) }
    var picked by remember { mutableStateOf(false) }
    var address by remember { mutableStateOf<String?>(null) }
    var query by remember { mutableStateOf("") }
    var results by remember { mutableStateOf<List<Place>>(emptyList()) }
    var searching by remember { mutableStateOf(false) }
    val locate = rememberLocationRequest(
        onLocation = { lat, lng ->
            locating = false
            here = lat to lng
            if (!picked) camera = MapCamera(lat, lng, 16)
        },
        onError = { locating = false; onError(it) },
    )
    LaunchedEffect(Unit) { locate() }
    // The point the primary button sends: the phone's for Current and Live, the pin's for Pick.
    val point: Pair<Double, Double>? = if (option == LocationOption.Pick) (if (picked || here != null) camera.lat to camera.lng else null) else here
    LaunchedEffect(point, option) {
        address = null
        val pt = point ?: return@LaunchedEffect
        delay(if (option == LocationOption.Pick) 1_200 else 0)
        address = services.addressOf(pt.first, pt.second).orEmpty()
    }
    Dialog(onDismissRequest = onDismiss, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize()) {
            Column(Modifier.fillMaxSize().safeDrawingPadding().padding(12.dp)) {
                Text("Location", style = MaterialTheme.typography.titleLarge)
                Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(vertical = 6.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    for (o in options) FilterChip(selected = option == o, onClick = { option = o }, label = { Text(o.label) })
                }
                if (option == LocationOption.Pick) {
                    val search: () -> Unit = {
                        if (query.isNotBlank() && !searching) {
                            val address = query
                            searching = true
                            scope.launch {
                                results = services.searchPlaces(address)
                                searching = false
                                if (results.isEmpty()) onError("No place found for \"$address\"")
                            }
                        }
                    }
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        SharedSearchField(query, { query = it }, "Search for an address", Modifier.weight(1f), onSubmit = search)
                        TextButton(enabled = query.isNotBlank() && !searching, onClick = search) { Text(if (searching) "…" else "Search") }
                    }
                    if (results.isNotEmpty()) {
                        LazyColumn(Modifier.heightIn(max = 160.dp)) {
                            items(results) { p ->
                                Text(p.label, maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.fillMaxWidth()
                                    .clickable { camera = MapCamera(p.lat, p.lng, 17); picked = true; results = emptyList() }.padding(vertical = 8.dp))
                            }
                        }
                    }
                }
                // The map takes what is left; at least a strip of it, never the buttons' room.
                Box(Modifier.weight(1f).heightIn(min = 120.dp).fillMaxWidth().padding(vertical = 8.dp).clip(RoundedCornerShape(12.dp))) {
                    val cam = if (option == LocationOption.Pick) camera else here?.let { MapCamera(it.first, it.second, 16) } ?: camera
                    MapView(cam, services, Modifier.fillMaxSize(),
                        onMove = if (option == LocationOption.Pick) { c -> camera = c; picked = true } else null)
                    if (option == LocationOption.Pick) {
                        Column(Modifier.align(Alignment.TopEnd).padding(8.dp)) {
                            for ((label, delta) in listOf("+" to 1, "−" to -1)) {
                                Text(label, fontSize = 22.sp, modifier = Modifier.padding(bottom = 6.dp).width(40.dp).clip(RoundedCornerShape(8.dp))
                                    .background(MaterialTheme.colorScheme.surface)
                                    .clickable { camera = camera.copy(zoom = (camera.zoom + delta).coerceIn(MinZoom, MaxZoom)); picked = true }
                                    .padding(vertical = 4.dp, horizontal = 13.dp))
                            }
                        }
                    }
                }
                Text(when {
                    point == null && locating -> "Finding you…"
                    point == null -> "Move the map so the pin is on the place, or search."
                    address == null -> "Finding the address…"
                    address!!.isBlank() -> "${point.first.toString().take(9)}, ${point.second.toString().take(9)}"
                    else -> address!!
                }, style = MaterialTheme.typography.bodyMedium, maxLines = 2, overflow = TextOverflow.Ellipsis)
                if (option == LocationOption.Live) {
                    Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(top = 6.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        for ((label, seconds) in liveDurations(untilStopped)) {
                            FilterChip(selected = liveDurationS == seconds, onClick = { liveDurationS = seconds }, label = { Text(label) })
                        }
                    }
                    Text(if (liveDurationS == LiveUntilStopped) "Your location updates in this chat until you tap Stop."
                        else "Your location updates in this chat until then, or until you tap Stop.",
                        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    if (incognito) Text(LiveIncognitoWarning, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
                }
                Row(Modifier.fillMaxWidth().padding(top = 8.dp), horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically) {
                    if (option == LocationOption.Pick) {
                        TextButton(enabled = here != null, onClick = { here?.let { camera = MapCamera(it.first, it.second, 16); picked = true } }) {
                            Text("📍 Here")
                        }
                    }
                    Spacer(Modifier.weight(1f))
                    TextButton(onClick = onDismiss) { Text("Cancel") }
                    Button(enabled = point != null && !sending, onClick = {
                        val (lat, lng) = point ?: return@Button
                        if (option == LocationOption.Live) onShareLive(lat, lng, liveDurationS)
                        else onSendPoint(lat, lng, if (option == LocationOption.Pick) address.orEmpty() else "")
                    }) { Text(locationPrimaryLabel(option, liveDurationS, sending)) }
                }
            }
        }
    }
}

/** Picks an upcoming event from the device calendar, or makes one with the quick form. */
@Composable
fun EventPicker(services: DeviceServices, onPicked: (CalEvent) -> Unit, onError: (String) -> Unit, onDismiss: () -> Unit) {
    var events by remember { mutableStateOf<List<CalEvent>?>(null) }
    var allowed by remember { mutableStateOf<Boolean?>(null) }
    var form by remember { mutableStateOf(false) }
    val ask = rememberCalendarPermission { allowed = it }
    LaunchedEffect(Unit) { ask() }
    LaunchedEffect(allowed) { if (allowed == true) events = services.upcomingEvents() }
    if (form) {
        NewEventForm(onSave = { form = false; onPicked(it) }, onDismiss = { form = false })
        return
    }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Send an event") },
        text = {
            Column {
                TextButton(onClick = { form = true }) { Text("＋ New event") }
                val list = events
                when {
                    allowed == false -> Text("mux has no access to the calendar. Allow it in Android's settings, or make a new event.",
                        style = MaterialTheme.typography.bodySmall)
                    list == null -> Text("Loading your calendar…", style = MaterialTheme.typography.bodySmall)
                    list.isEmpty() -> Text("No upcoming events in the calendar.", style = MaterialTheme.typography.bodySmall)
                    else -> LazyColumn(Modifier.heightIn(max = 380.dp)) {
                        items(list) { e ->
                            Column(Modifier.fillMaxWidth().clickable { onPicked(e) }.padding(vertical = 8.dp)) { EventCardContent(e) }
                        }
                    }
                }
            }
        },
        confirmButton = {},
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}

@Composable
private fun NewEventForm(onSave: (CalEvent) -> Unit, onDismiss: () -> Unit) {
    val hour = 3_600_000L
    var title by remember { mutableStateOf("") }
    var location by remember { mutableStateOf("") }
    var start by remember { mutableStateOf((nowMillis() / hour + 1) * hour) }
    var end by remember { mutableStateOf(start + hour) }
    var picking by remember { mutableStateOf<String?>(null) }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("New event") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                OutlinedTextField(title, { title = it }, singleLine = true, placeholder = { Text("Title") }, modifier = Modifier.fillMaxWidth())
                TextButton(onClick = { picking = "start" }) { Text("Starts: " + friendlyTime(start, MinuteClock.now)) }
                TextButton(onClick = { picking = "end" }) { Text("Ends: " + friendlyTime(end, MinuteClock.now)) }
                OutlinedTextField(location, { location = it }, singleLine = true, placeholder = { Text("Location (optional)") },
                    modifier = Modifier.fillMaxWidth())
            }
        },
        confirmButton = {
            TextButton(enabled = title.isNotBlank() && end >= start, onClick = { onSave(CalEvent(title.trim(), start, end, location = location.trim())) }) {
                Text("Next")
            }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
    when (picking) {
        "start" -> SendTimePicker(start, onDismiss = { picking = null }) { picked ->
            val length = (end - start).coerceAtLeast(0)
            start = picked; end = picked + length; picking = null
        }
        "end" -> SendTimePicker(end, onDismiss = { picking = null }) { picked -> end = maxOf(picked, start); picking = null }
    }
}

/** An event's title, when and where. */
@Composable
fun EventCardContent(e: CalEvent, showCalendarMark: Boolean = true) {
    Column {
        val title = if (showCalendarMark) "📅 " + e.title else e.title
        Text(title, fontWeight = FontWeight.SemiBold, maxLines = 2, overflow = TextOverflow.Ellipsis)
        Text(eventWhen(e, MinuteClock.now), style = MaterialTheme.typography.bodySmall)
        if (e.location.isNotBlank()) Text(e.location, style = MaterialTheme.typography.bodySmall, maxLines = 2, overflow = TextOverflow.Ellipsis)
    }
}

/** Whether a message is a location with a point. */
fun Item.geoPoint(): Pair<Double, Double>? =
    if (msgType() != "m.location") null
    else ((payload as? JsonObject)?.get("geo_uri") as? JsonPrimitive)?.content?.let { parseGeoUri(it) }

/** A location bubble's map with its pin and the place's name; tapping opens the phone's maps app. */
@Composable
fun LocationPreview(item: Item) {
    val (lat, lng) = item.geoPoint() ?: return
    val services = rememberDeviceServices()
    val open = rememberUrlOpener {}
    val label = item.summary.removePrefix("Location").removePrefix(":").trim()
        .ifBlank { ((item.payload as? JsonObject)?.get("body") as? JsonPrimitive)?.content.orEmpty().takeIf { it != "Location" }.orEmpty() }
    Column(Modifier.clickable { open(geoLink(lat, lng, label)) }) {
        MapView(MapCamera(lat, lng, 15), services, Modifier.fillMaxWidth().height(150.dp))
        Text(label.ifBlank { "📍 ${lat.toString().take(8)}, ${lng.toString().take(8)}" }, style = MaterialTheme.typography.bodyMedium,
            maxLines = 3, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(start = 10.dp, end = 10.dp, top = 6.dp))
    }
}

/** Whether a message is a calendar event file stored here. */
fun Item.isEventFile(): Boolean = !redacted && blobRef.isNotBlank() && (mime().startsWith("text/calendar") || fileName().endsWith(".ics", ignoreCase = true))

/** An event file as an event card with Add to calendar. */
@Composable
fun EventFileCard(api: Api, item: Item) {
    val services = rememberDeviceServices()
    val event by produceState<CalEvent?>(null, item.blobRef) {
        value = api.mediaPath("mxc://most.local/${item.blobRef}")?.let { services.readText(it) }?.let { parseIcs(it) }
    }
    val e = event ?: return
    Column(Modifier.padding(start = 10.dp, end = 10.dp, top = 8.dp).fillMaxWidth().clip(RoundedCornerShape(10.dp))
        .background(MaterialTheme.colorScheme.surface.copy(alpha = 0.6f)).padding(10.dp)) {
        EventCardContent(e)
        Text("Add to calendar", style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary,
            fontWeight = FontWeight.SemiBold, modifier = Modifier.padding(top = 6.dp).clickable { services.addToCalendar(e) })
    }
}
