package io.most.shared

import kotlinx.serialization.Serializable

/**
 * Accounts that need attention (login-and-health.md "Needs attention"). The core decides it, one
 * rule for the hub's "…" dot and the Accounts page alike, and sends it with each account; the app
 * only shows it.
 */
@Serializable
data class AccountAttention(
    /** Reason code, such as logged_out, contacts_off, or gphotos_sign_in. */
    val reason: String = "",
    /** A few words for the account's row: "Logged out by the network", "Not connected for 2 h". */
    val text: String = "",
    /** The applicable recovery action, or empty when none is offered. */
    val fix: String = "",
)

// A paired core can still send an import recovery action in its account response.
internal fun AccountAttention.isProviderImportAttention(): Boolean = fix == "account_export"

private fun Account.healthAttention(): AccountAttention? = attention?.takeUnless { it.isProviderImportAttention() }

/** Whether the account needs the user. */
fun accountFailing(acc: Account): Boolean = acc.healthAttention() != null

/** How many accounts need the user: the hub's Accounts badge and the Accounts page's red rows. */
fun failingAccountCount(accounts: List<Account>): Int = accounts.count(::accountFailing)

/**
 * An account's badge on the Accounts page. Red exactly when the core says it needs attention, with
 * its words; a red state the core does not count (a network installed with no login) shows grey.
 */
fun accountHealth(acc: Account): Health {
    acc.healthAttention()?.let { return Health(HealthLevel.Bad, it.text.ifBlank { healthOf(acc.state).label }, relogin = it.fix == "relogin") }
    val h = healthOf(acc.state)
    return if (h.level == HealthLevel.Bad) h.copy(level = HealthLevel.Unknown, relogin = false) else h
}

/** The label of an attention's fix button, or null when it has none. */
fun attentionFixLabel(fix: String): String? = when (fix) {
    "relogin" -> "Log in again"
    "reconnect" -> "Reconnect"
    "contacts" -> "Use phone contacts"
    "contacts_sync" -> "Retry sync"
    "gphotos_sign_in" -> "Sign in again"
    else -> null
}

/** Opens the export in Takeout. */
fun openTakeoutExport(export: GPhotosExport) {
    GPhotosHook.openExport?.invoke(export.links, export.id)
}

/** The dot on the hub's "…" button (views.md "Top bar"). */
enum class OverflowDot { None, Suggestions, Failing }

/** Red for failing accounts wins over the green dot of open merge suggestions. */
fun overflowDot(failingAccounts: Int, suggestionCount: Int): OverflowDot = when {
    failingAccounts > 0 -> OverflowDot.Failing
    suggestionCount > 0 -> OverflowDot.Suggestions
    else -> OverflowDot.None
}

/** Events after which the hub reads the accounts again, for their attention. */
val AccountListEvents = setOf("account.changed", "account.removed", "gphotos.changed", "core.ready")
