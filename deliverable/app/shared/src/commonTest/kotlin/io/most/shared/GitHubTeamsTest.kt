package io.most.shared

import kotlinx.serialization.json.decodeFromJsonElement
import kotlin.test.Test
import kotlin.test.assertEquals

/** GitHub team mentions (github.md "Team mentions"): the core's answer and each organisation's line. */
class GitHubTeamsTest {
    @Test
    fun answerDecodes() {
        val raw = MostJson.parseToJsonElement("""{"orgs":[{"org":"example-org","all":false,"teams":[
            {"slug":"example-team","name":"Example team","ignored":true},{"slug":"platform","name":"Platform","ignored":false}]}],
            "teams_error":""}""")
        val tm = MostJson.decodeFromJsonElement<GitHubTeamMentions>(raw)
        assertEquals("example-org", tm.orgs.single().org)
        assertEquals(listOf(true, false), tm.orgs.single().teams.map { it.ignored })
        val noTeams = MostJson.decodeFromJsonElement<GitHubTeamMentions>(
            MostJson.parseToJsonElement("""{"orgs":[{"org":"example-org","all":true,"teams":[]}],"teams_error":"GitHub did not list your teams."}"""))
        assertEquals("GitHub did not list your teams.", noTeams.teamsError)
    }

    @Test
    fun summarySaysWhatNotifies() {
        val teams = listOf(GitHubTeamChoice("example-team", "Example team", ignored = true), GitHubTeamChoice("platform", "Platform"))
        assertEquals("Team-only activity for Example team is muted.", teamMentionSummary(GitHubTeamOrg("example-org", teams = teams)))
        assertEquals("Team activity can notify.", teamMentionSummary(GitHubTeamOrg("example-org", teams = teams.map { it.copy(ignored = false) })))
        assertEquals(true, teamMentionSummary(GitHubTeamOrg("example-org", all = true, teams = teams)).startsWith("Team-only mentions and verified team review requests are muted."))
    }

    @Test
    fun settingsSearchFindsIt() {
        assertEquals("github-team-mentions", searchSettings("team mention").firstOrNull()?.key)
        assertEquals(true, searchSettings("github org").any { it.key == "github-team-mentions" })
    }
}
