package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class CalendarDetailsTest {
    @Test
    fun participantRolesAndResponsesArePreservedWithAnOrganizerOnce() {
        val organizer = EventPerson("Alice", "alice@example.com", role = "organizer")
        val optional = EventPerson("Bob", "bob@example.com", "tentative", "optional")
        val details = CalendarOccurrenceDetails(listOf(optional, organizer, organizer.copy(email = "ALICE@example.com")))
        assertEquals(listOf(organizer, optional), calendarParticipants("alice@example.com", details))
    }

    @Test
    fun participantChatBackKeepsTheExactOccurrence() {
        val detail = Screen.CalendarEventDetails("fixture-profile", CalendarEventReference.Occurrence(
            CalendarOccurrence("repeating-event", "calendar", 1000L, 2000L), "fixture-account", "UTC",
        ))
        val stack = BackStack(Screen.Hub, detail)
        stack.push(Screen.Person(42))
        assertTrue(stack.pop())
        assertEquals(detail, stack.top.screen)
    }

    @Test
    fun eventLocationOnlyUsesAddressCoordinatesOrKnownMapLinks() {
        assertEquals("geo:0,0?q=12%20Oak%20St%20%26%20Main", placeUri(calendarMapTarget("12 Oak St & Main")!!))
        assertEquals(MapsTarget(43.5, -79.2), calendarMapTarget("geo:43.5,-79.2"))
        assertNull(calendarMapTarget("https://meet.google.com/abc-defg-hij"))
        assertNull(calendarMapTarget("javascript:alert(1)"))
        assertNull(calendarMapTarget("Remote"))
        assertEquals("https://maps.app.goo.gl/SampleLocation", calendarMapLink("https://maps.app.goo.gl/SampleLocation"))
        assertNull(calendarMapLink("https://maps.app.goo.gl.example.com/SampleLocation"))
        assertNull(calendarMapLink("https://example.com/www.google.com/maps"))
    }

    @Test
    fun inboxBindsTheExactOccurrenceAndUsesUtcCalendarDatesForAllDay() {
        val zone = "America/Toronto"
        val day = calendarDay(1_773_052_800_000L, zone)
        val localStart = zoneMillis(day, 0, 0, zone)
        val localEnd = zoneMillis(day + 1, 0, 0, zone)
        val waiting = EventPayload(calendarId = "4", eventId = "12", title = "Workshop",
            start = localStart, end = localEnd, allDay = true, uid = "example-event").inboxOccurrence(localStart, zone)
        assertEquals(day * CalendarDayMs, waiting.providerStart)
        assertEquals(CalendarDayMs, waiting.providerEnd - waiting.providerStart)
        assertTrue(inboxEventMatches(waiting.copy(title = "Updated workshop"), waiting))
        assertFalse(inboxEventMatches(waiting.copy(uid = "unrelated-event"), waiting))
        assertFalse(inboxEventMatches(waiting.copy(providerStart = waiting.providerStart + CalendarDayMs), waiting))
        assertFalse(inboxEventMatches(waiting.copy(calendarId = "5"), waiting))
    }
}
