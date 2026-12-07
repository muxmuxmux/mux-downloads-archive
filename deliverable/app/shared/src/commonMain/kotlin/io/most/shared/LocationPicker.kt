package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.RadioButton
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
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Where people live (graph.md "Where people live"): the profile's Lives in row, its location
// picker, and the Map's styling by certainty.

@Serializable
data class GraphLocationPlace(val label: String = "", val city: String = "", val region: String = "", val country: String = "",
    val lat: Double = 0.0, val lon: Double = 0.0, val address: String = "", val exactLat: Double = 0.0, val exactLon: Double = 0.0)

@Serializable
data class GraphLocationCandidate(val key: String = "", val kind: String = "", val source: String = "", val place: GraphLocationPlace = GraphLocationPlace(),
    val precision: String = "", val certainty: Double = 0.0, val evidence: String = "", val support: Double = 0.0, val tier: String = "")

@Serializable
data class GraphPersonLocation(val personId: Long = 0, val place: GraphLocationPlace = GraphLocationPlace(), val precision: String = "",
    val certainty: Double = 0.0, val tier: String = "", val key: String = "", val kind: String = "", val source: String = "",
    val evidence: String = "", val chosen: Boolean = false, val automatic: GraphPersonLocation? = null,
    val candidates: List<GraphLocationCandidate> = emptyList())

@Serializable
private data class GraphLocationAnswer(val location: GraphPersonLocation? = null)

suspend fun Api.graphLocation(personId: Long): GraphPersonLocation? =
    client.request<GraphLocationAnswer>("graph.location", buildJsonObject { put("person_id", personId) }).location

/** Stores the picker's choice: [key] a candidate, [query] a searched place, or a point; none is Automatic. */
suspend fun Api.graphSetLocation(personId: Long, key: String? = null, query: String? = null, lat: Double? = null, lon: Double? = null): GraphPersonLocation? =
    client.request<GraphLocationAnswer>("graph.location.set", buildJsonObject {
        put("person_id", personId)
        when {
            key != null -> put("key", key)
            query != null -> put("query", query)
            lat != null && lon != null -> { put("lat", lat); put("lon", lon) }
            else -> put("automatic", true)
        }
    }).location

/** How a face is drawn on the Map for its place's tier. */
data class FaceStyle(val alpha: Float, val dashed: Boolean, val halo: Boolean)

/** Certain is crisp, likely has a dashed ring, a guess is faded inside a soft halo. */
fun faceStyle(tier: String?): FaceStyle = when (tier) {
    "likely" -> FaceStyle(1f, dashed = true, halo = false)
    "guess" -> FaceStyle(0.7f, dashed = false, halo = true)
    else -> FaceStyle(1f, dashed = false, halo = false)
}

/** The Map with low-confidence places left out. */
fun withoutGuesses(d: GraphMapData): GraphMapData = d.copy(people = d.people.filterValues { it.tier != "guess" })

/** "City · likely", "Region · guess", "Exact address · certain". */
fun locationLine(precision: String, tier: String): String =
    listOf(when (precision) { "exact" -> "Exact address"; "region" -> "Region"; "country" -> "Country"; else -> "City" }, tier)
        .filter { it.isNotBlank() }.joinToString(" · ")

/** The place's name with its region or country for context: "Ottawa, Ontario". */
fun locationName(p: GraphLocationPlace): String =
    listOf(p.label, p.region.takeIf { it != p.label }.orEmpty()).filter { it.isNotBlank() }.joinToString(", ")

/** The words beside Directions for a place that is not exact. */
fun approximateNote(precision: String): String? = when (precision) {
    "exact" -> null
    "region" -> "Approximate: region only"
    "country" -> "Approximate: country only"
    else -> ApproximateNote
}

