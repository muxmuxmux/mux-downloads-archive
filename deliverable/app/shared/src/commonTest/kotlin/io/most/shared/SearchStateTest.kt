package io.most.shared

import androidx.compose.ui.geometry.Offset
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.decodeFromJsonElement
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Hub search's state (views.md "Search and filters", "Hub search"). */
class SearchStateTest {
    @Test
    fun searchDismissalNeedsAnUpwardDragPastTheThreshold() {
        assertTrue(isUpwardSearchDrag(Offset(8f, -45f), 40f))
        assertFalse(isUpwardSearchDrag(Offset(0f, -25f), 40f))
        assertFalse(isUpwardSearchDrag(Offset(0f, 80f), 40f))
        assertFalse(isUpwardSearchDrag(Offset(65f, -45f), 40f))
        assertFalse(isUpwardSearchDrag(Offset(45f, -45f), 40f))
    }

    @Test
    fun dismissalDistanceFollowsEveryDragUpdateAndClearsOnExit() = runTest {
        val swipe = SearchDismissSwipe(this).apply { extent = 160f }
        assertEquals(0f, swipe.begin())
        swipe.dragTo(21f)
        assertEquals(21f, swipe.distance)
        swipe.dragTo(63f)
        assertEquals(63f, swipe.distance)
        swipe.dragTo(42f)
        assertEquals(42f, swipe.distance)
        swipe.dragTo(190f)
        assertEquals(160f, swipe.distance)
        swipe.extent = 97f
        assertEquals(97f, swipe.distance)
        swipe.extent = 0f
        assertEquals(0f, swipe.distance)
        swipe.reset()
        assertEquals(0f, swipe.distance)
        assertEquals(0f, swipe.begin())
    }

    @Test
    fun acceptsLivePhotoUpdatesOnlyForTheActiveQueryAndAccount() {
        val live = LiveSearchState()
        live.reset("now", "Alex", listOf(LiveSearching("telegram", "telegram:one")))
        val first = LiveResult(searchId = "now", accountId = "telegram:one", query = "Alex", network = "telegram",
            results = listOf(LiveHit(1, avatarPreview = "")))
        live.accept(first)
        val preview = first.copy(results = listOf(LiveHit(1, avatarPreview = "AA==")))
        live.accept(preview.copy(searchId = "old"))
        live.accept(preview.copy(query = "Ale"))
        live.accept(preview.copy(accountId = "telegram:two"))
        live.accept(preview.copy(network = "signal"))
        assertEquals(mapOf(first.accountId to first), live.results)
        live.accept(preview)
        assertEquals(mapOf(preview.accountId to preview), live.results)
    }

    @Test
    fun onlyProviderAndAccountRailsBrowseContactsWithAnEmptyQuery() {
        assertTrue(HubFilter(networks = listOf("steam")).canBrowseContacts())
        assertTrue(HubFilter(accountIds = listOf("steam:one")).canBrowseContacts())
        assertFalse(HubFilter(networks = listOf("steam"), archivedOnly = true).canBrowseContacts())
        assertFalse(HubFilter(labelIds = listOf(1L)).canBrowseContacts())
        assertFalse(HubFilter().canBrowseContacts())
    }

    @Test
    fun searchRevealNeedsMoreThanHalfOnSlowRelease() {
        assertFalse(shouldShowSearch(0.49f, 0f, 400f))
        assertFalse(shouldShowSearch(0.5f, 400f, 400f))
        assertTrue(shouldShowSearch(0.51f, 0f, 400f))
    }

    @Test
    fun searchRevealFastFlickOverridesPosition() {
        assertTrue(shouldShowSearch(0.1f, 401f, 400f))
        assertFalse(shouldShowSearch(0.9f, -401f, 400f))
        assertFalse(shouldShowSearch(1f, -401f, 400f))
        assertTrue(shouldShowSearch(0.9f, -400f, 400f))
    }

    @Test
    fun fullyRevealedSearchStillSettlesAfterTheDrag() {
        val reveal = SnapReveal()
        reveal.extent = 100f
        reveal.dragBy(100f)
        assertEquals(1f, reveal.fraction)
        assertTrue(reveal.needsSettle)
        assertTrue(reveal.hasUnreleasedDrag)
        reveal.snapTo(true)
        assertFalse(reveal.needsSettle)
        assertFalse(reveal.hasUnreleasedDrag)
    }

