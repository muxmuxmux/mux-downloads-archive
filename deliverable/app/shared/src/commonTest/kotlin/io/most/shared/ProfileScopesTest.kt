package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

/** Scope notes and conflict explanations (views.md "Profile editor", "Matches and ambiguity"). */
class ProfileScopesTest {
    private val gh = "github:matus"
    private val words = ScopeWords { id -> if (id == gh) "GitHub" else "WhatsApp · +1 613…" }
    private fun acct(id: String) = ProfileMember(key = "acct:$id", mode = "include", accountId = id)
    private fun repo(r: String) = ProfileMember(key = "repo:$gh/$r", mode = "include", accountId = gh, repo = r)
    private val personal = Profile("p1", "Personal", members = listOf(acct(gh)))
    private val initech = Profile("p2", "Initech", members = listOf(repo("initech/*"), repo("acme/*")))

    @Test
    fun scopeKeysParse() {
        assertEquals(ProfileScope(gh), parseScopeKey("acct:$gh"))
        assertEquals(ProfileScope(gh, "acme/*"), parseScopeKey("repo:$gh/acme/*"))
        assertEquals(ProfileScope(gh, "initech/api"), parseScopeKey("repo:$gh/initech/api"))
        assertNull(parseScopeKey("person:whatsapp/1"))
        assertEquals(true, ProfileScope(gh).contains(ProfileScope(gh, "acme/*")))
        assertEquals(true, ProfileScope(gh, "initech/*").contains(ProfileScope(gh, "initech/api")))
        assertEquals(false, ProfileScope(gh, "initech/*").contains(ProfileScope(gh, "acme/site")))
        assertEquals(false, ProfileScope(gh, "acme/*").contains(ProfileScope(gh)))
    }

    @Test
    fun accountRowSaysWhoHasTheOrganizations() {
        val all = listOf(personal, initech)
        assertEquals(listOf(ScopeNote("Org acme and org initech are in Initech; this profile gets the rest of GitHub")),
            scopeNotes(ProfileScope(gh), personal, all, words))
        // Before the account is added, the notes say where the account and the organizations are.
        assertEquals(listOf(ScopeNote("In Personal"), ScopeNote("Org acme and org initech are in Initech")),
            scopeNotes(ProfileScope(gh), Profile("p3", "Side"), all, words))
        assertEquals(listOf(ScopeNote("Org acme and org initech are in Initech")),
            scopeNotes(ProfileScope(gh), Profile("p3", "Side"), listOf(initech), words))
    }

    @Test
    fun organizationRowSaysWhoHasTheRest() {
        assertEquals(listOf(ScopeNote("Personal has the rest of GitHub")),
            scopeNotes(ProfileScope(gh, "initech/*"), initech, listOf(personal, initech), words))
        // A repository of an organization in another profile.
        val api = Profile("p3", "API", members = listOf(repo("initech/api")))
        assertEquals(listOf(ScopeNote("Personal has the rest of GitHub"), ScopeNote("Initech has the rest of org initech")),
            scopeNotes(ProfileScope(gh, "initech/api"), api, listOf(personal, initech, api), words))
        assertEquals(listOf(ScopeNote("Repo initech/api is in API; this profile gets the rest of org initech")),
            scopeNotes(ProfileScope(gh, "initech/*"), initech, listOf(initech, api), words))
    }

    @Test
    fun theSameScopeTwiceIsAConflict() {
        val work = Profile("p4", "Work", members = listOf(repo("acme/*")))
        assertEquals(listOf(ScopeNote("Also in Initech, so its chats show in both", conflict = true)),
            scopeNotes(ProfileScope(gh, "acme/*"), work, listOf(initech, work), words))
        assertEquals(listOf(ScopeNote("In Initech")),
            scopeNotes(ProfileScope(gh, "acme/*"), Profile("p5", "Side"), listOf(initech), words))
        // Global never takes part.
        assertEquals(emptyList(), scopeNotes(ProfileScope(gh), personal, listOf(Profile(GlobalProfileId, "Global"), personal), words))
    }

    @Test
    fun ambiguousMatchesSayWhy() {
        val same = ProfileMatch("c:1", scopes = listOf("repo:$gh/acme/*"), ambiguous = true)
        val other = OtherClaim("p2", byRepo = true, scopes = listOf("repo:$gh/acme/*"))
        assertEquals("In both Work and Initech because both include GitHub org acme", conflictText("Work", same, "Initech", other, words))

        val person = ProfileMatch("p:7", personId = 7, reason = "person", byPerson = true, ambiguous = true)
        val account = OtherClaim("p1", byAccount = true, accountIds = listOf("whatsapp:1"), scopes = listOf("acct:whatsapp:1"))
        assertEquals("In both Friends and Work: Friends includes the person, Work includes WhatsApp · +1 613…",
            conflictText("Friends", person, "Work", account, words))
    }

    @Test
    fun aMoreSpecificScopeSaysWhomItIsAheadOf() {
        val m = ProfileMatch("c:1", reason = "repository", scopes = listOf("repo:$gh/initech/*"), outranks = listOf("p1"))
        assertEquals("Through GitHub org initech, ahead of Personal's GitHub", outranksText(m, listOf(personal, initech), words))
        assertNull(outranksText(m.copy(outranks = emptyList()), listOf(personal), words))
    }
}
