package io.most.shared

import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

/** Profiles in the UI (views.md "Profiles"): the rail in a profile, schedules and the opened scope. */
class ProfilesTest {
    private val whatsapp = RailChannel("net:whatsapp", "WhatsApp", "whatsapp")
    private val work = RailChannel("acct:gmail:work", "work@x", "gmail", accountId = "gmail:work")
    private val nadja = Thread(id = "p:42", kind = "person", personId = 42, networks = listOf("gmail"), accountIds = listOf("gmail:work"))

    @Test
    fun allUsesTheExistingEverythingProfileKey() = runTest {
        val state = ProfileState(Api(FakeCore()), this)
        assertEquals("everything", state.everything.id)
        assertEquals("All", state.everything.name)
        state.select(state.everything.id)
        assertEquals("All", state.activeProfile.name)
        assertNull(state.scopeId)
    }

    @Test
    fun onlyARealSwitchCountsForScrollingToTheTop() = runTest {
        val state = ProfileState(Api(FakeCore()), this)
        assertEquals(0, state.switches)
        state.select(state.everything.id)
        assertEquals(1, state.switches)
        state.select(state.everything.id)
        assertEquals(1, state.switches)
        state.select(GlobalProfileId)
        assertEquals(2, state.switches)
    }

    @Test
    fun railListsOnlyTheProfilesChannels() {
        assertEquals(listOf(whatsapp, work), profileRailChannels(listOf(whatsapp, work), listOf(nadja), null, null))
        assertEquals(listOf(work), profileRailChannels(listOf(whatsapp, work), listOf(nadja), "p1", null))
        // The selected channel stays, so the top bar never names a missing entry.
        assertEquals(listOf(whatsapp, work), profileRailChannels(listOf(whatsapp, work), listOf(nadja), "p1", whatsapp))
    }

    @Test
    fun aProfileOpensPersonsScopedToIt() {
        assertEquals(Screen.Person(42), threadScreen(nadja, hubScope(HubFilter(profileId = "p1"), nadja)))
        assertEquals(Screen.Person(42), threadScreen(nadja, hubScope(HubFilter(), nadja)))
    }

    @Test
    fun schedulesReadAndDescribe() {
        assertEquals(9 * 60, parseClock("09:00"))
        assertEquals(24 * 60, parseClock("24:00"))
        assertNull(parseClock("25:00"))
        assertNull(parseClock("9"))
        assertEquals("07:05", clockText(7 * 60 + 5))
        assertEquals("Mon–Fri 09:00–17:00", scheduleSummary(BusinessHours))
        assertEquals("Every day 22:00–07:00", scheduleSummary(listOf(ProfileWindow(listOf(1, 2, 3, 4, 5, 6, 7), "22:00", "07:00"))))
        assertEquals("Mon, Wed 10:00–11:00", scheduleSummary(listOf(ProfileWindow(listOf(3, 1), "10:00", "11:00"))))
    }

    @Test
    fun profileMembersSplitIntoAccountsAndPeople() {
        val p = Profile("p1", members = listOf(
            ProfileMember(key = "acct:gmail:work", mode = "include", accountId = "gmail:work"),
            ProfileMember(key = "person:whatsapp/1", mode = "include", threadId = "p:7", personId = 7),
            ProfileMember(key = "person:whatsapp/1", mode = "assign", threadId = "p:7", personId = 7),
        ))
        assertEquals(listOf("gmail:work"), p.accountIds)
        assertEquals(listOf(7L), p.personIds)
    }
}
