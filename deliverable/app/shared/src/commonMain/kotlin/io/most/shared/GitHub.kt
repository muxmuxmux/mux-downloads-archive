package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

// GitHub threads in the app (github.md): the thread header's state chips and menu, each comment's
// bubble with its markdown, reactions and actions, and the repository channels of the rail.

/** A GitHub thread's header state (core: api.GitHubThread). */
@Serializable
data class GitHubThread(
    val repo: String = "",
    val number: Int = 0,
    val type: String = "",
    val title: String = "",
    val htmlUrl: String = "",
    val state: String = "",
    val ci: String = "",
    val reason: String = "",
    val reasonLabel: String = "",
    val unread: Boolean = false,
    val done: Boolean = false,
)

/** One repository seen on a GitHub account (core: store.RepoInfo). */
@Serializable
data class RepoInfo(
    val accountId: String = "",
    val repo: String = "",
    val owner: String = "",
    val name: String = "",
    val key: String = "",
    val threads: Int = 0,
    val unreadThreads: Int = 0,
    val lastActivityTs: Long = 0,
)

/** A github item's payload (core: sources/github.Payload). */
@Serializable
data class GitHubPayload(
    val type: String = "",
    val threadType: String = "",
    val repo: String = "",
    val number: Int = 0,
    val body: String = "",
    val author: String = "",
    val htmlUrl: String = "",
    val reviewState: String = "",
    val path: String = "",
    val line: Int = 0,
    val diffHunk: String = "",
    val reactions: Map<String, Int> = emptyMap(),
    val myReactions: Map<String, String> = emptyMap(),
)

fun Item.githubPayload(): GitHubPayload? =
    payload?.let { runCatching { MostJson.decodeFromJsonElement<GitHubPayload>(it) }.getOrNull() }

suspend fun Api.githubThread(conversationId: Long): GitHubThread =
    client.request("github.thread", buildJsonObject { put("conversation_id", conversationId) })

/** done, unsubscribe or refresh; only on the user's tap (github.md "Actions"). */
suspend fun Api.githubAction(conversationId: Long, action: String): GitHubThread =
    client.request("github.action", buildJsonObject { put("conversation_id", conversationId); put("action", action) })

suspend fun Api.githubReact(itemId: Long, reaction: String, on: Boolean) {
    client.call("github.react", buildJsonObject { put("item_id", itemId); put("reaction", reaction); put("on", on) })
}

suspend fun Api.githubRepos(accountId: String? = null, profileId: String? = null): List<RepoInfo> =
    client.request("github.repos", buildJsonObject {
        accountId?.let { put("account_id", it) }
        profileId?.let { put("profile_id", it) }
    })

/** Adds or removes a repository member ("owner/name" or "owner/ *") of a profile. */
suspend fun Api.setRepoMember(profileId: String, accountId: String, repo: String, member: Boolean) {
    client.call("profiles.set_repo_member", buildJsonObject {
        put("profile_id", profileId); put("account_id", accountId); put("repo", repo); put("member", member)
    })
}

/** Tells the core whether the app is on screen, which sets GitHub's poll cadence. */
suspend fun Api.appVisible(visible: Boolean) {
    client.call("app.visible", buildJsonObject { put("visible", visible) })
}

/** GitHub's eight reactions as the core names them, with the emoji shown for each. */
val GitHubReactions = listOf("+1" to "👍", "-1" to "👎", "laugh" to "😄", "hooray" to "🎉", "confused" to "😕",
    "heart" to "❤️", "rocket" to "🚀", "eyes" to "👀")

// ---- rail ----

/** One rail channel per GitHub account, like Gmail's (views.md "Channel rail"). */
fun githubRailChannels(accounts: List<Account>): List<RailChannel> {
    val gh = accounts.filter { it.network == "github" }.sortedBy { it.id }
    return gh.map {
        RailChannel("acct:${it.id}", "GitHub · " + it.loginId.ifBlank { it.id.substringAfter(':') }, "github", it.id,
            tag = if (gh.size > 1) railTag(it) else null)
    }
}

/** The parts of a repository key, repo:<account>/<owner>/<name>; name "*" is the whole organization. */
data class RepoKeyParts(val account: String, val owner: String, val name: String) {
    val isOrg: Boolean get() = name == "*"
    fun covers(repo: String): Boolean {
        val o = repo.substringBefore('/')
        return o.equals(owner, ignoreCase = true) && (isOrg || repo.substringAfter('/').equals(name, ignoreCase = true))
    }
}

