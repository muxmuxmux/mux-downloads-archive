package io.most.shared

import androidx.compose.ui.geometry.Offset
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

@OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
class CalendarMoveTest {
    private val zone = "America/Toronto"
    private val spring = 20_520L // March 8, 2026
    private val calendar = WorkspaceCalendar("1", "account", "alice@example.com", "Work", shown = true, writable = true)
    private val start = zoneMillis(spring - 1, 9, 7, zone)
    private val event = CalendarOccurrence("10", calendar.id, start, start + 46 * 60_000, false, "Review")

    @Test
    fun gridTargetsSnapAndMonthTargetsCrossRows() {
        fun grid(x: Float, y: Float, rtl: Boolean = false) =
            calendarMoveTarget(Offset(x, y), 300f, spring..spring + 2, 1440f, 1, 3, 60f, rtl)

        assertEquals(CalendarMoveTarget(spring + 1, 555), grid(100f, 552f))
        assertEquals(CalendarMoveTarget(spring + 2, 1425), grid(299f, 1439f))
        assertEquals(CalendarMoveTarget(spring + 2, 0), grid(0f, 0f, rtl = true))
        assertNull(grid(300f, 600f))
        assertNull(grid(5f, -1f))
        assertNull(grid(5f, 1440f))
        assertEquals(CalendarMoveTarget(spring + 9),
            calendarMoveTarget(Offset(22f, 108f), 70f, spring..spring + 41, 90f, 6, 7))
    }

    @Test
    fun timedMovePreservesElapsedDurationAndRejectsSkippedLocalTime() {
        val move = assertNotNull(calendarMoveDates(event, CalendarMoveTarget(spring, 180), spring - 1, zone))
        assertEquals(zoneMillis(spring, 3, 0, zone), move.start)
        assertEquals(event.end - event.start, move.end - move.start)
        assertNull(calendarMoveDates(event, CalendarMoveTarget(spring, 135), spring - 1, zone))
        assertNull(calendarMoveDates(event, CalendarMoveTarget(spring - 1, 547), spring - 1, zone))
        val date = assertNotNull(calendarMoveDates(event, CalendarMoveTarget(spring), spring - 1, zone))
        assertEquals(zoneMillis(spring, 9, 7, zone), date.start)
    }

    @Test
    fun allDayMoveUsesUtcDatesAndKeepsTheGrabbedSegment() {
        val allDay = event.copy(
            start = zoneMillis(spring - 1, 0, 0, zone), end = zoneMillis(spring + 1, 0, 0, zone),
            allDay = true, providerStart = (spring - 1) * CalendarDayMs, providerEnd = (spring + 1) * CalendarDayMs,
        )
        assertEquals(CalendarMoveDates(spring * CalendarDayMs, (spring + 2) * CalendarDayMs),
            calendarMoveDates(allDay, CalendarMoveTarget(spring + 1), spring, zone))
    }

    @Test
    fun cancelAndInvalidDropNeverRequestPermissionOrWriteAndConfirmWritesOnce() = runTest {
        val occurrence = option(CalendarEditScope.Occurrence)
        val writes = mutableListOf<CalendarDraft>()
        var permissions = 0
        val state = CalendarMoveState(this, { _, _ -> listOf(occurrence, option(CalendarEditScope.Series)) },
            { it }, { permissions++; true }, { writes += it })
        val target = CalendarMoveDates(event.start + 60_000, event.end + 60_000)
        assertTrue(state.begin(event, calendar))
        assertFalse(state.begin(event, calendar))
        state.drop(null)
        assertNull(state.proposal)
        assertTrue(state.begin(event, calendar))
        state.drop(target)
        advanceUntilIdle()
        assertEquals(occurrence, state.proposal?.option)
        state.cancel()
        state.confirm()
        assertEquals(0, permissions)
        assertTrue(writes.isEmpty())

        assertTrue(state.begin(event, calendar))
        state.drop(target)
        advanceUntilIdle()
        state.confirm()
        state.confirm()
        advanceUntilIdle()
        val draft = writes.single()
        assertEquals(1, permissions)
        assertEquals(occurrence, draft.edit?.option)
        assertEquals("Pacific/Auckland", draft.zone)
        assertEquals("America/Toronto", draft.endZone)
        assertEquals(target.start, draft.start)
        assertEquals(target.end, draft.end)
        assertNull(state.proposal)
    }

    @Test
    fun staleScopeRevisionOrCalendarAndSeriesOnlyNeverWrite() = runTest {
        val option = option(CalendarEditScope.Occurrence)
        var available = listOf(option)
        var visible = true
        val state = CalendarMoveState(this, { _, _ -> available }, { it.takeIf { visible } },
            { true }, { error("Unexpected calendar write") })
        val target = CalendarMoveDates(event.start + 60_000, event.end + 60_000)
        suspend fun reject(updated: List<CalendarEditOption>, shown: Boolean) {
            available = listOf(option)
            visible = true
            assertTrue(state.begin(event, calendar))
            state.drop(target)
            advanceUntilIdle()
            assertNotNull(state.proposal)
            available = updated
            visible = shown
            state.confirm()
            advanceUntilIdle()
            assertNotNull(state.error)
            assertNull(state.proposal)
            state.cancel()
        }
        reject(listOf(option.copy(revision = "changed")), true)
        reject(listOf(option(CalendarEditScope.Series)), true)
        reject(listOf(option), false)
        available = listOf(option(CalendarEditScope.Series))
        assertTrue(state.begin(event, calendar))
        state.drop(target)
        advanceUntilIdle()
        assertNull(state.proposal)
        assertNotNull(state.error)
    }

    private fun option(scope: CalendarEditScope) = CalendarEditOption(
        event, scope, "revision", calendar, event.providerStart, event.providerEnd, false,
        "Pacific/Auckland", zone, event.title, "", "", listOf(CalendarGuest("bob@example.com")),
        CalendarGuestAccess(true, "alice@example.com"), true, listOf(10),
    )
}
