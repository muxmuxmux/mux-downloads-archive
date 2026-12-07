package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

// The Snooze sheet's time math (views.md "Reminders and snooze"), as pure functions of now and the
// time zone.
class SnoozeTest {
    private val berlin = "Europe/Berlin"
    private val newYork = "America/New_York"
    private val hour = 3_600_000L

    /** Days since 1970-01-01 of a calendar date (days from civil). */
    private fun epochDay(y0: Int, m: Int, d: Int): Long {
        val y = if (m <= 2) y0 - 1 else y0
        val era = (if (y >= 0) y else y - 399) / 400
        val yoe = y - era * 400
        val mp = (m + 9) % 12
        val doy = (153 * mp + 2) / 5 + d - 1
        val doe = yoe * 365 + yoe / 4 - yoe / 100 + doy
        return era * 146_097L + doe - 719_468
    }

    private fun at(y: Int, m: Int, d: Int, h: Int, mi: Int, zone: String = berlin) = zoneMillis(epochDay(y, m, d), h, mi, zone)

    private fun presets(now: Long, zone: String = berlin) = snoozePresets(now, zone).associate { it.label to it.ts }

    private fun labels(now: Long, zone: String = berlin) =
        snoozePresets(now, zone).map { it.label to snoozeTimeLabel(it.ts, now, zone) }

    @Test
    fun mondayAfternoonOffersEveryPreset() {
        val now = at(2026, 11, 23, 14, 37) + 40_000 // Monday 14:37:40
        assertEquals(
            listOf(
                "In 1 hour" to "Today 15:37",
                "In 3 hours" to "Today 17:37",
                "This evening" to "Today 18:00",
                "Tomorrow morning" to "Tomorrow 10:00",
                "This weekend" to "Sat 10:00",
                "Next week" to "Mon 30 Nov 10:00",
            ),
            labels(now),
        )
        val p = presets(now)
        assertEquals(at(2026, 11, 23, 15, 37), p["In 1 hour"])
        assertEquals(at(2026, 11, 28, 10, 0), p["This weekend"])
        assertEquals(at(2026, 11, 30, 10, 0), p["Next week"])
    }

    @Test
    fun thisEveningOnlyBefore17() {
        assertTrue("This evening" in presets(at(2026, 11, 23, 16, 59)))
        assertFalse("This evening" in presets(at(2026, 11, 23, 17, 0)))
        assertFalse("This evening" in presets(at(2026, 11, 23, 22, 0)))
        // Late evening: In 3 hours runs into tomorrow.
        assertEquals("Tomorrow 1:00", snoozeTimeLabel(presets(at(2026, 11, 23, 22, 0))["In 3 hours"]!!, at(2026, 11, 23, 22, 0), berlin))
    }

    @Test
    fun thisWeekendMondayToThursdayOnly() {
        assertEquals(at(2026, 11, 28, 10, 0), presets(at(2026, 11, 26, 9, 0))["This weekend"]) // Thursday
        for (day in listOf(27, 28, 29)) { // Friday, Saturday, Sunday
            assertFalse("This weekend" in presets(at(2026, 11, day, 9, 0)), "day $day")
        }
        // Friday to Sunday, Next week is the coming Monday; on Sunday that is tomorrow.
        assertEquals(at(2026, 11, 30, 10, 0), presets(at(2026, 11, 27, 9, 0))["Next week"])
        val sunday = at(2026, 11, 29, 9, 0)
        assertEquals(at(2026, 11, 30, 10, 0), presets(sunday)["Next week"])
        assertEquals(presets(sunday)["Tomorrow morning"], presets(sunday)["Next week"])
        // Monday's Next week is a full week away, not today.
        assertEquals(at(2026, 12, 7, 10, 0), presets(at(2026, 11, 30, 8, 0))["Next week"])
    }

    @Test
    fun yearBoundary() {
        val now = at(2026, 12, 31, 20, 0) // Thursday
        val p = presets(now)
        assertEquals(at(2027, 1, 1, 10, 0), p["Tomorrow morning"])
        assertEquals(at(2027, 1, 2, 10, 0), p["This weekend"])
        assertEquals(at(2027, 1, 4, 10, 0), p["Next week"])
        assertEquals("Tomorrow 10:00", snoozeTimeLabel(p["Tomorrow morning"]!!, now, berlin))
        assertEquals("Mon 10:00", snoozeTimeLabel(p["Next week"]!!, now, berlin))
        assertEquals("Wed 6 Jan 2027 10:00", snoozeTimeLabel(at(2027, 1, 6, 10, 0), at(2026, 12, 30, 9, 0), berlin))
    }