fun parseRepoKey(key: String): RepoKeyParts? {
    if (!key.startsWith("repo:")) return null
    val rest = key.removePrefix("repo:")
    val name = rest.substringAfterLast('/')
    val owner = rest.substringBeforeLast('/').substringAfterLast('/')
    val account = rest.substringBeforeLast('/').substringBeforeLast('/')
    if (name.isBlank() || owner.isBlank() || account.isBlank() || '/' !in rest) return null
    return RepoKeyParts(account, owner, name)
}

/**
 * A GitHub rail channel from its key: an organization (repo:<account>/<owner>/ *), shown by the
 * owner's name, or a single repository (repo:<account>/<owner>/<name>), shown as "owner/name".
 */
fun repoRailChannel(key: String): RailChannel? {
    val k = parseRepoKey(key) ?: return null
    return if (k.isOrg) RailChannel(key, k.owner, "github", accountId = k.account, tag = k.owner.take(8).trimEnd(), repo = key)
    else RailChannel(key, "${k.owner}/${k.name}", "github", accountId = k.account, tag = k.name.take(8).trimEnd(), repo = key)
}

/** Whether a hub row is in an organization or repository channel. */
fun repoMatches(key: String, t: Thread): Boolean {
    val k = parseRepoKey(key) ?: return false
    return k.account in t.accountIds && t.githubRepos.any { k.covers(it) }
}

/**
 * The rail's channels with the GitHub organizations of the selected account listed under its
 * entry, and the selected organization's repositories under it (views.md "Channel rail"): the
 * organization is the unit, repositories the finer filter. Most recent first, at most 12 each.
 */
fun withRepoChannels(channels: List<RailChannel>, threads: List<Thread>, selected: RailChannel?): List<RailChannel> {
    val account = selected?.takeIf { it.network == "github" }?.accountId ?: return channels
    val recent = threads.filter { account in it.accountIds && it.githubRepos.isNotEmpty() }
        .sortedByDescending { it.lastActivityTs }.flatMap { it.githubRepos }.distinct()
    val owners = recent.map { it.substringBefore('/') }.distinctBy { it.lowercase() }.take(12)
    val openOwner = selected.repo?.let { parseRepoKey(it) }?.owner
    val entries = owners.flatMap { owner ->
        val org = listOfNotNull(repoRailChannel("repo:$account/$owner/*"))
        if (!owner.equals(openOwner, ignoreCase = true)) org
        else org + recent.filter { it.substringBefore('/').equals(owner, ignoreCase = true) }.take(12)
            .mapNotNull { repoRailChannel("repo:$account/$it") }
    }
    val at = channels.indexOfFirst { it.accountId == account && it.repo == null }
    if (at < 0) return channels
    return channels.take(at + 1) + entries + channels.drop(at + 1)
}

// ---- thread header ----

