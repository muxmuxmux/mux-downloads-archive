package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertNull

class CalendarGuestTest {
    @Test
    fun exactTypedEmailRejectsDisplayNamesMultipleAddressesAndMalformedAddresses() {
        assertEquals("Alice.Smith+events@example.com", calendarGuestEmail("  Alice.Smith+events@example.com  "))
        for (invalid in listOf("Alice <alice@example.com>", "alice@example.com,bob@example.com",
            "alice@example", ".alice@example.com", "alice..smith@example.com", "alice@-example.com")) {
            assertNull(calendarGuestEmail(invalid), invalid)
        }
    }

    @Test
    fun editOnlyAddsAndRemovesExplicitGuests() {
        val before = listOf(CalendarGuest("Alice@example.com", "Alice"), CalendarGuest("bob@example.com", "Bob"))
        val after = listOf(CalendarGuest("alice@example.com", "Alice Smith"), CalendarGuest("carol@example.com", "Carol"))
        val changes = calendarGuestDelta(before, after, setOf("owner@example.com"))
        assertEquals(setOf("bob@example.com"), changes.removed)
        assertEquals(listOf(after.last()), changes.added)
    }

    @Test
    fun organizerAndDuplicateGuestAddressesAreRejectedIgnoringCase() {
        val owner = CalendarGuest("ALICE@example.com")
        assertFailsWith<CalendarWriteProblem> { calendarGuestDelta(emptyList(), listOf(owner), setOf("alice@example.com")) }
        assertFailsWith<CalendarWriteProblem> {
            calendarGuestDelta(emptyList(), listOf(owner, CalendarGuest("alice@example.com")), emptySet())
        }
    }
}