    @Test
    fun presetsAcrossDaylightSaving() {
        // Berlin springs forward on 28 March 2027: Saturday 20:00 to Sunday 10:00 is 13 hours.
        val spring = at(2027, 3, 27, 20, 0)
        val tomorrow = presets(spring)["Tomorrow morning"]!!
        assertEquals(13 * hour, tomorrow - spring)
        assertEquals(10, zoneParts(tomorrow, berlin).hour)
        assertEquals(spring + hour, presets(spring)["In 1 hour"])
        // It falls back on 25 October 2026: the same span is 15 hours.
        val fall = at(2026, 10, 24, 20, 0)
        assertEquals(15 * hour, presets(fall)["Tomorrow morning"]!! - fall)
        // New York springs forward on 14 March 2027, a different day.
        val ny = at(2027, 3, 13, 20, 0, newYork)
        assertEquals(13 * hour, presets(ny, newYork)["Tomorrow morning"]!! - ny)
    }

    @Test
    fun adjustKeepsWallClockForDaysAndWeeks() {
        val sat = at(2027, 3, 27, 10, 0)
        assertEquals(at(2027, 3, 28, 10, 0), adjustSnooze(sat, SnoozeUnit.Day, 1, berlin))
        assertEquals(23 * hour, adjustSnooze(sat, SnoozeUnit.Day, 1, berlin) - sat)
        assertEquals(at(2027, 4, 3, 10, 0), adjustSnooze(sat, SnoozeUnit.Week, 1, berlin))
        assertEquals(sat, adjustSnooze(adjustSnooze(sat, SnoozeUnit.Week, 1, berlin), SnoozeUnit.Week, -1, berlin))
        // Hours are exact: 01:30 + 1 h is 03:30 on the night the clocks skip 02:00.
        val night = at(2027, 3, 28, 1, 30)
        val later = adjustSnooze(night, SnoozeUnit.Hour, 1, berlin)
        assertEquals(hour, later - night)
        assertEquals(3, zoneParts(later, berlin).hour)
        // A wall-clock time the jump skips moves forward by the gap.
        assertEquals(at(2027, 3, 28, 3, 30), adjustSnooze(at(2027, 3, 29, 2, 30), SnoozeUnit.Day, -1, berlin))
        // Autumn: + 1 d over the repeated hour is 25 hours.
        val oct = at(2026, 10, 24, 10, 0)
        assertEquals(25 * hour, adjustSnooze(oct, SnoozeUnit.Day, 1, berlin) - oct)
    }

    @Test
    fun adjustAcrossMonthAndYear() {
        assertEquals(at(2027, 2, 1, 10, 0), adjustSnooze(at(2027, 1, 31, 10, 0), SnoozeUnit.Day, 1, berlin))
        assertEquals(at(2027, 2, 28, 9, 15), adjustSnooze(at(2027, 3, 1, 9, 15), SnoozeUnit.Day, -1, berlin))
        assertEquals(at(2027, 1, 1, 10, 0), adjustSnooze(at(2026, 12, 31, 10, 0), SnoozeUnit.Day, 1, berlin))
        assertEquals(at(2026, 12, 27, 10, 0), adjustSnooze(at(2027, 1, 3, 10, 0), SnoozeUnit.Week, -1, berlin))
        assertEquals(at(2027, 1, 1, 0, 30), adjustSnooze(at(2026, 12, 31, 23, 30), SnoozeUnit.Hour, 1, berlin))
    }

    @Test
    fun minusStepsNeverReachThePast() {
        val now = at(2026, 11, 23, 14, 0)
        val inHalfAnHour = now + hour / 2
        assertFalse(canAdjustSnooze(inHalfAnHour, SnoozeUnit.Hour, -1, now, berlin))
        assertTrue(canAdjustSnooze(inHalfAnHour, SnoozeUnit.Hour, 1, now, berlin))
        val tomorrow = at(2026, 11, 24, 15, 0)
        assertTrue(canAdjustSnooze(tomorrow, SnoozeUnit.Hour, -1, now, berlin))
        assertTrue(canAdjustSnooze(tomorrow, SnoozeUnit.Day, -1, now, berlin))
        assertFalse(canAdjustSnooze(tomorrow, SnoozeUnit.Week, -1, now, berlin))
        // Exactly now is not in the future.
        assertFalse(canAdjustSnooze(now + hour, SnoozeUnit.Hour, -1, now, berlin))
    }
}
