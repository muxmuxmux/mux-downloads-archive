package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.serialization.Serializable

// The mux assistant's read-only profile and the separate Settings → Mux AI controls (mux-ai.md).

internal enum class MuxAIProfileSection(val title: String) {
    Conversation("Conversation"),
    Rules("Rules"),
    Scheduled("Scheduled"),
}

internal fun muxAIProfileSections(hasConversation: Boolean, hasRules: Boolean, hasFollowups: Boolean) =
    buildList {
        if (hasConversation) add(MuxAIProfileSection.Conversation)
        if (hasRules) add(MuxAIProfileSection.Rules)
        if (hasFollowups) add(MuxAIProfileSection.Scheduled)
    }

/** The header's line under the name: the selected account and its model, or what is missing. */
fun muxAIProfileSubtitle(ps: MuxAIProviders?): String {
    if (ps == null) return ""
    if (ps.providers.isEmpty()) return "No account yet"
    val p = ps.current ?: return "Choose an account"
    val name = muxAIAccountName(p)
    if (!p.ready) return "$name · Sign in again"
    return listOf(name, ps.selected.model.ifBlank { p.model }).filter { it.isNotBlank() }.joinToString(" · ")
}

/** The mux chat's totals (core-api.md "muxai.usage"). */
@Serializable
data class MuxAIStats(
    val conversationId: Long = 0,
    val replies: Int = 0,
    val modelCalls: Int = 0,
    val inputTokens: Long = 0,
    val outputTokens: Long = 0,
    val totalTokens: Long = 0,
    val cachedTokens: Long = 0,
    val reasoningTokens: Long = 0,
    val summaries: Int = 0,
    /** The latest valid summary's time in milliseconds, 0 when there is none. */
    val lastSummaryTs: Long = 0,
    val messagesAfterSummary: Int = 0,
)

suspend fun Api.muxAIUsage(): MuxAIStats = client.request("muxai.usage")

private fun muxAICount(n: Int, one: String, many: String): String = "${muxAITokens(n.toLong())} ${if (n == 1) one else many}"

/** The Conversation section's usage lines: replies, then the reported tokens. */
fun muxAIUsageLines(s: MuxAIStats): List<String> = buildList {
    if (s.replies == 0 && s.modelCalls == 0) {
        add("No replies yet")
        return@buildList
    }
    add(muxAICount(s.replies, "reply", "replies"))
    if (s.modelCalls == 0) {
        add("Usage not reported")
    } else {
        val total = if (s.totalTokens > 0) s.totalTokens else s.inputTokens + s.outputTokens
        add("Tokens: ${muxAITokens(s.inputTokens)} in · ${muxAITokens(s.outputTokens)} out · ${muxAITokens(total)} total")
        if (s.cachedTokens > 0) add("Cached input: ${muxAITokens(s.cachedTokens)} tokens")
        if (s.reasoningTokens > 0) add("Reasoning: ${muxAITokens(s.reasoningTokens)} tokens")
    }
}

/** The Conversation section's context line; [time] formats the summary's time. */
fun muxAIContextLine(s: MuxAIStats, time: (Long) -> String): String {
    val messages = muxAICount(s.messagesAfterSummary, "message", "messages")
    return if (s.summaries == 0 || s.lastSummaryTs <= 0) "Nothing summarized yet · $messages"
    else "Last summarized ${time(s.lastSummaryTs)} · $messages since"
}

/** The one row a mux account's settings page shows in place of the assistant's settings. */
data class MuxAIAssistantRow(val title: String, val summary: String, val target: Screen)

/** The mux account's link to Settings → Mux AI. */
fun muxAIAssistantSettingsRow(network: String): MuxAIAssistantRow? =
    if (network == MuxAINetwork) MuxAIAssistantRow("mux assistant", "Accounts, models, approvals and rules", settingsRouteScreen("mux-ai"))
    else null

/** Whether the chat header opens the mux profile; checked before any person or thread profile. */
internal fun Conversation.opensMuxProfile(): Boolean = network == MuxAINetwork

/**
 * The mux assistant's avatar: the mux conversation's [avatarUri] through the regular avatar, which
 * draws the letter while there is none. [badge] adds the network mark, as in chat headers; the
 * profile header has none, like a contact profile's. The one place to change its source.
 */
@Composable
fun MuxAssistantAvatar(api: Api?, avatarUri: String = "", size: Int = 44, badge: Boolean = true) {
    Avatar(MuxAIName, if (badge) MuxAINetwork else "", avatarUri, api, size = size)
}