    @Test
    fun chatSelectionFollowsTheQueryAndClosesIndependently() {
        val chat = ChatSearch()
        chat.field.open()
        chat.field.pick("photo")
        chat.pickNetwork("telegram")
        val first = chat.claimPick()
        assertTrue(first())
        chat.field.pick("video")
        assertFalse(first())
        val second = chat.claimPick()
        chat.close()
        assertFalse(second())
        assertNull(chat.network)
        assertNull(chat.field.type)
    }

    @Test
    fun tappingTheSelectedChatNetworkClearsOnlyThatFilter() {
        val chat = ChatSearch()
        chat.field.open()
        chat.field.edit("lake")
        chat.field.pick("photo")
        assertNull(chat.network)

        chat.pickNetwork("telegram")
        assertEquals("telegram", chat.network)
        chat.pickNetwork("signal")
        assertEquals("signal", chat.network)
        chat.pickNetwork("signal")

        assertNull(chat.network)
        assertTrue(chat.open)
        assertEquals("lake", chat.field.query)
        assertEquals("photo", chat.field.type)
    }

    @Test
    fun typeChipsAreSingleSelect() {
        val s = SearchSession()
        assertNull(s.type) // All
        s.pick("file")
        assertEquals("file", s.type)
        s.pick("audio") // choosing Audio deselects Files
        assertEquals("audio", s.type)
        s.pick("audio") // the selected chip again is All
        assertNull(s.type)
        s.pick("link")
        s.pick(null) // the All chip
        assertNull(s.type)
        assertEquals(null, nextType(null, null))
    }

    @Test
    fun trackingChipsShowOnlyForKindsTheUserHas() {
        // No All chip and no network chips: nothing selected means everything.
        val none = searchChips(emptyList()).map { it.second }
        assertEquals(listOf("Photos", "Videos", "Files", "Audio", "Locations", "Links", "Events", "Calls"), none)
        val some = searchChips(listOf("flights", "deliveries")).map { it.first }
        assertEquals(listOf("photo", "video", "file", "audio", "location", "link", "event", "call", "deliveries", "flights"), some)
        // Every chip has its own glyph.
        val all = searchChips(TrackingSearchTypes.map { it.first }).map { it.first }
        assertEquals(all.size, all.map { SearchGlyphs.of(it) }.toSet().size)
        assertTrue(all.none { SearchGlyphs.of(it) == Glyphs.Search })
        // Tracking chips are single-select with the rest.
        val s = SearchSession()
        s.pick("file")
        s.pick("flights")
        assertEquals("flights", s.type)
        s.pick("flights")
        assertNull(s.type)
    }

    @Test
    fun theWholeRowIsSingleSelect() {
        var row = ChipRow()
        row = row.tap("media")
        assertEquals(ChipRow(type = "media"), row)
        row = row.tap(ChipUnread) // Unread clears Photos
        assertEquals(ChipRow(unread = true), row)
        row = row.tap(ChipMoments)
        assertEquals(ChipRow(moments = true), row)
        row = row.tap("file") // a type clears Moments
        assertEquals(ChipRow(type = "file"), row)
        row = row.tap("file") // the selected chip again: nothing
        assertEquals(ChipRow(), row)
        assertEquals(ChipRow(), ChipRow(unread = true).tap(ChipUnread))
    }

    @Test
    fun oneUniformRowWithoutDividerOrScope() {
        // One list of chips, all alike: types, then Unread and Moments, with nothing in between.
        val keys = chipRow(listOf("flights"), momentsOn = true).map { it.first }
        assertEquals(listOf("photo", "video", "file", "audio", "location", "link", "event", "call", "flights", ChipUnread, ChipMoments), keys)
        assertTrue(keys.all { SearchGlyphs.of(it) != Glyphs.Search })
        assertEquals(keys.size, keys.map { SearchGlyphs.of(it) }.toSet().size)
        assertEquals(listOf(ChipUnread), chipRow(emptyList(), momentsOn = false).map { it.first }.filter { it == ChipUnread || it == ChipMoments })
        // No profile-scope control: no chip offers another scope.
        assertTrue(chipRow(TrackingSearchTypes.map { it.first }, true).none { it.second.contains("everywhere", ignoreCase = true) })
    }

