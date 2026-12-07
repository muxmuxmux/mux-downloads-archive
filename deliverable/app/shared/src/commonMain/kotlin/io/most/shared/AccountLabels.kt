package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState

// Which account a conversation is on, shown only when the user has several accounts on one network
// (views.md "Network branding").

/** The logged-in accounts, provided at the app root so rows and headers can name accounts. */
val LocalAccounts = compositionLocalOf { emptyList<Account>() }

/** Loads the accounts and keeps them current as accounts change. */
@Composable
fun rememberAccounts(api: Api): List<Account> {
    val accounts by produceState(emptyList<Account>(), api) {
        suspend fun load() {
            value = try { api.accounts() } catch (e: Exception) { e.rethrowCancellation(); value }
        }
        load()
        api.client.events.collect { if (it.type() in setOf("account.changed", "core.ready", "archive.current.changed")) load() }
    }
    return accounts
}

/** A short form of an account's name: "+1 613…", "nadja@…", or the first characters of a name. */
fun shortAccountName(a: Account): String {
    val name = a.remoteName.ifBlank { a.id.substringAfter(':') }
    return when {
        '@' in name -> name.substringBefore('@') + "@…"
        name.length > 9 -> name.take(7).trimEnd() + "…"
        else -> name
    }
}

/** The short label of an account, or null when it is the only account on its network. */
fun accountLabel(accounts: List<Account>, accountId: String): String? {
    val a = accounts.firstOrNull { it.id == accountId } ?: return null
    if (accounts.count { it.network == a.network } < 2) return null
    return shortAccountName(a)
}

/** "WhatsApp" or, with several WhatsApp accounts, "WhatsApp · +1 613…". */
fun networkWithAccount(accounts: List<Account>, network: String, accountId: String): String =
    networkLabel(network) + (accountLabel(accounts, accountId)?.let { " · $it" } ?: "")
