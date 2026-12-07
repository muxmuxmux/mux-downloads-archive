package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp

// The profile editor's Organizations section (views.md "Profile editor"): organization and repository members, and
// the organizations seen so far with "All of <owner>" first and their repositories collapsed under them.

/** The Organizations section, shown only when a GitHub account exists. */
fun LazyListScope.repoMemberItems(api: Api, p: Profile, accounts: List<Account>, act: (suspend () -> Unit) -> Unit,
    others: List<Profile> = emptyList(), words: ScopeWords = scopeWords(accounts)) {
    val github = accounts.filter { it.network == "github" }
    if (github.isEmpty()) return
    item(key = "repos-label") { SectionLabel("Organizations") }
    item(key = "repos") { RepoMembers(api, p, github, act, others, words) }
}

@Composable
private fun RepoMembers(api: Api, p: Profile, github: List<Account>, act: (suspend () -> Unit) -> Unit, others: List<Profile>, words: ScopeWords) {
    var query by remember { mutableStateOf("") }
    val seen by produceState(emptyList<RepoInfo>(), p.members) {
        value = try { api.githubRepos() } catch (e: Exception) { e.rethrowCancellation(); value }
    }
    fun accountName(id: String) = github.firstOrNull { it.id == id }?.let { "GitHub · " + it.loginId.ifBlank { shortAccountName(it) } } ?: id
    val members = p.repoMembers
    fun isMember(accountId: String, repo: String) = members.any { it.accountId == accountId && it.repo.equals(repo, ignoreCase = true) }
    fun set(accountId: String, repo: String, on: Boolean) = act { api.setRepoMember(p.id, accountId, repo, on) }
    // Overlaps with other profiles' scopes; the most specific scope wins (views.md "Profile editor").
    fun notes(accountId: String, repo: String) = scopeNotes(ProfileScope(accountId, repo), p, others, words)
    Column(Modifier.fillMaxWidth()) {
        for (m in members) {
            Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                Icon(Glyphs.Repo, contentDescription = null, modifier = Modifier.padding(end = 12.dp))
                Column(Modifier.weight(1f)) {
                    Text(if (m.repo.endsWith("/*")) "All of " + m.repo.removeSuffix("/*") else m.repo, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    if (github.size > 1) Text(accountName(m.accountId), style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                    ScopeNoteLines(notes(m.accountId, m.repo))
                }
                TextButton(onClick = { set(m.accountId, m.repo, false) }) { Text("Remove") }
            }
        }
        SharedSearchField(query, { query = it }, "Search repositories",
            modifier = Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 4.dp))
        val q = query.trim()
        val shown = seen.filter { q.isEmpty() || it.repo.contains(q, ignoreCase = true) }
        if (seen.isEmpty()) {
            Text("Repositories appear here once their threads sync.", style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(12.dp))
        }
        for ((accountId, repos) in shown.groupBy { it.accountId }) {
            if (github.size > 1) Text(accountName(accountId), style = MaterialTheme.typography.labelMedium,
                modifier = Modifier.padding(start = 12.dp, top = 8.dp))
            // Organizations first (github.md "Repositories"); a search that matches a repository
            // opens its organization.
            for (owner in repos.map { it.owner }.distinct()) {
                val ownRepos = repos.filter { it.owner == owner }
                val threads = ownRepos.sumOf { it.threads }
                var open by remember(accountId, owner) { mutableStateOf(false) }
                val expanded = open || (q.isNotEmpty() && !owner.contains(q, ignoreCase = true))
                RepoRow("All of $owner", accountId, "$owner/*", isMember(accountId, "$owner/*"), ::set,
                    note = "${ownRepos.size} ${if (ownRepos.size == 1) "repository" else "repositories"} · $threads ${if (threads == 1) "thread" else "threads"}",
                    icon = Glyphs.Org, expanded = expanded, onExpand = { open = !open }, scopeNotes = notes(accountId, "$owner/*"))
                if (expanded) for (r in ownRepos) {
                    RepoRow(r.name, accountId, r.repo, isMember(accountId, r.repo), ::set,
                        note = "${r.threads} ${if (r.threads == 1) "thread" else "threads"}", indent = true, scopeNotes = notes(accountId, r.repo))
                }
            }
        }
    }
}

@Composable
private fun RepoRow(label: String, accountId: String, repo: String, member: Boolean, set: (String, String, Boolean) -> Unit, note: String? = null,
    icon: androidx.compose.ui.graphics.vector.ImageVector = Glyphs.Repo, indent: Boolean = false, expanded: Boolean? = null, onExpand: () -> Unit = {},
    scopeNotes: List<ScopeNote> = emptyList()) {
    Row(Modifier.fillMaxWidth().clickable { set(accountId, repo, !member) }
        .padding(start = if (indent) 44.dp else 12.dp, end = 12.dp, top = 2.dp, bottom = 2.dp),
        verticalAlignment = Alignment.CenterVertically) {
        Icon(icon, contentDescription = null, modifier = Modifier.padding(end = 12.dp))
        Column(Modifier.weight(1f)) {
            Text(label, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (note != null) Text(note, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            ScopeNoteLines(scopeNotes)
        }
        if (expanded != null) {
            TextButton(onClick = onExpand) { Text(if (expanded) "▲" else "▼") }
        }
        Switch(checked = member, onCheckedChange = { set(accountId, repo, it) })
    }
}
