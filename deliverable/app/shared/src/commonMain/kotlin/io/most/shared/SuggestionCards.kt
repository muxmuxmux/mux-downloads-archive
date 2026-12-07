package io.most.shared

// The state logic of the suggestion cards (people.md "Suggestions"): one card per cluster of
// persons or groups that look alike, the tick state of a card, and the cards that stay after a merge.

/** One suggestion card: members that look like the same person or group, anchor first. */
data class SuggestionCard<M>(val key: String, val members: List<M>, val leftover: Boolean = false)

/**
 * Groups pair suggestions into clusters, the connected components of the pairs. Each cluster lists
 * its members by the number of pairs they are in, then recent activity, then key; clusters keep the
 * order of their first pair.
 */
fun <S, M> clusterPairs(pairs: List<S>, members: (S) -> Pair<M, M>, key: (M) -> Long, recency: (M) -> Long = { 0 }): List<List<M>> {
    val parent = HashMap<Long, Long>()
    fun find(x: Long): Long {
        var r = x
        while (true) { val p = parent.getOrPut(r) { r }; if (p == r) break; r = p }
        var y = x
        while (y != r) { val p = parent.getValue(y); parent[y] = r; y = p }
        return r
    }
    val byKey = LinkedHashMap<Long, M>()
    val degree = HashMap<Long, Int>()
    for (s in pairs) {
        val (a, b) = members(s)
        byKey.getOrPut(key(a)) { a }; byKey.getOrPut(key(b)) { b }
        degree[key(a)] = (degree[key(a)] ?: 0) + 1
        degree[key(b)] = (degree[key(b)] ?: 0) + 1
        val ra = find(key(a)); val rb = find(key(b))
        if (ra != rb) parent[maxOf(ra, rb)] = minOf(ra, rb)
    }
    val groups = LinkedHashMap<Long, MutableList<M>>()
    for ((k, m) in byKey) groups.getOrPut(find(k)) { mutableListOf() } += m
    return groups.values.map { g ->
        g.sortedWith(compareBy<M>({ -(degree[key(it)] ?: 0) }, { -recency(it) }, { key(it) }))
    }
}

internal data class GroupSuggestionCard(
    val members: List<Conversation>,
    val pairs: List<GroupSuggestionView>,
    val exactRoster: Boolean,
) {
    val key: String = "g:${if (exactRoster) "verified" else "possible"}:" +
        members.map { it.id }.sorted().joinToString(",")

    val heading: String get() {
        val title = members.first().title.ifBlank { "Unnamed group" }
        return if (exactRoster) "$title · ${members.size} groups" else cardHeader(title, members.size)
    }

    val evidence: List<String> get() {
        if (exactRoster) {
            val count = pairs.map { it.memberCount }.distinct().singleOrNull()
            return listOf(if (count != null && count > 0) "Same verified members · $count other members" else "Same verified members")
        }
        return listOf("Possible match") + pairs.map { it.reason }.filter { it.isNotBlank() }.distinct()
    }

    fun review(selection: CardSelection): GroupMergeReview? {
        if (!selection.canMerge) return null
        val chosen = selection.chosen.toSet()
        val selected = members.filter { it.id in chosen }
        if (selected.size < 2) return null
        val selectedPairs = pairs.filter { pair -> pair.conversations.all { it.id in chosen } }
        val connected = clusterPairs(selectedPairs, ::groupPairMembers, Conversation::id)
        if (connected.singleOrNull()?.size != selected.size) return null
        // Each room pair needs direct verified evidence. Possible matches can use a connected set.
        if (exactRoster && selectedPairs.size.toLong() != selected.size.toLong() * (selected.size - 1) / 2) return null
        val crossed = pairs.filter { pair -> pair.conversations.count { it.id in chosen } == 1 }
        return GroupMergeReview(selected, selectedPairs.map { it.id }, crossed.map { it.id })
    }
}

internal data class GroupMergeReview(
    val conversations: List<Conversation>,
    val suggestionIds: List<String>,
    val dismissSuggestionIds: List<String>,
)

private fun groupPairMembers(pair: GroupSuggestionView): Pair<Conversation, Conversation> =
    pair.conversations[0] to pair.conversations[1]

private fun groupPairKey(pair: GroupSuggestionView): Pair<Long, Long> {
    val (first, second) = groupPairMembers(pair)
    return minOf(first.id, second.id) to maxOf(first.id, second.id)
}

/** Keeps possible matches out of verified components, with one card edge per unordered room pair. */
internal fun groupCards(pairs: List<GroupSuggestionView>): List<GroupSuggestionCard> {
    val valid = pairs.filter { it.conversations.size == 2 && it.conversations[0].id != it.conversations[1].id }
    val verified = valid.filter { it.exactRoster }.distinctBy(::groupPairKey)
    val verifiedKeys = verified.mapTo(HashSet(), ::groupPairKey)
    val possible = valid.filterNot { it.exactRoster || groupPairKey(it) in verifiedKeys }.distinctBy(::groupPairKey)
    return listOf(verified, possible).flatMap { candidates ->
        clusterPairs(candidates, ::groupPairMembers, Conversation::id, Conversation::lastActivityTs).map { members ->
            val ids = members.mapTo(HashSet(), Conversation::id)
            val edges = candidates.filter { pair -> pair.conversations.all { it.id in ids } }
            GroupSuggestionCard(members, edges, edges.first().exactRoster)
        }
    }
}

