package io.most.shared

import kotlinx.serialization.json.decodeFromJsonElement
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/** People from GitHub (github.md "People settings", graph.md "GitHub"), with fictional data. */
class GitHubPeopleTest {
    @Test
    fun settingsDecodeAndSayTheStatus() {
        val raw = MostJson.parseToJsonElement("""{"enabled":true,"every":"weekly","include_members":false,"running":false,
            "last_finished":0,"people":12,"requests":40,"pace":[{"resource":"core","per_hour":500,"used":40,"allowance":499}],
            "orgs":[{"login":"example-org","on":true,"members":5},{"login":"other-org","on":false,"note":"Needs read:org"}],
            "missing_scopes":["read:org","read:user"]}""")
        val v = MostJson.decodeFromJsonElement<GitHubPeopleView>(raw)
        assertEquals(listOf("example-org", "other-org"), v.orgs.map { it.login })
        assertEquals("Needs read:org", v.orgs[1].note)
        assertEquals("Not synced yet · 12 people · 40 of 499 requests used this hour", githubPeopleStatus(v))
        assertTrue(githubPeopleStatus(v.copy(enabled = false)).startsWith("Waiting for Graph"))
    }

    @Test
    fun aWaitingPassSaysWhyAndForHowLong() {
        val now = 1_800_000_000_000L
        val raw = MostJson.parseToJsonElement("""{"enabled":true,"running":true,"step":"reviews","index":12,"total":36,
            "wait":"GitHub rate budget (GraphQL)","wait_until":${now + 7 * 60_000},"people":0,
            "current":["repos: 40 in, 36 out, 2 requests (0 not modified); skipped 4 fork"],
            "last":["First pass: 300 requests (0 not modified), 40 people (40 new, 0 updated), 210 links, 0 errors, took 1h35m"]}""")
        val v = MostJson.decodeFromJsonElement<GitHubPeopleView>(raw)
        assertEquals("Waiting for GitHub rate budget · next step in 7m · reviews 12 of 36 · 0 people",
            githubPeopleStatus(v, now))
        assertEquals("Syncing (reviews 12 of 36) · 0 people", githubPeopleStatus(v.copy(wait = ""), now))
        assertEquals("Waiting: the inbox's GitHub budget is low · reviews 12 of 36 · 0 people",
            githubPeopleStatus(v.copy(wait = "the inbox's GitHub budget is low", waitUntil = 0), now))
        assertEquals(listOf("45s", "7m", "1h 5m"), listOf(waitWords(45_000), waitWords(7 * 60_000), waitWords(65 * 60_000)))
        assertEquals(1, v.current.size)
        assertTrue(v.last.single().startsWith("First pass"))
    }

    @Test
    fun profileBlockRows() {
        val raw = MostJson.parseToJsonElement("""[{"login":"bob","name":"Bob Example","url":"https://github.com/bob",
            "profile":{"login":"bob","company":"@example-org","location":"Lisbon","bio":"Builds caches","twitter":"bob_example",
            "social":[{"provider":"LINKEDIN","url":"https://www.linkedin.com/in/bob-example"}]},
            "together":[{"repo":"example-org/api","line":"example-org/api · you 12 commits, Bob 34 commits · 2025–2026"}],
            "reviews":"Reviewed 5 of your pull requests","groups":["Both in @example-org/platform"]}]""")
        val s = MostJson.decodeFromJsonElement<List<GitHubSection>>(raw).single()
        assertEquals("example-org/api · you 12 commits, Bob 34 commits · 2025–2026", s.together.single().line)
        assertEquals(listOf("Builds caches", "Works at @example-org", "Lives in Lisbon", "X: @bob_example", "https://www.linkedin.com/in/bob-example"),
            githubProfileRows(s.profile))
    }

    @Test
    fun needsNewPermissionsIsRedWithSignIn() {
        val h = healthOf("NEEDS_REAUTH")
        assertEquals(HealthLevel.Bad, h.level)
        assertTrue(h.relogin)
        assertEquals("Needs new permissions", h.label)
    }
}
