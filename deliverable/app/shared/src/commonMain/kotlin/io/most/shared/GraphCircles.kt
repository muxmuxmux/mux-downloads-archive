package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// The profile's Connections (graph.md "Connections"). Absent while Graph is off.

@Serializable
data class GraphConnection(val person: GraphPerson = GraphPerson(), val weight: Double = 0.0, val line: String = "",
    val why: List<GraphEvidence> = emptyList(), val manual: List<GraphManualRelationship> = emptyList())

suspend fun Api.graphConnections(personId: Long): List<GraphConnection> =
    client.request("graph.connections", buildJsonObject { put("person_id", personId) })

/** The profile's Connections (graph.md "On the profile"). */
@Composable
fun GraphConnectionsSection(api: Api, personId: Long, onOpenProfile: (Long) -> Unit) {
    val on = LocalGraph.current?.state == "on"
    var list by remember(personId) { mutableStateOf<List<GraphConnection>>(emptyList()) }
    var why by remember { mutableStateOf<GraphConnection?>(null) }
    LaunchedEffect(api, personId, on) {
        if (!on) {
            list = emptyList()
            return@LaunchedEffect
        }
        list = runCatching { api.graphConnections(personId) }.getOrDefault(emptyList())
        api.client.events.collect { event ->
            if (event.type() == "discovery.changed") {
                list = runCatching { api.graphConnections(personId) }.getOrDefault(list)
                why = list.firstOrNull { it.person.id == why?.person?.id }
            }
        }
    }
    if (list.isEmpty()) return
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp)) {
        Text("Connections", style = MaterialTheme.typography.titleSmall)
        for (c in list) {
            Row(Modifier.fillMaxWidth().clickable { onOpenProfile(c.person.id) }.padding(vertical = 4.dp),
                verticalAlignment = Alignment.CenterVertically) {
                Avatar(c.person.name, "", c.person.avatar, api, size = 32)
                Spacer(Modifier.width(10.dp))
                Column(Modifier.weight(1f)) {
                    Text(c.person.name, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Text(c.line, style = MaterialTheme.typography.bodySmall, maxLines = 2, overflow = TextOverflow.Ellipsis,
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                TextButton(onClick = { why = c }) { Text("How?") }
            }
        }
    }
    why?.let { c -> WhyDialog("How they know each other: " + c.person.name, c.why, onDismiss = { why = null }) }
}