/** The ticks of one card. Pairs always act on both members. */
data class CardSelection(val members: List<Long>, val ticked: Set<Long> = members.toSet()) {
    val showsCheckboxes: Boolean get() = members.size > 2

    fun toggle(id: Long): CardSelection =
        if (!showsCheckboxes || id !in members) this else copy(ticked = if (id in ticked) ticked - id else ticked + id)

    val canMerge: Boolean get() = chosen.size >= 2
    val chosen: List<Long> get() = if (members.size == 2) members else members.filter { it in ticked }
    val rest: List<Long> get() = if (members.size == 2) emptyList() else members.filter { it !in ticked }

    /** Keeps choices for visible members and starts new candidates checked. */
    fun reconcile(current: List<Long>): CardSelection {
        if (current == members) return this
        if (current.size == 2 || members.size == 2) return CardSelection(current)
        return CardSelection(current, current.filterTo(HashSet()) { it in ticked || it !in members })
    }
}

/** The key of a card that stays with the given members after a merge. */
fun leftoverKey(prefix: String, ids: List<Long>): String = prefix + "left:" + ids.sorted().joinToString(",")

/**
 * The card that stays after merging the [chosen] members of [card]: the unticked members, while at
 * least two remain; null when the card goes away.
 */
fun <M> leftoverAfterMerge(card: SuggestionCard<M>, chosen: Collection<Long>, key: (M) -> Long, prefix: String): SuggestionCard<M>? {
    val rest = card.members.filter { key(it) !in chosen }
    return if (rest.size >= 2) SuggestionCard(leftoverKey(prefix, rest.map(key)), rest, leftover = true) else null
}

/** The leftover cards the core does not already show: a core card that holds all of a leftover's members covers it. */
fun <M> pruneLeftovers(core: List<SuggestionCard<M>>, leftovers: List<SuggestionCard<M>>, key: (M) -> Long): List<SuggestionCard<M>> {
    val coreSets = core.map { c -> c.members.mapTo(HashSet(), key) }
    return leftovers.filter { l -> l.members.size >= 2 && coreSets.none { s -> l.members.all { key(it) in s } } }
}

/**
 * The cards to show: the leftover cards the core does not cover come first, as the user is working
 * on them, and their members are taken out of the core cards; then the core cards that still have
 * two or more members. Skipped cards are left out.
 */
fun <M> arrangeCards(
    core: List<SuggestionCard<M>>,
    leftovers: List<SuggestionCard<M>>,
    key: (M) -> Long,
    skipped: Set<String> = emptySet(),
): List<SuggestionCard<M>> {
    val left = pruneLeftovers(core, leftovers, key).filter { it.key !in skipped }
    val claimed = left.flatMapTo(HashSet()) { l -> l.members.map(key) }
    val rest = core.filter { it.key !in skipped }.mapNotNull { c ->
        val kept = c.members.filter { key(it) !in claimed }
        if (kept.size < 2) null else if (kept.size == c.members.size) c else c.copy(members = kept)
    }
    return left + rest
}

/** "Tesla · 4 possible matches" (people.md "Suggestions"). */
fun cardHeader(title: String, members: Int): String = "${title.ifBlank { "Unknown" }} · $members possible matches"

private val emailNetworks = EmailNetworks + setOf("email", "imap", "pop3")
private val phoneNetworks = setOf("gmessages", "whatsapp", "signal", "androidcalllog", "sms", "phone")
private val handleNetworks = setOf("telegram", "instagram", "x", "reddit", "github", "discord", "bitchat")

/**
 * What identifies a candidate on one network (people.md "Suggestions"): the email address for email,
 * the phone number for phone networks, the @handle for handle networks, the workspace for Slack
 * ([accountNames] are the names of the accounts its 1:1 conversations belong to), and the card's
 * phone or email for a contact card. Blank when nothing identifies it beyond its name.
 */
fun identityDetail(network: String, idents: List<IdentityInfo>, accountNames: List<String> = emptyList()): String {
    val phones = idents.flatMap { it.phones }.distinct()
    val emails = idents.flatMap { it.emails }.distinct()
    val handle = idents.firstNotNullOfOrNull { it.username.trim().removePrefix("@").ifBlank { null } }?.let { "@$it" }
    val email = emails.firstOrNull() ?: idents.firstOrNull { '@' in it.nativeId }?.nativeId
    return when {
        network in emailNetworks -> email ?: ""
        network in phoneNetworks -> phones.firstOrNull() ?: handle ?: ""
        network in handleNetworks -> handle ?: phones.firstOrNull() ?: ""
        network == "slack" -> accountNames.firstOrNull { it.isNotBlank() }?.let { "$it workspace" } ?: handle ?: email ?: ""
        network.endsWith("contacts") -> listOfNotNull("In your contacts", phones.firstOrNull() ?: emails.firstOrNull()).joinToString(" · ")
        else -> handle ?: email ?: phones.firstOrNull() ?: ""
    }
}

/** "Active 3 days ago · 42 messages", or blank. */
fun memberActivity(lastActivityTs: Long, messages: Int, now: Long): String = listOfNotNull(
    if (lastActivityTs > 0) "Active " + friendlyTime(lastActivityTs, now).let { if (it == "Yesterday") "yesterday" else it } else null,
    when { messages == 1 -> "1 message"; messages > 1 -> "$messages messages"; else -> null },
).joinToString(" · ")