/** A small rounded label. */
@Composable
fun GitHubChip(text: String, color: Color? = null) {
    val bg = color?.copy(alpha = 0.18f) ?: MaterialTheme.colorScheme.surfaceVariant
    Box(Modifier.clip(RoundedCornerShape(6.dp)).background(bg).padding(horizontal = 6.dp, vertical = 1.dp)) {
        Text(text, fontSize = 11.sp, fontWeight = FontWeight.Medium, color = color ?: MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

private val Green = Color(0xFF2E9E50)
private val Purple = Color(0xFF8250DF)
private val Red = Color(0xFFCF3A3A)
private val Amber = Color(0xFFB7791F)

/** The thread's state, CI and reason chips (github.md "Rendering"). */
@Composable
fun GitHubStateChips(t: GitHubThread) {
    Row(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
        when (t.state) {
            "open" -> GitHubChip("Open", Green)
            "draft" -> GitHubChip("Draft")
            "merged" -> GitHubChip("Merged", Purple)
            "closed" -> GitHubChip("Closed", Red)
        }
        when (t.ci) {
            "success" -> GitHubChip("Checks passing", Green)
            "failure" -> GitHubChip("Checks failing", Red)
            "pending" -> GitHubChip("Checks running", Amber)
        }
        if (t.reasonLabel.isNotBlank()) GitHubChip(t.reasonLabel)
    }
}

/** Loads a GitHub conversation's header state, refreshed when the conversation changes. */
@Composable
fun rememberGitHubThread(api: Api, conv: Conversation?): GitHubThread? {
    var thread by remember(conv?.id) { mutableStateOf<GitHubThread?>(null) }
    LaunchedEffect(conv?.id, conv?.lastActivityTs, conv?.archived, conv?.title) {
        if (conv?.network == "github") thread = try { api.githubThread(conv.id) } catch (e: Exception) { e.rethrowCancellation(); thread }
    }
    return thread
}

/** The "⋯" menu of a GitHub thread: Done, Unsubscribe, Refresh and Open in browser (github.md "Actions"). */
@Composable
fun GitHubThreadMenu(api: Api, conv: Conversation?, thread: GitHubThread?, onLeave: () -> Unit, onError: (String?) -> Unit) {
    if (conv?.network != "github") return
    var open by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    fun run(action: String, leave: Boolean) {
        open = false
        scope.launch {
            try {
                api.githubAction(conv.id, action)
                onError(null)
                if (leave) onLeave()
            } catch (e: Exception) { e.rethrowCancellation(); onError(e.message) }
        }
    }
    Box {
        IconButton(onClick = { open = true }) { Icon(Glyphs.More, contentDescription = "GitHub actions", modifier = Modifier.size(22.dp)) }
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Check), text = { Text("Done") }, onClick = { run("done", leave = true) })
            DropdownMenuItem(leadingIcon = menuIcon(Glyphs.BellOff), text = { Text("Unsubscribe") }, onClick = { run("unsubscribe", leave = true) })
            DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Refresh), text = { Text("Refresh") }, onClick = { run("refresh", leave = false) })
            ThreadPinMenuItem(api, scope, conversationId = conv.id, dismiss = { open = false })
            thread?.htmlUrl?.takeIf { it.isNotBlank() }?.let { url ->
                DropdownMenuItem(leadingIcon = menuIcon(Glyphs.OpenExternal), text = { Text("Open in browser") }, onClick = { open = false; Links.tap(url) })
            }
        }
    }
}

// ---- bubbles ----

/**
 * One GitHub comment, review or opening post (github.md "Rendering"): the author, the markdown body,
 * the review decision or file path, and the reaction counts. Long-press opens Reply, React and
 * Open in browser.
 */
