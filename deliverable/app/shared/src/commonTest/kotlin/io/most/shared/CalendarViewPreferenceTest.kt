package io.most.shared

import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals

class CalendarViewPreferenceTest {
    @Test
    fun lastViewSurvivesCreatingANewHub() = runTest {
        val core = FakeCore()
        val first = HubChrome(Api(core), this)
        first.load()
        assertEquals(CalendarView.Schedule, first.calendarView)
        first.selectCalendarView(CalendarView.ThreeDays)
        first.selectCalendarView(CalendarView.Week)
        testScheduler.runCurrent()

        assertEquals("week", core.prefs[0L]?.get(HubChrome.CALENDAR_VIEW))
        val restarted = HubChrome(Api(core), this)
        restarted.load()
        assertEquals(CalendarView.Week, restarted.calendarView)
    }

    @Test
    fun unknownStoredModeUsesSchedule() = runTest {
        val core = FakeCore()
        Api(core).setPref(key = HubChrome.CALENDAR_VIEW, value = "future-mode")
        val chrome = HubChrome(Api(core), this)
        chrome.load()
        assertEquals(CalendarView.Schedule, chrome.calendarView)
    }
}
