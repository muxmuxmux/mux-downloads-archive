package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Empty states and Add more sources (graph.md "Map", "Graph page", "Add more sources"). */
class GraphSourcesTest {
    private val whatsappSyncing = Account("whatsapp:1", "chat", "whatsapp", state = "BACKFILLING")
    private val whatsappConnected = Account("whatsapp:1", "chat", "whatsapp", state = "CONNECTED")
    private val messengerConnecting = Account("messenger:1", "chat", "messenger", state = "CONNECTING")
    private val gmail = Account("gmail:alice@example.com", "email", "gmail", state = "CONNECTED")
    private val photos = Account("gphotos:1", "import", GPhotosNetwork, state = "CONNECTED")

    private fun person(id: Long, tier: String) = GraphMapPerson(id, "Person $id", lat = 45.4, lon = -75.7, tier = tier)
    private fun map(vararg people: GraphMapPerson) = GraphMapData(state = "on", people = people.associateBy { it.id.toString() })

    @Test
    fun hiddenGuessesAreCountedWhenTheToggleHidesEveryone() {
        val data = map(person(1, "guess"), person(2, "guess"))
        val note = mapEmptyNote(data, visibleMarkers = 0, guessesOn = false, busy = false, searching = false,
            focused = false, picking = false, accounts = emptyList())
        assertEquals(MapEmptyNote.HiddenGuesses(2), note)
        assertEquals("2 people placed from their phone numbers are hidden", hiddenGuessesText(2))
        assertEquals("1 person placed from their phone number is hidden", hiddenGuessesText(1))
    }

    @Test
    fun nobodyOnTheMapNamesTheNetworksStillSyncing() {
        val note = mapEmptyNote(map(), 0, guessesOn = true, busy = false, searching = false, focused = false, picking = false,
            accounts = listOf(whatsappSyncing, messengerConnecting, gmail))
        assertEquals(MapEmptyNote.Nobody("Still syncing WhatsApp, Messenger…"), note)
        assertEquals(MapEmptyNote.Nobody(null), mapEmptyNote(map(), 0, true, false, false, false, false, listOf(whatsappConnected)))
    }

    @Test
    fun noMapNoteWhileMarkersShowOrTheMapIsBusy() {
        val data = map(person(1, "guess"))
        assertNull(mapEmptyNote(data, 1, true, false, false, false, false, emptyList()))
        assertNull(mapEmptyNote(data, 0, false, busy = true, searching = false, focused = false, picking = false, accounts = emptyList()))
        assertNull(mapEmptyNote(data, 0, false, false, searching = true, focused = false, picking = false, accounts = emptyList()))
        assertNull(mapEmptyNote(data, 0, false, false, false, focused = true, picking = false, accounts = emptyList()))
        assertNull(mapEmptyNote(data, 0, false, false, false, false, picking = true, accounts = emptyList()))
        assertNull(mapEmptyNote(null, 0, false, false, false, false, false, emptyList()))
    }

    @Test
    fun growthCardShowsBelowTenPeopleWithTheButtonsThatAreOff() {
        val card = graphGrowthCard(3, wantsUnlinked = false, showMe = false, canShowMe = true, hidden = false,
            accounts = listOf(whatsappSyncing))
        assertEquals(GraphGrowthCard(showUnlinked = true, showMe = true, centred = false, syncing = "Still syncing WhatsApp…"), card)
        val on = graphGrowthCard(9, wantsUnlinked = true, showMe = true, canShowMe = true, hidden = false, accounts = emptyList())
        assertEquals(GraphGrowthCard(showUnlinked = false, showMe = false, centred = false, syncing = null), on)
        assertFalse(graphGrowthCard(2, false, false, canShowMe = false, hidden = false, accounts = emptyList())!!.showMe)
        assertNull(graphGrowthCard(GraphGrowthThreshold, false, false, true, false, emptyList()))
        assertNull(graphGrowthCard(3, false, false, true, hidden = true, accounts = emptyList()))
        assertTrue(graphGrowthCard(0, false, false, true, false, emptyList())!!.centred)
    }

    @Test
    fun sourceRowsFollowTheDeviceAndMarkConnectedOnesOn() {
        val rows = peopleSourceRows(PeopleSourceStates(deviceSources = true, contacts = ContactsAccess.NotGranted,
            calls = CallHistoryAccess.On, calendar = CalendarAccess.NotGranted, sms = PhoneSmsAccess.Unavailable,
            accounts = listOf(gmail)))
        assertEquals(listOf(
            PeopleSourceRow(PeopleSource.Contacts, false), PeopleSourceRow(PeopleSource.CallHistory, true),
            PeopleSourceRow(PeopleSource.Calendar, false), PeopleSourceRow(PeopleSource.GooglePhotos, false),
            PeopleSourceRow(PeopleSource.Email, true)), rows)
        val desktop = peopleSourceRows(PeopleSourceStates(deviceSources = false, contacts = ContactsAccess.NotGranted,
            accounts = listOf(photos)))
        assertEquals(listOf(PeopleSourceRow(PeopleSource.GooglePhotos, true), PeopleSourceRow(PeopleSource.Email, false)), desktop)
        val sms = peopleSourceRows(PeopleSourceStates(sms = PhoneSmsAccess.Off))
        assertTrue(PeopleSourceRow(PeopleSource.Sms, false) in sms)
    }

    @Test
    fun hubPromptShowsOnceAfterAChatAccountConnects() {
        val rows = peopleSourceRows(PeopleSourceStates(contacts = ContactsAccess.NotGranted))
        assertFalse(sourcesPromptShown(listOf(whatsappSyncing), "", rows))
        assertTrue(sourcesPromptShown(listOf(whatsappConnected), "", rows))
        assertTrue(sourcesPromptShown(listOf(whatsappConnected), null, rows))
        assertFalse(sourcesPromptShown(listOf(whatsappConnected), "dismissed", rows))
        assertFalse(sourcesPromptShown(listOf(whatsappConnected), "used", rows))
        assertFalse(sourcesPromptShown(listOf(gmail), "", rows))
        val allOn = rows.map { it.copy(on = true) }
        assertFalse(sourcesPromptShown(listOf(whatsappConnected), "", allOn))
    }
}
