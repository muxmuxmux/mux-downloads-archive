package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** A filtered hub opens a full person timeline and keeps group routing (views.md "Network filter and search"). */
class HubScopeTest {
    private val nadja = Thread(id = "p:42", kind = "person", personId = 42, networks = listOf("gmail"))
    private val group = Thread(id = "c:7", kind = "group", groupId = 7, networks = listOf("whatsapp"))

    @Test
    fun railChangesResetScrollingWithoutResettingOnRestoreOrRefresh() = runTest {
        val steam = RailChannel("acct:steam:one", "Steam", "steam", accountId = "steam:one")
        val secondSteam = steam.copy(key = "acct:steam:two", accountId = "steam:two")
        val core = object : CoreClient {
            override val events = MutableSharedFlow<JsonObject>()
            override suspend fun call(method: String, params: JsonObject) = when (method) {
                "prefs.get" -> buildJsonObject { put(HubChrome.CHANNEL, steam.key) }
                else -> JsonNull
            }
        }
        val chrome = HubChrome(Api(core), this)
        chrome.load()
        assertTrue(chrome.resolvePending(listOf(steam, secondSteam)))
        assertEquals(0, chrome.railScopeRevision)

        val renamed = steam.copy(label = "Steam friends")
        chrome.refreshSelected(listOf(renamed))
        chrome.pick(renamed)
        assertEquals(0, chrome.railScopeRevision)

        chrome.pick(secondSteam)
        assertEquals(1, chrome.railScopeRevision)
        chrome.pick(renamed)
        assertEquals(2, chrome.railScopeRevision)
        chrome.pick(null)
        assertEquals(3, chrome.railScopeRevision)
    }

    @Test
    fun snoozedRailClosesAnInactivePartialSearchAndKeepsAnActiveSearchFullyOpen() = runTest {
        val chrome = HubChrome(Api(FakeCore()), this)
        chrome.search.extent = 100f
        chrome.search.dragBy(24f)
        assertTrue(chrome.search.isPartial)

        chrome.pick(SnoozedChannel, rememberChannel = false)
        assertEquals(0f, chrome.search.fraction)
        assertFalse(chrome.search.hasUnreleasedDrag)
        assertFalse(chrome.searchSession.searching)
        assertTrue(railSearchFilter(chrome.channel)?.snoozedOnly == true)

        chrome.searchSession.edit("Trip")
        chrome.search.dragBy(24f)
        chrome.pick(ArchivedChannel, rememberChannel = false)
        assertEquals(1f, chrome.search.fraction)
        assertFalse(chrome.search.hasUnreleasedDrag)
        assertEquals("Trip", chrome.searchSession.query)
        assertTrue(railSearchFilter(chrome.channel)?.archivedOnly == true)

        chrome.searchSession.exit()
        chrome.filter = HubFilter(unreadOnly = true)
        chrome.search.dragBy(-24f)
        chrome.pick(SnoozedChannel, rememberChannel = false)
        assertEquals(1f, chrome.search.fraction)
        assertTrue(chrome.filter.unreadOnly)
    }

    @Test
    fun unfilteredHubOpensEverything() {
        assertEquals(emptyList(), hubScope(HubFilter(), nadja))
        assertEquals(Screen.Person(42), threadScreen(nadja, hubScope(HubFilter(), nadja)))
    }

    @Test
    fun networkAccountAndLabelsDoNotNarrowPersonTimeline() {
        val rail = RailChannel("acct:gmail:me", "Gmail", "gmail", accountId = "gmail:me")
        for (f in listOf(HubFilter(networks = listOf("gmail")), rail.apply(HubFilter()), HubFilter(labelIds = listOf(3L)))) {
            assertEquals(Screen.Person(42), threadScreen(nadja, hubScope(f, nadja)), "filter $f")
        }
        assertEquals(Screen.Group(7, listOf("whatsapp")), threadScreen(group, hubScope(HubFilter(networks = listOf("whatsapp")), group)))
    }

    @Test
    fun steamSearchOpensMergedPersonButConcreteChatStaysConcrete() {
        val steam = "steam/76561197960265770"
        val merged = Thread(id = "p:42", kind = "person", personId = 42, networks = listOf("steam", "telegram"))
        assertEquals(Screen.Person(42), threadScreen(merged, listOf("steam"), listOf(steam)))
        val concrete = Thread(id = "c:9", conversationId = 9, title = "Steam conversation")
        assertEquals(Screen.Channel(9, "Steam conversation"), threadScreen(concrete, listOf("steam"), listOf(steam)))
        val mail = NewChatOption("imap", accountId = "imap/example", identityId = 2, available = true)
        val steamRoute = NewChatOption("steam", accountId = steam, identityId = 3, available = true)
        val secondSteam = steamRoute.copy(accountId = "steam/76561197960265771")
        val person = PersonDetail(id = 42, newChats = listOf(mail, secondSteam, steamRoute))
        assertEquals(ReplyTarget.New(steamRoute), steamReplyTarget(person, steam))
        assertEquals(null, steamReplyTarget(person.copy(newChats = listOf(mail, secondSteam)), steam))
        val sameAccountOtherIdentity = steamRoute.copy(identityId = 4)
        assertEquals(ReplyTarget.New(steamRoute),
            steamReplyTarget(person.copy(newChats = listOf(sameAccountOtherIdentity, steamRoute)), steam, 3))
    }

    @Test
    fun anOlderPageFromTheOldFilterNeverMixesIn() {
        fun e(id: Long, net: String, ts: Long) = TimelineEntry(type = "item", ts = ts, network = net, item = Item(id = id, ts = ts))
        val emails = listOf(e(10, "gmail", 100), e(11, "gmail", 200))
        val whatsappPage = listOf(e(1, "whatsapp", 50), e(2, "whatsapp", 60))
        // The user switched from All to Email while the unfiltered older page was loading.
        assertEquals(null, prependOlder(emails, whatsappPage, requested = emptyList(), current = listOf("gmail")))
        val olderEmails = listOf(e(9, "gmail", 40), e(10, "gmail", 100))
        assertEquals(listOf(9L, 10L, 11L), prependOlder(emails, olderEmails, listOf("gmail"), listOf("gmail"))?.map { it.item?.id })
    }

    @Test
    fun kindAndUnreadFiltersDoNotNarrowTheNetworks() {
        assertEquals(emptyList(), hubScope(HubFilter(kinds = listOf("person"), unreadOnly = true), nadja))
    }
}
