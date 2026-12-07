package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

/** A Discord guild one of a thread's conversations belongs to (chat-networks.md "Discord"). */
@Serializable
data class ThreadSpace(val accountId: String = "", val id: String = "", val name: String = "")

/** One space of an account (a Discord guild) and whether most bridges it. */
@Serializable
data class AccountSpace(val id: String = "", val name: String = "", val bridged: Boolean = false)

@Serializable
data class AccountSpaces(val spaces: List<AccountSpace> = emptyList(), val applies: String = "")

suspend fun Api.accountSpaces(accountId: String): AccountSpaces =
    client.request("account.spaces", buildJsonObject { put("account_id", accountId) })

suspend fun Api.setAccountSpace(accountId: String, spaceId: String, bridged: Boolean): AccountSpaces =
    client.request("account.set_space", buildJsonObject {
        put("account_id", accountId); put("space_id", spaceId); put("bridged", bridged)
    })

/** The hub filter key of a guild on an account, as the core builds it. */
fun spaceKey(accountId: String, spaceId: String): String = "space:$accountId/$spaceId"

/** A guild rail channel from its key; the name comes from the threads when known. */
fun spaceRailChannel(key: String, name: String = ""): RailChannel? {
    if (!key.startsWith("space:")) return null
    val rest = key.removePrefix("space:")
    val account = rest.substringBeforeLast('/', "")
    val space = rest.substringAfterLast('/', "")
    if (account.isBlank() || space.isBlank()) return null
    val label = name.ifBlank { "Discord server" }
    return RailChannel(key, label, "discord", accountId = account, tag = label.take(8).trimEnd(), space = key)
}

/** A guild channel named by its guild, for one remembered from its key alone; others as they are. */
fun withSpaceName(c: RailChannel, threads: List<Thread>): RailChannel {
    val key = c.space ?: return c
    val name = threads.firstNotNullOfOrNull { t -> t.spaces.firstOrNull { spaceKey(it.accountId, it.id) == key }?.name }
    return if (name.isNullOrBlank() || name == c.label) c else c.copy(label = name)
}

/**
 * The rail's channels with the bridged guilds of the selected Discord account listed under its
 * entry (views.md "Channel rail"), like GitHub's organizations: while Discord, one of its accounts
 * or one of its guilds is selected. Most recently active first, at most 12.
 */
fun withSpaceChannels(channels: List<RailChannel>, threads: List<Thread>, selected: RailChannel?): List<RailChannel> {
    if (selected?.network != "discord") return channels
    val account = selected.accountId
    val anchor = channels.indexOfFirst {
        it.network == "discord" && it.space == null && (it.accountId == null || account == null || it.accountId == account)
    }
    if (anchor < 0) return channels
    // The anchor's account when it is one account's entry; with one account, every guild.
    val anchorAccount = channels[anchor].accountId
    val spaces = threads.filter { it.spaces.isNotEmpty() }.sortedByDescending { it.lastActivityTs }
        .flatMap { it.spaces }.filter { anchorAccount == null || it.accountId == anchorAccount }
        .distinctBy { spaceKey(it.accountId, it.id) }.take(12)
    if (spaces.isEmpty()) return channels
    val entries = spaces.mapNotNull { spaceRailChannel(spaceKey(it.accountId, it.id), it.name) }
    return channels.take(anchor + 1) + entries + channels.drop(anchor + 1)
}

/**
 * A Discord account's guilds, each with a switch that bridges it (login-and-health.md "Account
 * settings"). A change applies when the account next connects, so the section offers one
 * Reconnect now after any number of changes.
 */
@Composable
fun DiscordServersSection(api: Api, accountId: String) {
    var spaces by remember { mutableStateOf<List<AccountSpace>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var changed by remember { mutableStateOf(false) }
    var reconnecting by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api, accountId) {
        try {
            spaces = api.accountSpaces(accountId).spaces
            error = null
        } catch (e: Exception) {
            e.rethrowCancellation(); error = e.message
        }
    }
    Column(Modifier.fillMaxWidth()) {
        Text("Servers are not bridged until you turn them on. Each bridged server's channels start muted.",
            style = MaterialTheme.typography.bodySmall)
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
        val list = spaces
        when {
            list == null && error == null -> Text("Loading…", style = MaterialTheme.typography.bodySmall)
            list != null && list.isEmpty() -> Text("This account is in no servers.", style = MaterialTheme.typography.bodySmall)
        }
        for (s in list.orEmpty()) {
            Row(Modifier.fillMaxWidth().padding(vertical = 2.dp), verticalAlignment = Alignment.CenterVertically) {
                Text(s.name.ifBlank { s.id }, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                Switch(checked = s.bridged, onCheckedChange = { on ->
                    scope.launch {
                        try {
                            spaces = api.setAccountSpace(accountId, s.id, on).spaces
                            changed = true
                            error = null
                        } catch (e: Exception) {
                            e.rethrowCancellation(); error = e.message
                        }
                    }
                })
            }
        }
        if (changed) {
            Text("Changes apply when Discord next connects.", style = MaterialTheme.typography.bodySmall)
            OutlinedButton(enabled = !reconnecting, onClick = {
                reconnecting = true
                scope.launch {
                    try {
                        api.reconnectAccount(accountId)
                        changed = false
                        error = null
                    } catch (e: Exception) {
                        e.rethrowCancellation(); error = e.message
                    } finally {
                        reconnecting = false
                    }
                }
            }, modifier = Modifier.fillMaxWidth()) { Text("Reconnect now") }
        }
    }
}
