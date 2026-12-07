package io.most.shared

import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material3.FilterChip
import androidx.compose.material3.MaterialTheme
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

// People from GitHub (github.md "People from GitHub"): the account's people pass settings, and the
// profile's GitHub block (graph.md "GitHub").

@Serializable
data class GitHubPaceStatus(val resource: String = "", val perHour: Int = 0, val used: Int = 0, val allowance: Int = 0)

@Serializable
data class GitHubPeopleOrg(val login: String = "", val on: Boolean = true, val members: Int = 0, val note: String = "")

@Serializable
data class GitHubPeopleView(
    val enabled: Boolean = false,
    val every: String = "weekly",
    val includeMembers: Boolean = false,
    val running: Boolean = false,
    val step: String = "",
    val lastFinished: Long = 0,
    val people: Int = 0,
    val requests: Int = 0,
    val pace: List<GitHubPaceStatus> = emptyList(),
    val orgs: List<GitHubPeopleOrg> = emptyList(),
    val missingScopes: List<String> = emptyList(),
    val index: Int = 0,
    val total: Int = 0,
    val wait: String = "",
    val waitUntil: Long = 0,
    val current: List<String> = emptyList(),
    val last: List<String> = emptyList(),
)

private suspend fun Api.githubPeopleCall(method: String, accountId: String): GitHubPeopleView =
    client.request(method, buildJsonObject { put("account_id", accountId) })

suspend fun Api.githubPeople(accountId: String): GitHubPeopleView = githubPeopleCall("github.people", accountId)

suspend fun Api.setGitHubPeopleEvery(accountId: String, every: String): GitHubPeopleView =
    client.request("github.people.set", buildJsonObject { put("account_id", accountId); put("every", every) })

suspend fun Api.setGitHubPeopleInclude(accountId: String, on: Boolean): GitHubPeopleView =
    client.request("github.people.set", buildJsonObject { put("account_id", accountId); put("include_members", on) })

suspend fun Api.githubPeopleSyncNow(accountId: String): GitHubPeopleView = githubPeopleCall("github.people.sync_now", accountId)

suspend fun Api.setGitHubPeopleOrg(accountId: String, org: String, on: Boolean): GitHubPeopleView =
    client.request("github.people.org", buildJsonObject { put("account_id", accountId); put("org", org); put("on", on) })

suspend fun Api.forgetGitHubPeopleOrg(accountId: String, org: String): GitHubPeopleView =
    client.request("github.people.forget_org", buildJsonObject { put("account_id", accountId); put("org", org) })

/** The status line of the people pass (github.md "People settings"). */
fun githubPeopleStatus(v: GitHubPeopleView, now: Long = nowMillis()): String {
    if (!v.enabled) return "Waiting for Graph: turn on Graph and its GitHub people source to find the people you work with."
    val parts = mutableListOf<String>()
    val progress = if (v.total > 0) " ${minOf(v.index, v.total)} of ${v.total}" else ""
    when {
        // A pass that waits says why and for how long, so it never looks idle (github.md "Pacing").
        v.running && v.wait.isNotBlank() -> {
            val what = if (v.wait.startsWith("GitHub rate budget")) "Waiting for GitHub rate budget" else "Waiting: ${v.wait}"
            parts += if (v.waitUntil > now) "$what · next step in ${waitWords(v.waitUntil - now)}" else what
            if (v.step.isNotBlank()) parts += "${v.step}$progress"
        }
        v.running -> parts += "Syncing" + if (v.step.isNotBlank()) " (${v.step}$progress)" else ""
        v.lastFinished > 0 -> parts += "Last synced ${friendlyTime(v.lastFinished)}"
        else -> parts += "Not synced yet"
    }
    parts += "${v.people} ${if (v.people == 1) "person" else "people"}"
    v.pace.firstOrNull { it.resource == "core" }?.let { p ->
        if (p.allowance > 0) parts += "${p.used} of ${p.allowance} requests used this hour" else parts += "up to ${p.perHour} requests an hour"
    }
    return parts.joinToString(" · ")
}

/** "7m", "45s", "1h 5m": how long until the pass's next step. */
fun waitWords(ms: Long): String {
    val s = (ms + 999) / 1000
    return when {
        s >= 3600 -> "${s / 3600}h ${(s % 3600 + 59) / 60}m"
        s >= 60 -> "${(s + 59) / 60}m"
        else -> "${s}s"
    }
}

private val everyChoices = listOf("daily" to "Daily", "weekly" to "Weekly", "monthly" to "Monthly", "manual" to "Manual")

