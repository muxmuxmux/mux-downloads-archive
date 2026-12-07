package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The dial pad, SIM choice and in-call state (phone.md "Default phone app"). Fictional data only. */
class DialerTest {
    @Test
    fun t9MatchesWordStartsWithAccentsFolded() {
        assertEquals("25423", t9Word("Alice"))
        assertTrue(t9NameMatches("Alice Example", "254"))
        assertTrue(t9NameMatches("Alice Example", "3926"))
        assertTrue(t9NameMatches("Ľubica Šťastná", "582"))
        assertTrue(t9NameMatches("Ľubica Šťastná", "7827"))
        assertFalse(t9NameMatches("Alice Example", "99"))
        assertFalse(t9NameMatches("Bob", ""))
        assertFalse(t9NameMatches("Bob", "2*"))
    }

    @Test
    fun numberMatchesDigitsAnywhere() {
        assertTrue(numberMatches("+1 613 555 0101", "5550"))
        assertTrue(numberMatches("+1 613 555 0101", "+1613"))
        assertFalse(numberMatches("+1 613 555 0101", "999"))
        assertFalse(numberMatches("+1 613 555 0101", "+"))
    }

    @Test
    fun dialMatchesPutNumbersBeforeNames() {
        val people = listOf(
            "Alice Example" to listOf("+1 613 555 0101"),
            "Bob Example" to listOf("+1 613 555 0102", "+1 613 555 0262"),
            "No Number" to emptyList(),
        )
        val byDigits = dialMatches(people, "262")
        assertEquals(listOf(DialMatch("Bob Example", "+1 613 555 0262", true)), byDigits)
        val byName = dialMatches(people, "262")
        assertTrue(byName.none { it.name == "No Number" })
        val alice = dialMatches(people, "2542")
        assertEquals("Alice Example", alice.single().name)
        assertFalse(alice.single().byNumber)
        assertEquals(emptyList(), dialMatches(people, ""))
    }

    @Test
    fun dialableKeepsOnlyDialCharacters() {
        assertEquals("+16135550101", dialable(" +1 (613) 555-0101 "))
        assertEquals("*#06#", dialable("*#06#"))
        assertEquals("123", dialable("1+23"))
        assertEquals("555,1;2", dialable("555,1;2"))
        assertTrue(isDialPadQuery("+1613"))
        assertTrue(isDialPadQuery("*#06#"))
        assertFalse(isDialPadQuery("alice"))
        assertFalse(isDialPadQuery(""))
    }

    private val two = listOf(SimInfo("a", "Personal"), SimInfo("b", "Work", "+1 613 555 0100"))

    @Test
    fun emergencyNeverWaitsForASimSheet() {
        assertEquals(SimChoice.Android, simChoice(emergency = true, sims = two, defaultSim = null, pickSim = true))
        assertEquals(SimChoice.Android, simChoice(emergency = true, sims = two, defaultSim = "b", pickSim = false))
    }

    @Test
    fun simChoiceFollowsDefaultUnlessUserPicks() {
        assertEquals(SimChoice.Android, simChoice(false, emptyList(), null, pickSim = false))
        assertEquals(SimChoice.Use("a"), simChoice(false, two.take(1), null, pickSim = true))
        assertEquals(SimChoice.Use("b"), simChoice(false, two, "b", pickSim = false))
        assertEquals(SimChoice.Ask(two), simChoice(false, two, "b", pickSim = true))
        assertEquals(SimChoice.Ask(two), simChoice(false, two, null, pickSim = false))
        assertEquals(SimChoice.Ask(two), simChoice(false, two, "gone", pickSim = false))
        assertEquals("Work · +1 613 555 0100", simLine(two[1]))
    }

    @Test
    fun callStatusAndElapsed() {
        assertEquals("00:05", callElapsed(5))
        assertEquals("04:12", callElapsed(252))
        assertEquals("1:02:03", callElapsed(3723))
        val active = CallUi("1", "Alice", "+16135550101", CallPhase.Active, connectedAt = 1_000)
        assertEquals("01:00", callStatus(active, 61_000))
        assertEquals("Calling…", callStatus(active.copy(phase = CallPhase.Dialing), 0))
        assertEquals("On hold", callStatus(active.copy(phase = CallPhase.Holding), 0))
        assertEquals("+16135550101", callTitle(active.copy(name = "")))
        assertEquals("Unknown caller", callTitle(active.copy(name = "", number = "")))
    }

    @Test
    fun ringingAloneVersusCallWaiting() {
        val ringing = CallUi("2", "Bob", "+16135550102", CallPhase.Ringing)
        val active = CallUi("1", "Alice", "+16135550101", CallPhase.Active)
        assertEquals(ringing, onlyRinging(InCallUi(primary = ringing)))
        assertNull(callWaiting(InCallUi(primary = ringing)))
        val waiting = InCallUi(primary = active, secondary = ringing)
        assertNull(onlyRinging(waiting))
        assertEquals(ringing, callWaiting(waiting))
        assertNull(callWaiting(InCallUi(primary = active, secondary = active.copy(id = "3", phase = CallPhase.Holding))))
    }
}
