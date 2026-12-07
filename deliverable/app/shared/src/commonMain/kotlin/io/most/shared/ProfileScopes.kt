package io.most.shared

// Profile scopes and why a thread is where it is (views.md "Which profile a conversation is in",
// "Profile editor" and "Matches and ambiguity"). An account holds its GitHub organizations and an
// organization its repositories; the most specific scope wins, so only equally specific scopes, or a
// person against an account, conflict.

/** A scope a profile holds: a whole account ([repo] empty), or an organization ("owner/ *") or repository on it. */
data class ProfileScope(val accountId: String, val repo: String = "") {
    val isAccount: Boolean get() = repo.isEmpty()
    val isOrg: Boolean get() = repo.endsWith("/*")
    val owner: String get() = repo.substringBefore('/')

    /** 1 for an account, 2 for an organization, 3 for a repository. */
    val level: Int get() = when {
        isAccount -> 1
        isOrg -> 2
        else -> 3
    }

    fun same(o: ProfileScope): Boolean = accountId == o.accountId && repo.equals(o.repo, ignoreCase = true)

    /** Whether [o] is strictly inside this scope. */
    fun contains(o: ProfileScope): Boolean = accountId == o.accountId && level < o.level &&
        (isAccount || (isOrg && o.owner.equals(owner, ignoreCase = true)))

    /** The member key, as the core sends it in a claim's scopes. */
    val key: String get() = if (isAccount) "acct:$accountId" else "repo:$accountId/${repo.lowercase()}"
}

/** Reads a claim's member key: "acct:<account>" or "repo:<account>/<owner>/<name or *>". */
fun parseScopeKey(key: String): ProfileScope? {
    key.removePrefix("acct:").takeIf { it != key && it.isNotEmpty() }?.let { return ProfileScope(it) }
    val rest = key.removePrefix("repo:").takeIf { it != key } ?: return null
    val name = rest.substringAfterLast('/', "")
    val head = rest.substringBeforeLast('/', "")
    val owner = head.substringAfterLast('/', "")
    val account = head.substringBeforeLast('/', "")
    if (name.isEmpty() || owner.isEmpty() || account.isEmpty()) return null
    return ProfileScope(account, "$owner/$name")
}

/** The account, organization and repository scopes a profile holds. */
val Profile.scopes: List<ProfileScope>
    get() = accountIds.map { ProfileScope(it) } + repoMembers.map { ProfileScope(it.accountId, it.repo) }

/** Names scopes in sentences; [account] names an account, as "GitHub" or "GitHub · matus". */
class ScopeWords(val account: (String) -> String) {
    /** "GitHub · matus", "GitHub org acme", "GitHub repo initech/api". */
    fun long(s: ProfileScope): String = when {
        s.isAccount -> account(s.accountId)
        s.isOrg -> "GitHub org ${s.owner}"
        else -> "GitHub repo ${s.repo}"
    }

    /** "org acme", "repo initech/api", or the account. */
    fun short(s: ProfileScope): String = when {
        s.isAccount -> account(s.accountId)
        s.isOrg -> "org ${s.owner}"
        else -> "repo ${s.repo}"
    }

    fun key(k: String): String = if (k == PersonScope) "the person" else parseScopeKey(k)?.let { long(it) } ?: k
}

/** Stands for a person member among scope keys. */
const val PersonScope = "person"

/** A note under a scope's row in the profile editor; [conflict] ones show in the error colour. */
data class ScopeNote(val text: String, val conflict: Boolean = false)

/**
 * What other profiles hold that overlaps [scope], for the row of [scope] in [self]'s editor: the same
 * scope (a conflict while [self] holds it too), narrower scopes that take part of it, and, while
 * [self] holds it, a broader scope that keeps the rest.
 */
fun scopeNotes(scope: ProfileScope, self: Profile, others: List<Profile>, words: ScopeWords): List<ScopeNote> {
    val member = self.scopes.any { it.same(scope) }
    val out = mutableListOf<ScopeNote>()
    for (o in others) {
        if (o.id == self.id || o.builtin) continue
        val theirs = o.scopes
        if (theirs.any { it.same(scope) }) {
            out += if (member) ScopeNote("Also in ${o.name}, so its chats show in both", conflict = true) else ScopeNote("In ${o.name}")
            continue
        }
        // Narrower scopes, leaving out ones inside another narrower scope of the same profile.
        val inside = theirs.filter { scope.contains(it) }
        val narrower = inside.filter { n -> inside.none { it.contains(n) } }.sortedBy { it.repo.lowercase() }
        if (narrower.isNotEmpty()) {
            val names = joinAnd(narrower.map { words.short(it) })
            val verb = if (narrower.size == 1) "is" else "are"
            out += ScopeNote(capitalized("$names $verb in ${o.name}") +
                if (member) "; this profile gets the rest of ${words.short(scope)}" else "")
        }
        if (member) {
            val broader = theirs.filter { it.contains(scope) }.maxByOrNull { it.level }
            if (broader != null) out += ScopeNote("${o.name} has the rest of ${words.short(broader)}")
        }
    }
    return out
}

/** Why an ambiguous thread is in both [here] and [other]: what both include, or what each does. */
fun conflictText(here: String, m: ProfileMatch, other: String, o: OtherClaim, words: ScopeWords): String {
    val mine = m.scopes + if (m.byPerson || m.reason == "person") listOf(PersonScope) else emptyList()
    val theirs = o.scopes.ifEmpty { o.accountIds.map { "acct:$it" } } + if (o.byPerson) listOf(PersonScope) else emptyList()
    val both = mine.filter { it in theirs }
    return if (both.isNotEmpty()) "In both $here and $other because both include ${joinAnd(both.map { words.key(it) })}"
    else "In both $here and $other: $here includes ${joinAnd(mine.map { words.key(it) })}, $other includes ${joinAnd(theirs.map { words.key(it) })}"
}

/**
 * Why a thread is here ahead of the profiles in [ProfileMatch.outranks]: "Through GitHub org initech,
 * ahead of Personal's GitHub". Null when no profile is outranked.
 */
fun outranksText(m: ProfileMatch, profiles: List<Profile>, words: ScopeWords): String? {
    if (m.outranks.isEmpty()) return null
    val mine = m.scopes.mapNotNull { parseScopeKey(it) }
    val ahead = m.outranks.map { id ->
        val p = profiles.firstOrNull { it.id == id }
        val name = p?.name ?: id
        val broader = p?.scopes?.filter { b -> mine.any { b.contains(it) } }?.maxByOrNull { it.level }
        if (broader != null) "$name's ${words.short(broader)}" else name
    }
    return "Through ${joinAnd(mine.map { words.long(it) })}, ahead of ${joinAnd(ahead)}"
}

private fun joinAnd(parts: List<String>): String = when (parts.size) {
    0 -> ""
    1 -> parts[0]
    else -> parts.dropLast(1).joinToString(", ") + " and " + parts.last()
}

private fun capitalized(s: String) = s.replaceFirstChar { it.uppercaseChar() }
