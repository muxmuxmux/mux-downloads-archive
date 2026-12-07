package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class CalendarEventPageTest {
    @Test
    fun editorNavigationRestoresOnlyExactEventTargetAndProfile() {
        val occurrence = CalendarOccurrence("25", "5", 1_800_000_000_000, 1_800_003_600_000, false, "Workshop",
            uid = "example-event")
        val target = CalendarEventTarget("5", "example-account", "25", occurrence.uid,
            occurrence.providerStart, occurrence.providerEnd, CalendarEditScope.Exception, "revision")
        val route = Screen.CalendarEventForm("work", 20_000, "America/Toronto", target).also {
            it.initialSettings = CalendarWorkspace(listOf(WorkspaceCalendar("5", "example-account", "alice@example.com", "Work")))
        }
        val restored = BackStack.restore(BackStack(Screen.Hub, route).save())!!.top.screen as Screen.CalendarEventForm
        assertEquals(route, restored)
        assertNull(restored.initialSettings)
        assertTrue(restored.target!!.matches(occurrence))
        assertFalse(restored.target!!.matches(occurrence.copy(providerStart = occurrence.providerStart + 1000)))
        assertFalse(restored.target!!.matches(occurrence.copy(uid = "unrelated")))
    }
    @Test
    fun calendarAndChatNavigateToTheSharedDetailsPage() {
        val occurrence = CalendarOccurrence("25", "5", 1_800_000_000_000, 1_800_003_600_000,
            title = "Workshop", uid = "example-event")
        val date = Screen.CalendarDate(20_000)
        val calendarDetails = Screen.CalendarEventDetails("work",
            CalendarEventReference.Occurrence(occurrence, "fixture-account", "America/Toronto"))
        val fromCalendar = BackStack.restore(BackStack(Screen.Hub, date, calendarDetails).save())!!
        assertEquals(calendarDetails, fromCalendar.top.screen)
        assertTrue(fromCalendar.pop())
        assertEquals(date, fromCalendar.top.screen)

        val thread = Thread("fixture-thread", conversationId = 12, conversationKind = "event", title = "Workshop")
        assertEquals(Screen.CalendarEventDetails("work", CalendarEventReference.Timeline(12)),
            threadScreen(thread, profileId = "work"))
        val item = Item(id = 41, conversationId = 12, kind = "event", ts = occurrence.start)
        assertEquals(CalendarEventReference.Timeline(12, itemId = 41, timestamp = occurrence.start), item.eventReference())
    }

    @Test
    fun inboxShowsAndOpensTheSurfacedOccurrenceAcrossAZoneOffsetChange() {
        val eventZone = "America/Los_Angeles"
        val displayZone = "Asia/Tokyo"
        val beforeDay = calendarDay(1_793_016_000_000, eventZone)
        val afterDay = beforeDay + 7
        val before = EventPreview(41, zoneMillis(beforeDay, 9, 0, eventZone))
        val after = EventPreview(42, zoneMillis(afterDay, 9, 0, eventZone))
        assertEquals("1:00", calendarInboxTimeLabel(before, displayZone, before.start))
        assertEquals("2:00", calendarInboxTimeLabel(after, displayZone, after.start))
        val thread = Thread("fixture-thread", conversationId = 12, conversationKind = "event", previewEvent = after)
        assertEquals(Screen.CalendarEventDetails("work", CalendarEventReference.Timeline(12, 42, after.start)),
            threadScreen(thread, profileId = "work"))
    }

    @Test
    fun occasionArtworkRequiresARecognizableEventTitle() {
        assertEquals(EventOccasion.Birthday, calendarOccasion("Alex’s birthday (1990)"))
        assertEquals(EventOccasion.Anniversary, calendarOccasion("Anniversary: Alex and Sam"))
        assertEquals(EventOccasion.Travel, calendarOccasion("Flight to Lisbon"))
        assertNull(calendarOccasion("Birthday planning"))
        assertNull(calendarOccasion("Plan Alex’s birthday"))
        assertNull(calendarOccasion("Trip expense report"))
        assertNull(calendarOccasion("Team planning"))
    }

    @Test
    fun occurrenceAndAlertsKeepCalendarDayMeaning() {
        val zone = "America/Toronto"
        val day = calendarDay(1_800_000_000_000, zone)
        val start = zoneMillis(day, 0, 0, zone)
        val event = CalendarOccurrence("25", "5", start, zoneMillis(day + 1, 0, 0, zone),
            allDay = true, title = "Birthday", recurrenceRule = "FREQ=YEARLY;INTERVAL=1")
        assertEquals("Today" to "All day", calendarOccurrenceLabels(event, zone, start, compact = true))
        assertEquals("Today · ${calendarDayHeading(day)}" to "All day",
            calendarOccurrenceLabels(event, zone, start))
        assertEquals("Repeats yearly", calendarRecurrenceLabel(event))
        assertEquals("Repeats", calendarRecurrenceLabel(event.copy(recurrenceRule = "FREQ=YEARLY;INTERVAL=2")))
        assertEquals("2 days before at 9:00", calendarEventReminderLabel(2340, allDay = true))
        assertEquals("1 hour 30 minutes before", calendarEventReminderLabel(90, allDay = false))
        assertEquals("1 day before", calendarEventReminderLabel(1440, allDay = true))
    }

}