/** A GitHub account's People from GitHub block (login-and-health.md "Account settings"). */
@Composable
fun GitHubPeopleSection(api: Api, accountId: String) {
    var state by remember { mutableStateOf<GitHubPeopleView?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var details by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    fun update(call: suspend () -> GitHubPeopleView) {
        scope.launch {
            try {
                state = call(); error = null
            } catch (e: Exception) {
                e.rethrowCancellation(); error = e.message
            }
        }
    }
    LaunchedEffect(api, accountId) { update { api.githubPeople(accountId) } }
    Column(Modifier.fillMaxWidth()) {
        Text("People who took part in the same issues or pull requests as you.", style = MaterialTheme.typography.bodySmall)
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
        val s = state ?: run { Text("Loading…", style = MaterialTheme.typography.bodySmall); return@Column }
        Text(githubPeopleStatus(s), style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(top = 4.dp))
        // Details: what the running pass has done so far, why it waits, and the last pass's steps.
        TextButton(onClick = { details = !details }) { Text(if (details) "Hide details" else "Details") }
        if (details) {
            if (s.running && s.wait.isNotBlank()) Text("Waiting for: ${s.wait}", style = MaterialTheme.typography.bodySmall)
            if (s.current.isNotEmpty()) {
                Text("This pass", style = MaterialTheme.typography.labelMedium)
                for (line in s.current) Text(line, style = MaterialTheme.typography.bodySmall)
            }
            if (s.last.isNotEmpty()) {
                Text("Last pass", style = MaterialTheme.typography.labelMedium, modifier = Modifier.padding(top = 4.dp))
                for (line in s.last) Text(line, style = MaterialTheme.typography.bodySmall)
            }
            if (s.current.isEmpty() && s.last.isEmpty()) Text("No pass has run yet.", style = MaterialTheme.typography.bodySmall)
            TextButton(onClick = { update { api.githubPeople(accountId) } }) { Text("Refresh") }
        }
        Text("Sync people", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 8.dp))
        Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            for ((id, label) in everyChoices) {
                FilterChip(selected = s.every == id, onClick = { update { api.setGitHubPeopleEvery(accountId, id) } }, label = { Text(label) })
            }
        }
        TextButton(onClick = { update { api.githubPeopleSyncNow(accountId) } }, enabled = s.enabled) { Text("Sync now") }
    }
}

@Serializable
data class GitHubSocial(val provider: String = "", val url: String = "")

@Serializable
data class GitHubProfile(
    val login: String = "", val name: String = "", val company: String = "", val location: String = "", val blog: String = "",
    val bio: String = "", val twitter: String = "", val social: List<GitHubSocial> = emptyList(),
)

@Serializable
data class GitHubTogether(val repo: String = "", val line: String = "")

@Serializable
data class GitHubSection(
    val login: String = "", val name: String = "", val url: String = "", val profile: GitHubProfile? = null,
    val together: List<GitHubTogether> = emptyList(), val reviews: String = "", val groups: List<String> = emptyList(),
)

suspend fun Api.graphGitHub(personId: Long, profileId: String): List<GitHubSection> =
    client.request("graph.github", buildJsonObject { put("person_id", personId); put("profile_id", profileId) })

/** The profile rows a GitHub profile gives, each sourced "GitHub profile". */
fun githubProfileRows(p: GitHubProfile?): List<String> {
    if (p == null) return emptyList()
    return listOfNotNull(
        p.bio.ifBlank { null },
        p.company.ifBlank { null }?.let { "Works at $it" },
        p.location.ifBlank { null }?.let { "Lives in $it" },
        p.blog.ifBlank { null },
        p.twitter.ifBlank { null }?.let { "X: @$it" },
    ) + p.social.filter { it.url.isNotBlank() && !it.url.contains("twitter.com") && !it.url.contains("x.com") }.map { it.url }
}

/** The profile's GitHub block (graph.md "GitHub"), in About; absent while Graph or its source is off. */
@Composable
fun GraphGitHub(api: Api, personId: Long, profileId: String) {
    val on = LocalGraph.current?.state == "on"
    var sections by remember(personId, profileId) { mutableStateOf<List<GitHubSection>>(emptyList()) }
    var all by remember { mutableStateOf(false) }
    LaunchedEffect(personId, profileId, on) {
        sections = if (on) runCatching { api.graphGitHub(personId, profileId) }.getOrDefault(emptyList()) else emptyList()
    }
    for (s in sections) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp)) {
            Text("GitHub", style = MaterialTheme.typography.titleSmall)
            TextButton(onClick = { Links.tap(s.url) }) {
                Text(s.login + if (s.name.isNotBlank() && s.name != s.login) " · ${s.name}" else "")
            }
            if (s.together.isNotEmpty()) {
                Text("Together", style = MaterialTheme.typography.labelMedium)
                for (t in if (all) s.together else s.together.take(5)) Text(t.line, style = MaterialTheme.typography.bodyMedium)
                if (s.together.size > 5) TextButton(onClick = { all = !all }) { Text(if (all) "Show fewer" else "See all ${s.together.size}") }
            }
            if (s.reviews.isNotBlank()) Text(s.reviews, style = MaterialTheme.typography.bodyMedium)
            for (g in s.groups) Text(g, style = MaterialTheme.typography.bodyMedium)
            for (row in githubProfileRows(s.profile)) {
                Column(Modifier.padding(top = 2.dp)) {
                    Text(row, style = MaterialTheme.typography.bodyMedium)
                    Text("GitHub profile", style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
        }
    }
}
