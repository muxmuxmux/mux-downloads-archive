package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class ProfileFieldActionsTest {
    @Test fun dialerTakesOnlyTheDisplayedNumberWithoutPausesOrOtherCommands() {
        assertEquals("+16135550100", profileDialNumber("+1 (613) 555-0100"))
        assertEquals("211", profileDialNumber("211"))
        assertNull(profileDialNumber("613 555-0100 ext. 4"))
        assertNull(profileDialNumber("*#21#"))
    }

    @Test fun calendarKeepsExactYearsAndFindsTheNextYearlessOccurrence() {
        val march = daysFromCivil(2026, 3, 10)
        assertEquals(daysFromCivil(1992, 2, 29), profileCalendarDay("1992-02-29", march))
        assertEquals(daysFromCivil(2027, 3, 9), profileCalendarDay("--03-09", march))
        assertEquals(march, profileCalendarDay("--03-10", march))
        assertEquals(daysFromCivil(2028, 2, 29), profileCalendarDay("--02-29", march))
        assertNull(profileCalendarDay("2026-02-29", march))
        assertNull(profileCalendarDay("March maybe", march))
    }

    @Test fun postalActionRequiresAnExactUnambiguousMarker() {
        val precise = PersonMapPlace("one", "Address", 45.0, -75.0, approximate = false, address = "12 Sample Rd, Example")
        val nearby = precise.copy(id = "two", address = "13 Sample Rd, Example", approximate = true)
        val map = PersonMapFocus(1, places = listOf(precise, nearby))
        assertEquals(precise, map.exactAddress("12 Sample Rd\nExample"))
        assertNull(map.exactAddress(nearby.address))
        assertNull(map.exactAddress("Example"))
        assertNull(map.copy(places = listOf(precise, precise.copy(id = "three"))).exactAddress(precise.address))
        assertEquals(listOf(precise), map.onlyPlace("one").places)
    }
}