/** The assistant's profile, with usage and any existing rules and follow-ups. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun MuxAssistantProfileScreen(
    api: Api,
    onBack: () -> Unit,
    onConfiguration: () -> Unit,
    onVoiceClone: () -> Unit,
) {
    var providers by remember(api) { mutableStateOf<MuxAIProviders?>(null) }
    var avatar by remember(api) { mutableStateOf("") }
    var stats by remember(api) { mutableStateOf<MuxAIStats?>(null) }
    var infoError by remember(api) { mutableStateOf(false) }
    val profileId = LocalProfiles.current?.scopeId
    var rules by remember(api, profileId) { mutableStateOf<List<MuxAIRule>>(emptyList()) }
    var followups by remember(api, profileId) { mutableStateOf<MuxAIFollowupList?>(null) }
    var rulesPaused by remember(api, profileId) { mutableStateOf(false) }
    var rulesError by remember(api, profileId) { mutableStateOf(false) }
    var followupsError by remember(api, profileId) { mutableStateOf(false) }
    val accounts = LocalAccounts.current

    LaunchedEffect(api) {
        suspend fun loadInfo() {
            infoError = false
            try {
                providers = api.muxAIProviders()
                val usage = api.muxAIUsage()
                stats = usage
                avatar = if (usage.conversationId > 0) api.conversation(usage.conversationId)?.avatar.orEmpty() else ""
            } catch (e: Exception) {
                e.rethrowCancellation()
                infoError = true
            }
        }
        loadInfo()
        api.client.events.collect { evt ->
            when (evt.type()) {
                "network.changed", "account.changed", "muxai.chatgpt.changed", "core.ready", "muxai.turn" -> loadInfo()
                "item.added", "item.changed" -> if (evt.long("conversation_id") == stats?.conversationId) loadInfo()
            }
        }
    }
    LaunchedEffect(api, profileId) {
        suspend fun loadRules() {
            try {
                rules = api.muxAIRules(profileId)
                rulesPaused = api.muxAIRulesPaused(profileId)
                rulesError = false
            } catch (e: Exception) {
                e.rethrowCancellation()
                rulesError = true
            }
        }
        suspend fun loadFollowups() {
            try {
                followups = api.muxAIFollowups(profileId)
                followupsError = false
            } catch (e: Exception) {
                e.rethrowCancellation()
                followupsError = true
            }
        }
        loadRules()
        loadFollowups()
        api.client.events.collect { evt ->
            when (evt.type()) {
                "muxai.rule_group" -> loadRules()
                "muxai.followups.changed" -> loadFollowups()
            }
        }
    }
    Scaffold(topBar = {
        TopAppBar(
            title = { Text("mux assistant") },
            navigationIcon = { BackIconButton(onBack) },
            actions = {
                var menuOpen by remember { mutableStateOf(false) }
                Box {
                    IconButton(onClick = { menuOpen = true }) {
                        Icon(Glyphs.More, contentDescription = "More", modifier = Modifier.size(22.dp))
                    }
                    DropdownMenu(expanded = menuOpen, onDismissRequest = { menuOpen = false }) {
                        MenuItem("Configuration", MenuGlyphs.Settings, onClick = { menuOpen = false; onConfiguration() })
                        if (VoiceCloning.engine.available) {
                            MenuItem(ProfileAction.VoiceClone.label, Glyphs.Talk, onClick = { menuOpen = false; onVoiceClone() })
                        }
                    }
                }
            },
        )
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize().verticalScroll(rememberScrollState()),
            horizontalAlignment = Alignment.CenterHorizontally) {
            Column(Modifier.widthIn(max = 720.dp).fillMaxWidth()) {
                MuxAIProfileHeader(api, avatar, muxAIProfileSubtitle(providers))
                if (infoError || rulesError || followupsError) {
                    Text("Couldn’t load some profile details.", color = MaterialTheme.colorScheme.error,
                        modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
                }
                val usage = stats
                val schedule = followups
                for (section in muxAIProfileSections(usage?.conversationId?.let { it > 0 } == true,
                    rules.isNotEmpty(), !schedule?.followups.isNullOrEmpty())) {
                    MuxAISectionCard(section.title) {
                        when (section) {
                            MuxAIProfileSection.Conversation -> if (usage != null) {
                                ProfileSubheading("Usage")
                                for (line in muxAIUsageLines(usage)) MuxAIProfileLine(line)
                                ProfileSubheading("Context")
                                MuxAIProfileLine(muxAIContextLine(usage) { friendlyTime(it) })
                            }
                            MuxAIProfileSection.Rules -> {
                                for (rule in rules) {
                                    val accountName: (String) -> String = { id -> accountLabel(accounts, id) ?: id }
                                    val trigger = muxAIRuleTrigger(rule.spec, accountName)
                                    val action = muxAIRuleAction(rule.spec, accountName)
                                    val display = rule.display.ifBlank { rule.state }
                                    val state = muxAIRuleStateLabel(if (rulesPaused && display == "enabled") "paused" else display)
                                    MuxAIProfileSummary(trigger, "$action · $state")
                                }
                            }
                            MuxAIProfileSection.Scheduled -> if (schedule != null) {
                                for (followup in schedule.followups) {
                                    val whenLine = muxAIFollowupWhen(followup, schedule.nowLocal, schedule.zone)
                                    val detail = listOfNotNull(whenLine, muxAIFollowupRepeatLine(followup)).joinToString(" · ")
                                    MuxAIProfileSummary(followup.instruction, detail)
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

/** Accounts, permissions and operational controls live in Settings → Mux AI. */
@Composable
internal fun MuxAIConfiguration(api: Api) {
    val profileId = LocalProfiles.current?.scopeId
    var providers by remember(api) { mutableStateOf<MuxAIProviders?>(null) }
    LaunchedEffect(api) {
        try { providers = api.muxAIProviders() } catch (e: Exception) { e.rethrowCancellation() }
    }
    MuxAISectionCard("Accounts and models") { MuxAISettingsSection(api, onChanged = { providers = it }) }
    MuxAISectionCard("Approvals") { AssistantApprovalSettings(api) }
    MuxAISectionCard("Rules") { MuxAIRulesPanel(api, profileId, titled = false) }
    MuxAISectionCard("Scheduled") { MuxAIScheduledPanel(api, profileId) }
    MuxAISectionCard("Background AI") { MuxAIBackgroundPanel(api, providers) }
    MuxAISectionCard("Phone and Mac tools") {
        MuxAIProfileNote("Device tools are available in chat turns where you ask for a device action. " +
            "The Phone tools group in Approvals controls whether they ask.")
    }
}