/** About's Lives in row: the combined place, its tier and source; tapping opens the picker. */
@Composable
fun PersonLocationRow(api: Api, personId: Long, onMap: ((String) -> Unit)?, onPickOnMap: ((Long) -> Unit)?) {
    var loc by remember(personId) { mutableStateOf<GraphPersonLocation?>(null) }
    var picking by remember { mutableStateOf(false) }
    val maps = rememberMapsOpener()
    var mapsNote by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(personId) {
        loc = runCatching { api.graphLocation(personId) }.getOrNull()
        api.client.events.collect { if (it.type() == "graph.changed") loc = runCatching { api.graphLocation(personId) }.getOrDefault(loc) }
    }
    val l = loc ?: return
    Row(Modifier.fillMaxWidth().clickable { picking = true }.padding(vertical = 4.dp)) {
        Text("Lives in", Modifier.width(96.dp), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Column(Modifier.weight(1f)) {
            Text(listOf(locationName(l.place), l.tier).filter { it.isNotBlank() }.joinToString(" · "), style = MaterialTheme.typography.bodyMedium)
            Text(l.evidence, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Column(horizontalAlignment = Alignment.End) {
            if (onMap != null) TextButton(onClick = { onMap(l.place.label) }) { Text("On the map") }
            val target = MapsTarget(address = l.place.address.ifBlank { listOf(l.place.label, l.place.country).filter { it.isNotBlank() }.distinct().joinToString(", ") },
                approximate = l.kind != "card")
            TextButton(onClick = { mapsNote = maps.directions(target) }) { Text("Directions") }
            if (l.kind != "card") approximateNote(l.precision)?.let {
                Text(it, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
    }
    if (picking) LocationPickerSheet(api, l, onDismiss = { picking = false }, onChanged = { loc = it },
        onPickOnMap = onPickOnMap?.let { f -> { picking = false; f(personId) } })
    mapsNote?.let { note ->
        androidx.compose.material3.AlertDialog(onDismissRequest = { mapsNote = null },
            confirmButton = { TextButton(onClick = { mapsNote = null }) { Text("OK") } }, text = { Text(note) })
    }
}

/** The location picker (graph.md "Where people live"): Automatic, every candidate, and Custom. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun LocationPickerSheet(api: Api, loc: GraphPersonLocation, onDismiss: () -> Unit, onChanged: (GraphPersonLocation?) -> Unit,
    onPickOnMap: (() -> Unit)?) {
    val scope = rememberCoroutineScope()
    var query by remember { mutableStateOf("") }
    var error by remember { mutableStateOf<String?>(null) }
    fun set(block: suspend () -> GraphPersonLocation?) {
        scope.launch {
            try { onChanged(block()); error = null; onDismiss() } catch (e: Exception) { e.rethrowCancellation(); error = e.message ?: "Couldn't set the place" }
        }
    }
    val auto = if (loc.chosen) loc.automatic else loc
    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 16.dp, vertical = 8.dp)) {
            Text("Where do they live?", style = MaterialTheme.typography.titleMedium)
            // Confirm: a guess or likely place becomes certain.
            if (!loc.chosen && loc.tier != "certain") TextButton(onClick = { set { api.graphSetLocation(loc.personId, key = loc.key) } }) {
                Text("Confirm ${loc.place.label}")
            }
            Row(Modifier.fillMaxWidth().clickable { set { api.graphSetLocation(loc.personId) } }.padding(vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically) {
                RadioButton(selected = !loc.chosen, onClick = null)
                Column(Modifier.padding(start = 8.dp)) {
                    Text("Automatic", style = MaterialTheme.typography.bodyLarge)
                    Text(auto?.let { listOf(locationName(it.place), it.tier).joinToString(" · ") } ?: "No place from any source",
                        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
            HorizontalDivider()
            for (c in loc.candidates) {
                Row(Modifier.fillMaxWidth().clickable { set { api.graphSetLocation(loc.personId, key = c.key) } }.padding(vertical = 6.dp),
                    verticalAlignment = Alignment.CenterVertically) {
                    RadioButton(selected = loc.chosen && loc.key == c.key, onClick = null)
                    Column(Modifier.padding(start = 8.dp)) {
                        Text(locationName(c.place), style = MaterialTheme.typography.bodyLarge)
                        Text(locationLine(c.precision, c.tier), style = MaterialTheme.typography.bodySmall)
                        Text(c.evidence, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                }
            }
            HorizontalDivider()
            Text("Custom", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 8.dp))
            if (loc.chosen && loc.kind == "user") Text(locationName(loc.place) + " · chosen by you", style = MaterialTheme.typography.bodySmall)
            val submit: () -> Unit = { if (query.isNotBlank()) set { api.graphSetLocation(loc.personId, query = query.trim()) } }
            Row(verticalAlignment = Alignment.CenterVertically) {
                SharedSearchField(query, { query = it }, "City, region or country", Modifier.weight(1f), onSubmit = submit)
                TextButton(enabled = query.isNotBlank(), onClick = submit) { Text("Set") }
            }
            if (onPickOnMap != null) TextButton(onClick = onPickOnMap) { Text("Pick on the map") }
            error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
        }
    }
}