@Composable
internal fun GitHubBubble(
    api: Api, item: Item, onReply: (Item) -> Unit, onError: (String?) -> Unit = {},
    sender: SenderAvatar? = null, onOpenProfile: (Long) -> Unit = {},
) {
    val p = remember(item.id, item.payload) { item.githubPayload() } ?: GitHubPayload(body = item.summary)
    val event = githubRepoEvent(p.type)
    if (event != null) {
        GitHubRepoEventCard(item, p, event)
        return
    }
    val mine = item.fromMe
    val localPost = mine && "/local-comment/" in item.nativeId
    var menu by remember(item.id) { mutableStateOf(false) }
    var picking by remember(item.id) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    fun react(key: String, on: Boolean) {
        scope.launch {
            try { api.githubReact(item.id, key, on); onError(null) } catch (e: Exception) { e.rethrowCancellation(); onError(e.message) }
        }
    }
    val bubble: @Composable () -> Unit = {
        Column(
            Modifier.sizeIn(maxWidth = 380.dp).clip(RoundedCornerShape(14.dp))
                .combinedClickable(enabled = !localPost, onClick = {}, onLongClick = { menu = true })
                .background(if (mine) MaterialTheme.colorScheme.primaryContainer else MaterialTheme.colorScheme.surfaceVariant)
                .padding(horizontal = 10.dp, vertical = 6.dp),
            verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                when (p.type) {
                    "opening" -> GitHubChip(if (p.threadType == "pull") "Opened the pull request" else "Opened")
                    "review" -> GitHubChip(when (p.reviewState) {
                        "APPROVED" -> "Approved"
                        "CHANGES_REQUESTED" -> "Changes requested"
                        else -> "Commented"
                    }, when (p.reviewState) { "APPROVED" -> Green; "CHANGES_REQUESTED" -> Red; else -> null })
                }
                FriendlyTime(item.ts, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            if (p.type == "review_comment" && p.path.isNotBlank()) {
                Text(p.path + if (p.line > 0) ":${p.line}" else "", fontFamily = FontFamily.Monospace, fontSize = 11.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            if (p.body.isNotBlank()) MarkdownView(p.body, p.repo)
            if (localPost) {
                messageDeliveryLabel(item)?.let { MessageDeliveryText(it.text, it.tone) }
                if (item.sendStatus == "failed" && item.sendError.isNotBlank()) {
                    MessageDeliveryText(item.sendError, DeliveryTone.Error)
                }
                NativeSendRetry(api, item)
            }
            if (p.reactions.isNotEmpty()) {
                FlowRow(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                    for ((key, emoji) in GitHubReactions) {
                        val n = p.reactions[key] ?: continue
                        val own = key in p.myReactions
                        Box(Modifier.clip(RoundedCornerShape(10.dp))
                            .background(if (own) MaterialTheme.colorScheme.secondaryContainer else MaterialTheme.colorScheme.surface)
                            .clickable(enabled = p.type != "review") { react(key, !own) }
                            .padding(horizontal = 6.dp, vertical = 1.dp)) {
                            Text("$emoji $n", fontSize = 12.sp)
                        }
                    }
                }
            }
        }
        DropdownMenu(expanded = menu, onDismissRequest = { menu = false; picking = false }) {
            if (picking) {
                for ((key, emoji) in GitHubReactions) {
                    val own = key in p.myReactions
                    DropdownMenuItem(leadingIcon = menuCheck(own), text = { Text(if (own) "$emoji  (remove)" else emoji) },
                        onClick = { menu = false; picking = false; react(key, !own) })
                }
            } else {
                if (!localPost) DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Reply), text = { Text("Reply") }, onClick = { menu = false; onReply(item) })
                if (!localPost && p.type != "review") DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Smiley), text = { Text("React…") }, onClick = { picking = true })
                if (p.htmlUrl.isNotBlank()) DropdownMenuItem(leadingIcon = menuIcon(Glyphs.OpenExternal), text = { Text("Open in browser") }, onClick = { menu = false; Links.tap(p.htmlUrl) })
            }
        }
    }
    if (mine) {
        Column(Modifier.fillMaxWidth(), horizontalAlignment = Alignment.End) { bubble() }
    } else {
        val name = sender?.name.orEmpty().ifBlank { item.senderName.ifBlank { p.author.ifBlank { "Unknown sender" } } }
        val profile = sender?.personId?.takeIf { it > 0 }
        SenderAvatarRow(api, name, sender?.avatar.orEmpty(), onOpen = profile?.let { id -> { onOpenProfile(id) } }, content = bubble)
    }
}

/** Opens GitHub's device sign-in page in the system browser, where the user enters the code. */
@Composable
fun GitHubDeviceButton() {
    val uriHandler = androidx.compose.ui.platform.LocalUriHandler.current
    androidx.compose.material3.Button(onClick = { runCatching { uriHandler.openUri("https://github.com/login/device") } },
        modifier = Modifier.padding(bottom = 12.dp)) { Text("Open github.com/login/device") }
}

/** How a repository event item reads (github.md "Repository events"). */
data class GitHubRepoEvent(val label: String, val color: Color)

/** The card style of a repository event item type, or null for a thread item. */
fun githubRepoEvent(type: String): GitHubRepoEvent? = when (type) {
    "ci_failed" -> GitHubRepoEvent("CI failed", Red)
    "security_alert" -> GitHubRepoEvent("Security alert", Amber)
    "release" -> GitHubRepoEvent("Release", Purple)
    else -> null
}

/** A CI failure, security alert or release in a repository conversation, with its GitHub link. */
@Composable
private fun GitHubRepoEventCard(item: Item, p: GitHubPayload, event: GitHubRepoEvent) {
    Column(
        Modifier.sizeIn(maxWidth = 380.dp).clip(RoundedCornerShape(14.dp))
            .background(MaterialTheme.colorScheme.surfaceVariant)
            .padding(horizontal = 10.dp, vertical = 6.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            GitHubChip(event.label, event.color)
            FriendlyTime(item.ts, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        val body = p.body.ifBlank { item.summary }
        if (body.isNotBlank()) Text(body, style = MaterialTheme.typography.bodyMedium)
        if (p.htmlUrl.isNotBlank()) {
            Text("Open on GitHub", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.primary,
                modifier = Modifier.clickable { Links.tap(p.htmlUrl) }.padding(vertical = 2.dp))
        }
    }
}
