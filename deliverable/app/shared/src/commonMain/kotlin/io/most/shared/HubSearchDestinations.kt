package io.most.shared

internal data class HubSearchDestination(
    val key: String,
    val label: String,
    val subtitle: String,
    val target: SettingsTarget,
    val section: SettingsSection? = null,
    val accountNetwork: String? = null,
)

private data class DestinationMatch(val destination: HubSearchDestination, val rank: Int)

private val destinationWords = Regex("[^\\p{L}\\p{N}]+")

private fun matchDestination(query: String, words: List<String>, label: String): Int? {
    val text = label.trim().lowercase()
    if (text == query) return 0
    if (query.length < 3) return null
    if (text.startsWith(query)) return 1
    val labelWords = text.split(destinationWords)
    return 2.takeIf { words.isNotEmpty() && words.all { word -> labelWords.any { it.startsWith(word) } } }
}

/** Match each destination by its own label and search keywords. */
internal fun hubSearchDestinations(
    query: String, accounts: List<Account>, profileId: String?, customProfiles: List<Profile>?,
): List<HubSearchDestination> {
    val q = query.trim().lowercase()
    if (q.isEmpty() || q == "me" || q == "you") return emptyList()
    val words = q.split(destinationWords).filter { it.isNotEmpty() }
    if (words.isEmpty()) return emptyList()

    val matches = buildList {
        val home = HubSearchDestination("settings-home", "Settings", "", SettingsTarget.Open(Screen.Settings))
        val homeRank = matchDestination(q, words, home.label) ?: matchDestination(q, words, "preferences")
        if (homeRank != null) add(DestinationMatch(home, homeRank))
        for (item in SettingsItems) {
            val rank = matchDestination(q, words, item.label)
                ?: 3.takeIf { item.keywords.any { matchDestination(q, words, it) != null } }
                ?: continue
            val group = item.page?.let { it.parentSection ?: it } ?: SettingsSection.byKey(item.key)
            add(DestinationMatch(HubSearchDestination("setting-${item.key}", item.label, item.page?.path ?: "Settings",
                item.destination(), section = group), rank))
        }

        // Match the account ownership rules used by the rail and live network search. An account
        // result opens its whole settings page, so a repo or person membership alone is insufficient.
        val own = customProfiles?.firstOrNull { it.id == profileId }?.accountIds.orEmpty().toSet()
        val claimed = customProfiles.orEmpty().flatMap { it.accountIds }.toSet()
        if (customProfiles != null) for (account in configuredAccounts(accounts)) {
            val allowed = when (profileId) {
                null, EverythingProfileId -> true
                GlobalProfileId -> account.id !in claimed
                else -> account.id in own
            }
            if (!allowed) continue
            val network = fileImportNetwork(account.network) ?: account.network
            val networkName = accountNetworkLabel(network)
            val name = accountDisplayName(account)
            val rank = matchDestination(q, words, name)
                ?: matchDestination(q, words, account.remoteName)
                ?: 2.takeIf { matchDestination(q, words, "$networkName $name ${account.remoteName}") != null }
                ?: continue
            val subtitle = listOfNotNull(networkName, account.remoteName.takeIf { it.isNotBlank() && it != name })
                .joinToString(" · ")
            add(DestinationMatch(HubSearchDestination("account-${account.id}", name, subtitle,
                SettingsTarget.Open(Screen.AccountSettings(account.id)), accountNetwork = network), rank))
        }
    }
    return matches.sortedWith(compareBy({ it.rank }, { it.destination.accountNetwork != null },
        { it.destination.label.lowercase() }, { it.destination.key }))
        .map { it.destination }
        .distinctBy { it.target }
        .take(8)
}
