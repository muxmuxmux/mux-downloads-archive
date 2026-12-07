package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
internal data class NearbyDeviceProfile(
    @SerialName("conversation_id") val conversationId: Long,
    @SerialName("identity_id") val identityId: Long,
    @SerialName("person_id") val personId: Long,
    val network: String,
    val name: String,
    @SerialName("device_type") val deviceType: String = "",
    val fingerprint: String,
    val trusted: Boolean,
    @SerialName("marked_self") val markedSelf: Boolean,
)

internal fun IdentityInfo.isNearbyDeviceIdentity(): Boolean = network == "kdeconnect" || network == "localsend"

internal fun JsonObject.isNearbyProfileEvent(): Boolean =
    isPeopleEvent() || type() in setOf("kdeconnect.state", "kdeconnect.paired", "localsend.verification_changed", "profiles.changed")

internal suspend fun Api.nearbyDevice(conversationId: Long, profileId: String): NearbyDeviceProfile? =
    client.request("nearby.contact_profile", buildJsonObject {
        put("conversation_id", conversationId)
        put("profile_id", profileId)
        put("include_untrusted", true)
    })

internal suspend fun Api.nearbyDevices(personId: Long, profileId: String): List<NearbyDeviceProfile> =
    client.request("nearby.contact_profiles", buildJsonObject {
        put("person_id", personId)
        put("profile_id", profileId)
    })

internal suspend fun Api.setNearbyDeviceOwner(device: NearbyDeviceProfile, profileId: String, mine: Boolean): NearbyDeviceProfile {
    GraphNetworkPrefetch.clear()
    return client.request("nearby.contact_self", buildJsonObject {
        put("conversation_id", device.conversationId)
        put("profile_id", profileId)
        put("identity_id", device.identityId)
        put("mine", mine)
    })
}

@Composable
internal fun NearbyDeviceIdentity(
    api: Api,
    device: NearbyDeviceProfile,
    profileId: String,
    onVerify: () -> Unit,
    onChangeOwner: suspend (Boolean) -> Unit,
    onChanged: suspend () -> Unit,
) {
    val scope = rememberCoroutineScope()
    var working by remember(device.identityId) { mutableStateOf(false) }
    var confirmUnpair by remember(device.identityId) { mutableStateOf(false) }
    var error by remember(device.identityId) { mutableStateOf<String?>(null) }
    fun act(block: suspend () -> Unit) {
        working = true
        error = null
        scope.launch {
            try { block() }
            catch (e: Exception) { e.rethrowCancellation(); error = e.message ?: "Could not update device" }
            finally { working = false }
        }
    }
    val kde = device.network == "kdeconnect"
    val status = if (kde) {
        if (device.trusted) "Paired" else "Not paired"
    } else {
        if (device.trusted) "Verified" else "Not verified"
    }
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text(device.name.ifBlank { networkLabel(device.network) }, style = MaterialTheme.typography.titleMedium)
        val type = device.deviceType.replaceFirstChar { it.uppercaseChar() }.ifBlank { "Unknown type" }
        Text(listOf(networkLabel(device.network), type, status).joinToString(" · "),
            style = MaterialTheme.typography.bodyMedium)
        if (device.fingerprint.isNotBlank()) {
            Text("Certificate fingerprint", style = MaterialTheme.typography.labelMedium)
            SelectionContainer { Text(device.fingerprint, style = MaterialTheme.typography.bodySmall) }
        }
        if (device.trusted || device.markedSelf) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically) {
                Text("This device is mine")
                Switch(checked = device.markedSelf, enabled = !working,
                    modifier = Modifier.semantics { contentDescription = "This device is mine" },
                    onCheckedChange = { mine ->
                        act { onChangeOwner(mine) }
                    })
            }
        }
        if (!kde) LocalSendVerificationAction(onVerify)
        if (kde && device.trusted) TextButton(onClick = { confirmUnpair = true }, enabled = !working) { Text("Unpair") }
        error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
    }
    if (confirmUnpair) AlertDialog(
        onDismissRequest = { confirmUnpair = false },
        title = { Text("Unpair device?") },
        text = { Text(device.name) },
        confirmButton = {
            TextButton(onClick = {
                confirmUnpair = false
                act {
                    api.client.call("nearby.contact_unpair", buildJsonObject {
                        put("conversation_id", device.conversationId)
                        put("profile_id", profileId)
                        put("identity_id", device.identityId)
                        put("fingerprint", device.fingerprint)
                    })
                    onChanged()
                }
            }) { Text("Unpair") }
        },
        dismissButton = { TextButton(onClick = { confirmUnpair = false }) { Text("Cancel") } },
    )
}
