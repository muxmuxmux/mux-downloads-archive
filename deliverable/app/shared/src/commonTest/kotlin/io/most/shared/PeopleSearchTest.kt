package io.most.shared

import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.Json
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

/** People search and directory models (directory.md): the core's JSON decodes, and provenance reads right. */
class PeopleSearchTest {
    @Test
    fun searchResponseDecodes() {
        val json = """{"search_id":"s3","chats":[{"id":"p:1","kind":"person","title":"Nadja Bell"}],
            "people":[{"id":2,"display_name":"Nadja Ford","tier":"directory","known":"In your LinkedIn connections","reach":["linkedin"],
              "identities":[{"id":9,"network":"linkedin","native_id":"ACoAA1","sources":[{"account_id":"linkedin:me","origin":"directory","relation":"connection"}]}]}],
            "messages":[],"live":[{"network":"telegram","account_id":"telegram:1","name":"Telegram"}]}"""
        val r = MostJson.decodeFromJsonElement<SearchResponse>(Json.parseToJsonElement(json))
        assertEquals("s3", r.searchId)
        assertEquals(listOf("linkedin"), r.people[0].reach)
        assertEquals("connection", r.people[0].identities[0].sources[0].relation)
        assertEquals("telegram:1", r.live[0].accountId)
    }

    @Test
    fun rankedResultsDecode() {
        val json = """{"search_id":"s4","chats":[],"people":[],"messages":[],"live":[],"results":[
            {"kind":"person","score":105.2,"reason":"Works at Initech","person":{"id":3,"display_name":"Eva Novak","reach":[]}},
            {"kind":"message","score":40.1,"type":"file","conversation_title":"Nadja Bell",
              "message":{"kind":"item","ref":12,"text":"File: plan.pdf","snippet":"File: [plan].pdf"}}]}"""
        val r = MostJson.decodeFromJsonElement<SearchResponse>(Json.parseToJsonElement(json))
        assertEquals("Works at Initech", r.results[0].reason)
        assertEquals("Eva Novak", r.results[0].person?.displayName)
        assertEquals("file", r.results[1].type)
        assertEquals(12L, r.results[1].message?.ref)
        assertEquals("Nadja Bell", r.results[1].conversationTitle)
        assertEquals(listOf("photo", "video", "file", "audio", "location", "link", "event", "call"), SearchContentTypes.map { it.first })
    }

    @Test
    fun liveResultDecodes() {
        val json = """{"search_id":"s3","network":"linkedin","account_id":"linkedin:me","query":"nadja","state":"limited",
            "error":"Searching too fast","results":[{"identity_id":5,"person_id":6,"user_id":"ACoAA1","name":"Nadja Ford","network":"linkedin","account_id":"linkedin:me"}]}"""
        val r = MostJson.decodeFromJsonElement<LiveResult>(Json.parseToJsonElement(json))
        assertEquals("limited", r.state)
        assertEquals(6L, r.results[0].personId)
        assertEquals("", r.results[0].avatar)
    }

    @Test
    fun localNetworkResultPictureDecodes() {
        val hit = MostJson.decodeFromString<LiveHit>("""{"identity_id":17,"avatar":"mxc://most.local/fictional-picture"}""")
        assertEquals("mxc://most.local/fictional-picture", hit.avatar)
    }

    @Test
    fun separateScopedPersonThreadSupportsActionsWithoutChangingNavigation() {
        val hit = MostJson.decodeFromString<RankedResult>("""{"kind":"person","person":{"id":42},
            "person_thread":{"id":"p:42","kind":"person","person_id":42,"conversation_id":5,"conversation_ids":[5]}}""")
        assertNull(hit.mergedPersonChat)
        assertEquals(listOf(5L), hit.contactActionThread?.conversationIds)
        assertNull(hit.copy(person = PeopleRow(id = 43)).contactActionThread)
        assertNull(hit.copy(person = PeopleRow(id = 42, isSelf = true)).contactActionThread)
    }

    @Test
    fun provenanceWords() {
        fun s(origin: String, relation: String = "", uses: Int = 0) = IdentitySource(origin = origin, relation = relation, uses = uses)
        assertEquals("In your LinkedIn connections", provenanceText(listOf(s("search"), s("directory", "connection")), "linkedin"))
        assertEquals("Chatted on WhatsApp", provenanceText(listOf(s("directory", "address_book"), s("chat")), "whatsapp"))
        assertEquals("Member of your Slack workspace", provenanceText(listOf(s("directory", "member")), "slack"))
        assertEquals("You emailed them 3 times", provenanceText(listOf(s("email", "correspondent", 3)), "gmail"))
        assertNull(provenanceText(emptyList(), "telegram"))
    }

    @Test
    fun directoryLines() {
        val s = DirectoryStatus(accountId = "slack:t1", network = "slack", name = "Slack", count = 1240, canList = true, mode = "off")
        assertEquals("Slack · 1240 people · sync off", directoryLine(s))
        assertEquals("LinkedIn · 0 people · search only", directoryLine(DirectoryStatus(accountId = "li", network = "linkedin", name = "LinkedIn", mode = "on_demand")))
    }
}
