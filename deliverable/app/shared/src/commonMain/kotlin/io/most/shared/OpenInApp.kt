package io.most.shared

import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember

/** One conversation's Open in app link (views.md "Open in app"); the core builds [url], "" for none. */
data class OpenInAppSource(val network: String, val accountId: String = "", val lastActivityTs: Long = 0, val url: String = "")

/** One "Open in <Network>" entry of a header's "…" menu. */
data class OpenInAppEntry(val label: String, val network: String, val url: String)

/**
 * The Open in app entries of a header menu (views.md "Open in app"): one per network and account,
 * from its most recent conversation that has a link, most recent first. Conversations without a
 * link give none. When one network has entries for several accounts, each names its account with
 * [accountLabel].
 */
fun openInAppEntries(sources: List<OpenInAppSource>, accountLabel: (network: String, accountId: String) -> String? = { _, _ -> null }): List<OpenInAppEntry> {
    val picked = sources.filter { it.url.isNotBlank() }
        .groupBy { it.network to it.accountId }
        .map { (_, list) -> list.maxBy { it.lastActivityTs } }
        .sortedByDescending { it.lastActivityTs }
        .distinctBy { it.url }
    return picked.map { s ->
        val several = picked.count { it.network == s.network } > 1
        val account = if (several) accountLabel(s.network, s.accountId)?.takeIf { it.isNotBlank() } else null
        val label = if (s.network == PhoneSmsNetwork) "Open SMS app" else "Open in " + networkLabel(s.network)
        OpenInAppEntry(label + (account?.let { " · $it" } ?: ""), s.network, s.url)
    }
}

/** The Open in app entries of these conversations, from each one's link in the core's chat features. */
@Composable
fun rememberOpenInApp(api: Api, channels: List<PersonChannel>): List<OpenInAppEntry> {
    val accounts = LocalAccounts.current
    val sources by produceState(emptyList<OpenInAppSource>(), channels.map { it.id }) {
        value = channels.map { c ->
            val url = try { api.features(c.id).openUrl } catch (e: Exception) { e.rethrowCancellation(); "" }
            OpenInAppSource(c.network, c.accountId, c.lastActivityTs, url)
        }
    }
    return remember(sources, accounts) { openInAppEntries(sources) { _, id -> accountLabel(accounts, id) } }
}

/**
 * The "Open in <Network>" items of a header's "…" menu. [open] is the screen's
 * [rememberUrlOpener], so its "no app opens this link" note outlives the closed menu.
 */
@Composable
fun OpenInAppMenuItems(entries: List<OpenInAppEntry>, dismiss: () -> Unit, open: (String) -> Unit) {
    for (e in entries) {
        DropdownMenuItem(leadingIcon = menuIcon(Glyphs.OpenExternal), text = { Text(e.label) },
            onClick = { dismiss(); open(e.url) })
    }
}