    @Test
    fun mergedPersonHitUsesTheWholeTimelineAndOneResultKey() {
        val json = """{"kind":"person","score":200.0,"person":{"id":42,"display_name":"Alice Example"},
            "chat":{"id":"p:42","kind":"person","person_id":42,"networks":["telegram","whatsapp"],
            "conversation_ids":[5,6],"conversation_id":5}}"""
        val hit = MostJson.decodeFromString<RankedResult>(json)
        val rows = blendSearchRows(listOf(hit), emptyList(), type = null)
        assertEquals(listOf("person-42"), rows.map { it.key })
        assertEquals(Screen.Person(42), hit.mergedPersonChat?.let { threadScreen(it) })
        assertNull(hit.copy(chat = null).mergedPersonChat)
        assertNull(hit.copy(person = hit.person?.copy(isSelf = true)).mergedPersonChat)
        val group = Thread("c:7", kind = "group", groupId = 7L, networks = listOf("telegram", "whatsapp"))
        assertEquals(Screen.Group(7), threadScreen(group))
    }

    @Test
    fun trackingResultsDecodeAndBlend() {
        val json = """{"results":[{"kind":"tracking","type":"flights","score":130.0,
            "tracking":{"conversation_id":4,"kind":"flight","summary":"✈️ AC 856 YYZ→LHR · Fri 12 Dec · Landed","active":false,"matched":"QX7Z2K"}}]}"""
        val r = MostJson.decodeFromJsonElement<SearchResponse>(kotlinx.serialization.json.Json.parseToJsonElement(json))
        val t = r.results[0].tracking!!
        assertEquals(4L, t.conversationId)
        assertEquals("QX7Z2K", t.matched)
        assertEquals(listOf("trk-flight-4"), blendSearchRows(r.results, emptyList(), null).map { it.key })
    }

    @Test
    fun openCloseAndBack() {
        val s = SearchSession()
        assertFalse(s.searching)
        assertEquals(SearchBack.None, s.back()) // Back is the hub's then
        s.open()
        assertTrue(s.searching)
        assertEquals(1, s.focusRequests)
        s.open() // the Search entry always asks for focus again
        assertEquals(2, s.focusRequests)
        s.edit("nadja")
        assertTrue(s.showsResults)
        // Back with the field focused and the keyboard up closes search in one step.
        assertEquals(SearchBack.Exit, s.back())
        assertFalse(s.searching)
        assertEquals("", s.query)
        // Back without focus (the system closed the keyboard) closes search too.
        s.edit("lake")
        s.pick("media")
        assertEquals(SearchBack.Exit, s.back())
        assertFalse(s.searching)
        assertNull(s.type)
        // After search is closed, Back goes to Inbox, then leaves the app.
        assertEquals(SearchBack.None, s.back())
        val telegram = RailChannel("telegram", "Telegram", "telegram")
        assertEquals(HubBack.ToInbox, hubBack(s.searching, searchClosable = false, channel = telegram))
        assertEquals(HubBack.Exit, hubBack(s.searching, searchClosable = false, channel = null))
        // An open but unfocused, empty search area is closed by Back as well.
        assertEquals(HubBack.ExitSearch, hubBack(searching = false, searchClosable = true, channel = telegram))
    }

    @Test
    fun clearThenExit() {
        val s = SearchSession()
        s.focused()
        s.edit("lake")
        s.pick("media")
        s.clear()
        assertEquals("", s.query)
        assertTrue(s.searching)
        assertEquals("media", s.type)
        s.clear()
        assertTrue(s.searching)
        s.exit()
        assertFalse(s.searching)
        assertNull(s.type)
        s.edit("x")
        s.exit() // the back arrow
        assertFalse(s.searching)
        assertEquals("", s.query)
    }

    @Test
    fun railWhileSearching() {
        val s = SearchSession()
        s.edit("mirka")
        s.rail(RailTap.Filter) // a network, label or Muted keeps search, re-scoped
        assertTrue(s.searching)
        assertEquals("mirka", s.query)
        s.rail(RailTap.Destination) // Archived, Snoozed, Map… leave search
        assertFalse(s.searching)
    }

