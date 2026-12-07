package io.most.shared

import kotlinx.coroutines.flow.MutableStateFlow

/** Optional local sources registered by the platform host. */
object SystemSourcesHook {
    val states = MutableStateFlow<Map<String, String>>(emptyMap())
    var sync: ((String) -> Unit)? = null
    var stop: (suspend (String) -> Unit)? = null
    var openMessages: (() -> Unit)? = null
}

internal const val MacMessagesNetwork = "imessage"

internal fun systemSourceSummary(network: String, state: String): String = when (state) {
    "ready" -> "Synced from this Mac"
    "limited", "limited_catching_up" -> "Allow full Photos access in System Settings to browse the library"
    "catching_up" -> "Importing history"
    "denied" -> if (network == MacMessagesNetwork) "Full Disk Access needed"
        else "Allow access in System Settings → Privacy & Security, then retry"
    "messages_missing" -> "Set up Apple Messages on this Mac"
    "stopped" -> "Sync is off"
    "restricted" -> "macOS restricts access to this source"
    "permission_error" -> "macOS could not complete the permission request. Select this source to retry"
    "core_unavailable" -> "Waiting for the local Core. Select this source to retry"
    "needs_access" -> "Select this source to request access"
    "waiting" -> "Waiting for system permission"
    "syncing" -> "Checking access and reading this Mac…"
    else -> "Could not read this source. Retry"
}

internal val nativeMacNetworks = setOf("maccontacts", "maccalendar", MacMessagesNetwork, "macphotos")

private const val SetupAccountPrefix = "mac-source:"

internal const val MacMessagesAccessInstructions =
    "Allow mux in System Settings → Privacy & Security → Full Disk Access. Reopen mux if macOS asks."

internal fun setupAccountId(network: String): String = SetupAccountPrefix + network

internal fun setupSourceFromAccountId(id: String): String? =
    id.takeIf { it.startsWith(SetupAccountPrefix) }?.removePrefix(SetupAccountPrefix)

internal fun accountsWithNativeSetup(accounts: List<Account>, states: Map<String, String>): List<Account> =
    accounts + states.keys.filter { network -> accounts.none { it.network == network && it.state != "UNCONFIGURED" } }
        .map { network ->
            Account(id = setupAccountId(network), network = network, remoteName = accountNetworkLabel(network))
        }

internal fun systemSourceBusy(state: String): Boolean = state == "waiting" || state == "syncing"
