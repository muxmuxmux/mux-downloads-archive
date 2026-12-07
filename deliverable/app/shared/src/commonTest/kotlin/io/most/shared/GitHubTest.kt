package io.most.shared

import kotlinx.serialization.json.decodeFromJsonElement
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** GitHub threads (github.md): markdown parsing, payload decoding and the rail's repository channels. */
class GitHubTest {
    @Test
    fun blocksSplit() {
        val md = """
            ## Steps
            Run this:
            ```sh
            make <b>all</b>
            ```
            > quoted line
            - [x] done
            - [ ] todo
              1. nested
            ---
            <!-- hidden -->
        """.trimIndent()
        val blocks = parseMarkdown(md)
        assertEquals(MdBlock.Heading(2, "Steps"), blocks[0])
        assertEquals(MdBlock.Paragraph("Run this:"), blocks[1])
        // Code keeps its text exactly, tags and all.
        assertEquals(MdBlock.Code("sh", "make <b>all</b>"), blocks[2])
        assertEquals(MdBlock.Quote("quoted line"), blocks[3])
        assertEquals(true, (blocks[4] as MdBlock.ListItem).task)
        assertEquals(false, (blocks[5] as MdBlock.ListItem).task)
        assertEquals(1, (blocks[6] as MdBlock.ListItem).depth)
        assertEquals(MdBlock.Rule, blocks[7])
        assertEquals(8, blocks.size)
    }

    @Test
    fun inlineStylesLinksAndMentions() {
        val spans = parseInline("Hi @nadja, see **#12** and [docs](https://x.dev/a) `code` <img src=x onerror=alert(1)> ![logo](https://x/l.png) [bad](javascript:alert(1))", "initech/api")
        val mention = spans.first { it.text == "@nadja" }
        assertEquals("https://github.com/nadja", mention.link)
        val issue = spans.first { it.text == "#12" }
        assertTrue(issue.bold)
        assertEquals("https://github.com/initech/api/issues/12", issue.link)
        assertEquals("https://x.dev/a", spans.first { it.text == "docs" }.link)
        assertTrue(spans.first { it.text == "code" }.code)
        // Raw HTML is dropped, images are their alt text, and unsafe links are not links.
        assertTrue(spans.none { "<img" in it.text || "onerror" in it.text })
        assertEquals("https://x/l.png", spans.first { it.text == "logo" }.link)
        assertNull(spans.first { it.text == "bad" }.link)
    }

    @Test
    fun payloadDecodes() {
        val raw = MostJson.parseToJsonElement("""{"type":"review","thread_type":"pull","repo":"initech/web","number":7,"body":"LGTM",
            "author":"nadja","html_url":"https://github.com/x","review_state":"APPROVED","reactions":{"+1":2},"my_reactions":{"+1":"55"}}""")
        val p = MostJson.decodeFromJsonElement<GitHubPayload>(raw)
        assertEquals("APPROVED", p.reviewState)
        assertEquals(2, p.reactions["+1"])
        assertEquals("55", p.myReactions["+1"])
    }

    @Test
    fun repoChannels() {
        val c = repoRailChannel("repo:github:matus/initech/api")!!
        assertEquals("github:matus", c.accountId)
        assertEquals("initech/api", c.label)
        val f = c.apply(HubFilter(networks = listOf("gmail")))
        assertEquals(listOf("repo:github:matus/initech/api"), f.repos)
        assertTrue(f.networks.isEmpty())
        val t = Thread(id = "c:1", accountIds = listOf("github:matus"), githubRepos = listOf("initech/api"), lastActivityTs = 2)
        val other = Thread(id = "c:2", accountIds = listOf("github:matus"), githubRepos = listOf("matus/most"), lastActivityTs = 1)
        assertTrue(c.matches(t))
        assertTrue(!c.matches(other))
        assertTrue(repoRailChannel("repo:github:matus/initech/*")!!.matches(t))
        val account = RailChannel("acct:github:matus", "GitHub · matus", "github", "github:matus")
        val chans = withRepoChannels(listOf(RailChannel("net:whatsapp", "WhatsApp", "whatsapp"), account), listOf(t, other), account)
        // Organizations are the unit under the account (views.md "Channel rail").
        assertEquals(listOf("net:whatsapp", "acct:github:matus", "repo:github:matus/initech/*", "repo:github:matus/matus/*"), chans.map { it.key })
        val initech = repoRailChannel("repo:github:matus/initech/*")!!
        assertEquals("initech", initech.label)
        // A selected organization opens its repositories under it.
        val opened = withRepoChannels(listOf(account), listOf(t, other, t.copy(id = "c:3", githubRepos = listOf("initech/web"))), initech)
        assertEquals(listOf("acct:github:matus", "repo:github:matus/initech/*", "repo:github:matus/initech/api", "repo:github:matus/initech/web",
            "repo:github:matus/matus/*"), opened.map { it.key })
        // Nothing is added while another channel is selected.
        assertEquals(2, withRepoChannels(listOf(account, RailChannel("net:whatsapp", "WhatsApp", "whatsapp")), listOf(t), null).size)
    }

    @Test
    fun repoEventItems() {
        assertEquals("CI failed", githubRepoEvent("ci_failed")?.label)
        assertEquals("Security alert", githubRepoEvent("security_alert")?.label)
        assertEquals("Release", githubRepoEvent("release")?.label)
        assertNull(githubRepoEvent("comment"))
        assertNull(githubRepoEvent("opening"))
        val p = MostJson.decodeFromJsonElement<GitHubPayload>(MostJson.parseToJsonElement(
            """{"type":"release","thread_type":"repo","repo":"example-org/app","body":"Released v1.2","html_url":"https://github.com/example-org/app/releases/tag/v1.2"}"""))
        assertEquals("release", p.type)
        assertEquals("https://github.com/example-org/app/releases/tag/v1.2", p.htmlUrl)
    }
}