    @Test
    fun railScopesSearch() {
        assertNull(railSearchFilter(null))
        assertEquals(listOf("telegram"), railSearchFilter(RailChannel("telegram", "Telegram", "telegram"))?.networks)
        assertEquals(listOf(PhoneNetwork), railSearchFilter(RailChannel(PhoneNetwork, "Phone", PhoneNetwork))?.networks)
        assertEquals(listOf("gmail:a"), railSearchFilter(RailChannel("gmail:a", "Gmail", "gmail", accountId = "gmail:a"))?.accountIds)
        assertEquals(listOf(7L), railSearchFilter(RailChannel("label:7", "Close", "", labelId = 7))?.labelIds)
        assertEquals(true, railSearchFilter(MutedChannel)?.mutedOnly)
        val json = railJson(railSearchFilter(RailChannel("telegram", "Telegram", "telegram"))!!)
        assertEquals("[\"telegram\"]", json["networks"].toString())
        assertNull(json["label_ids"])
    }

    private fun person(id: Long, score: Double) = RankedResult(kind = "person", score = score, person = PeopleRow(id = id, displayName = "P$id"))
    private fun msg(ref: Long, score: Double, type: String = "message") =
        RankedResult(kind = "message", score = score, type = type, message = SearchHit(kind = "item", ref = ref))
    private fun hit(id: Long, score: Double, network: String, person: Long = 0) =
        LiveHit(identityId = id, personId = person, name = "L$id", network = network, accountId = "$network:1", score = score)

    @Test
    fun liveResultsMixAcrossNetworksBelowLocalMatches() {
        val local = listOf(person(1, 150.0), person(2, 70.0), msg(10, 40.0), msg(11, 20.0))
        val live = listOf(
            hit(100, 30.0, "telegram"),
            hit(101, 44.0, "linkedin"), // a connection on LinkedIn
            hit(102, 25.0, "whatsapp"),
            hit(103, 44.0, "telegram", person = 2), // already shown locally
            hit(101, 44.0, "linkedin"), // a repeat
        )
        val keys = blendSearchRows(local, live, null).map { it.key }
        assertEquals(listOf("person-1", "person-2", "live-linkedin:1-101", "msg-10", "live-telegram:1-100", "live-whatsapp:1-102", "msg-11"), keys)
    }

    @Test
    fun allResultsSeparateSavedContactsLocalHistoryAndNetworkMatches() {
        val card = PeopleRow(id = 1, identities = listOf(IdentityInfo(id = 11, network = "androidcontacts")))
        val savedAccountContact = PeopleRow(id = 2, identities = listOf(IdentityInfo(id = 12, network = "telegram",
            sources = listOf(IdentitySource(origin = "directory", relation = "address_book")))))
        val workspaceMember = PeopleRow(id = 3, avatar = "mxc://most.local/workspace-avatar",
            identities = listOf(IdentityInfo(id = 13, network = "slack",
                sources = listOf(IdentitySource(origin = "directory", relation = "member")))))
        fun row(person: PeopleRow, score: Double) = RankedResult(kind = "person", score = score, person = person)
        val rows = blendSearchRows(
            listOf(row(savedAccountContact, 70.0), row(workspaceMember, 60.0), msg(20, 40.0), row(card, 30.0)),
            listOf(hit(40, 45.0, "whatsapp"), hit(41, 40.0, "telegram"), hit(12, 44.0, "telegram")),
            null,
        )
        val sections = searchSections(rows)
        assertEquals(listOf("person-2", "person-1"), sections[SearchSection.Contacts]?.map { it.key })
        assertEquals(listOf("person-3", "msg-20"), sections[SearchSection.Local]?.map { it.key })
        assertEquals(listOf("live-whatsapp:1-40", "live-telegram:1-41"), sections[SearchSection.Network]?.map { it.key })
        assertFalse(card.copy(isSelf = true).isSavedSearchContact)
    }

    @Test
    fun photosGatherIntoOneStrip() {
        val local = listOf(person(1, 90.0), msg(5, 50.0, "media"), msg(6, 45.0), msg(7, 30.0, "media"))
        val rows = blendSearchRows(local, emptyList(), null)
        assertEquals(listOf("person-1", "media-strip", "msg-6"), rows.map { it.key })
        assertEquals(listOf(5L, 7L), (rows[1] as SearchRow.MediaStrip).results.map { it.message?.ref })
        // A chosen type lists its results as they are, without live results.
        assertEquals(listOf("msg-5", "msg-7"), blendSearchRows(listOf(msg(5, 50.0, "media"), msg(7, 30.0, "media")),
            listOf(hit(1, 40.0, "telegram")), "media").map { it.key })
    }
}
