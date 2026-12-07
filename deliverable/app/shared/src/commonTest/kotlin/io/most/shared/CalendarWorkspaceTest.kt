package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class CalendarWorkspaceTest {
    private val zone = "America/Toronto"
    private val sunday = calendarDay(1_772_971_200_000L, zone) // Mar 8, 2026
    private val monday = sunday + 1

    @Test
    fun allDayEndIsExclusiveAcrossDaylightSaving() {
        val start = zoneMillis(sunday, 0, 0, zone)
        val end = zoneMillis(monday, 0, 0, zone)
        val event = CalendarOccurrence("1", "work", start, end, true, "Team day")
        assertEquals(23 * 60 * 60 * 1000L, end - start)
        assertTrue(calendarOnDay(event, sunday, zone))
        assertFalse(calendarOnDay(event, monday, zone))
        assertFalse(calendarSpansDays(event, zone))
    }

    @Test
    fun monthAndWeekPlaceSpansOnTheCorrectDays() {
        assertEquals(42, calendarViewDates(CalendarView.Month, sunday).count())
        assertEquals(monday, calendarViewDates(CalendarView.Week, monday).first)
        val overnight = CalendarOccurrence("2", "personal", zoneMillis(sunday, 23, 0, zone),
            zoneMillis(monday, 9, 0, zone), false, "Train to North")
        val allDay = CalendarOccurrence("3", "work", zoneMillis(monday, 0, 0, zone),
            zoneMillis(monday + 2, 0, 0, zone), true, "Training")
        val bars = calendarBars(listOf(overnight, allDay), monday..(monday + 6), zone)
        assertEquals(listOf(0, 0), bars.map { it.first })
        assertEquals(listOf(1, 2), bars.map { it.length })
        assertEquals(listOf(0, 1), bars.map { it.lane })
    }

    @Test
    fun overlappingEventsShareColumnsAndSearchUsesCalendarText() {
        fun event(id: String, start: Int, end: Int, title: String, place: String = "") =
            CalendarOccurrence(id, "work", zoneMillis(monday, start, 0, zone), zoneMillis(monday, end, 0, zone),
                false, title, location = place)
        val planning = event("4", 8, 10, "Project planning", "Room A")
        val review = event("5", 9, 11, "Short review")
        val demo = event("6", 12, 13, "Demo")
        assertEquals(listOf(2, 2, 1), calendarTimed(listOf(planning, review, demo), zone, 28).map { it.columns })
        assertEquals(listOf(0, 1, 0), calendarTimed(listOf(planning, review, demo), zone, 28).map { it.column })
        assertTrue(calendarMatch(planning, "project room"))
        assertFalse(calendarMatch(review, "project room"))
    }

    @Test
    fun shortCardsReserveTheirVisibleHeightAndPreserveTheirEventTimes() {
        fun event(id: String, startMinute: Int, endMinute: Int) =
            CalendarOccurrence(id, "work", zoneMillis(monday, 10, startMinute, zone),
                zoneMillis(monday, 10, endMinute, zone), false, id)
        val fiveMinutes = event("Call", 0, 5)
        val next = event("Review", 7, 15)
        val late = CalendarOccurrence("Late", "work", zoneMillis(monday, 23, 58, zone),
            zoneMillis(monday + 1, 0, 0, zone), false, "Late")
        val (a, b, c) = calendarTimed(listOf(fiveMinutes, next, late), zone, 32)
        assertEquals(5, a.end - a.start)
        assertEquals(32, a.displayEnd - a.start)
        assertEquals(fiveMinutes, a.event)
        assertEquals(2, a.columns)
        assertEquals(2, b.columns)
        assertTrue(a.column != b.column)
        assertEquals(1440, c.end)
        assertEquals(32, c.displayEnd - c.start)
    }

    @Test
    fun dateNavigationFollowsTheSelectedPeriod() {
        assertEquals(monday - 28, calendarNavigationDay(CalendarView.Schedule, monday, -1))
        assertEquals(monday + 1, calendarNavigationDay(CalendarView.Day, monday, 1))
        assertEquals(monday - 3, calendarNavigationDay(CalendarView.ThreeDays, monday, -1))
        assertEquals(monday + 7, calendarNavigationDay(CalendarView.Week, monday, 1))
        val nextMonth = calendarNavigationDay(CalendarView.Month, monday, 1)
        assertEquals(4, calendarDateParts(nextMonth).month)
        assertEquals(1, calendarDateParts(nextMonth).day)
    }

    @Test
    fun yearJumpKeepsTheDisplayedMonthFromALeapDay() {
        val leapDay = calendarDay(1_709_164_800_000L, "UTC") // Feb 29, 2024
        val earlier = calendarDateParts(calendarMonthInYear(leapDay, 2020))
        val later = calendarDateParts(calendarMonthInYear(leapDay, 2027))
        assertEquals(listOf(2020, 2, 1), listOf(earlier.year, earlier.month, earlier.day))
        assertEquals(listOf(2027, 2, 1), listOf(later.year, later.month, later.day))
    }

    @Test
    fun calendarZoomRetainsTheTimeUnderADriftingPinch() {
        val scroll = calendarGridAnchor(1f, 1.5f, 520f, 104f, 124f)
        assertEquals(812f, scroll)
        assertEquals(520f, calendarGridAnchor(1.5f, 1f, scroll, 124f, 104f))
        assertEquals(490f, calendarGridAnchor(1f, 1f, 520f, 104f, 134f))
        assertEquals(CalendarGridMaxScale, calendarGridScale(2f, 999f))
        assertEquals(CalendarGridMinScale, calendarGridScale(1f, .01f))
    }

    @Test
    fun eventPickerGroupsDistinctAccountsWithTheSameCalendarName() {
        val office = WorkspaceCalendar("1", "work", "alice@example.com", "Calendar", 0xff396bd5,
            shown = true, writable = true)
        val personal = WorkspaceCalendar("2", "personal", "bob@example.com", "Calendar", 0xff16845b,
            shown = true, writable = true)
        val planning = office.copy(id = "3", name = "Planning")
        val hidden = office.copy(id = "4", shown = false)
        val readOnly = personal.copy(id = "5", writable = false)
        val phone = WorkspaceCalendar("6", "local", "", "Calendar", shown = true, writable = true)
        val settings = CalendarWorkspace(listOf(office, personal, planning, hidden, readOnly, phone), personal.id)

        val groups = calendarAccountGroups(settings.writable)
        assertEquals(listOf("alice@example.com", "bob@example.com", "Phone calendar"), groups.map { it.label })
        assertEquals(listOf(listOf(office, planning), listOf(personal), listOf(phone)), groups.map { it.calendars })
    }
}