@Composable
private fun MuxAIProfileSummary(title: String, detail: String) {
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp)) {
        Text(title, style = MaterialTheme.typography.bodyMedium, maxLines = 2, overflow = TextOverflow.Ellipsis)
        if (detail.isNotBlank()) Text(detail, style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 2, overflow = TextOverflow.Ellipsis)
    }
}

/** The header, like a contact profile's: picture, name and the selected account and model. */
@Composable
private fun MuxAIProfileHeader(api: Api, avatar: String, subtitle: String) {
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp), horizontalAlignment = Alignment.CenterHorizontally) {
        MuxAssistantAvatar(api, avatar, size = 88, badge = false)
        Spacer(Modifier.height(10.dp))
        Text(MuxAIName, style = MaterialTheme.typography.headlineSmall)
        if (subtitle.isNotBlank()) {
            Text(subtitle, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(top = 2.dp))
        }
        Spacer(Modifier.height(14.dp))
    }
}

/** One titled, collapsible section card, drawn like the contact profile's. */
@Composable
private fun MuxAISectionCard(title: String, content: @Composable () -> Unit) {
    var collapsed by rememberSaveable(title) { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth().padding(horizontal = 12.dp).padding(bottom = 12.dp)
        .clip(RoundedCornerShape(16.dp)).background(MaterialTheme.colorScheme.surfaceContainerLow)) {
        Row(Modifier.fillMaxWidth().clickable(onClickLabel = if (collapsed) "Expand" else "Collapse") { collapsed = !collapsed }
            .padding(start = 16.dp, end = 8.dp, top = 6.dp, bottom = 6.dp), verticalAlignment = Alignment.CenterVertically) {
            Text(title, style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.SemiBold,
                modifier = Modifier.weight(1f).padding(vertical = 8.dp))
            Icon(Glyphs.ArrowDown, contentDescription = null, tint = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(8.dp).size(18.dp).rotate(if (collapsed) 0f else 180f))
        }
        if (!collapsed) Column(Modifier.fillMaxWidth().padding(bottom = 8.dp)) { content() }
    }
}

@Composable
private fun MuxAIProfileLine(text: String) {
    Text(text, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(horizontal = 16.dp, vertical = 2.dp))
}

@Composable
private fun MuxAIProfileNote(text: String) {
    Text(text, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
}

/** The mux assistant's own person, which People and contact search can find (mux-ai.md "Profile"). */
fun isMuxAssistantPerson(p: PersonDetail): Boolean = p.identities.any { it.network == MuxAINetwork }
