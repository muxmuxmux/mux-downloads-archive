package io.most.shared

import kotlin.random.Random
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

// Send later's default time and presets, and the Send button's mode badges (views.md "Composer",
// outbound.md "Send later"), as pure functions of now and the time zone.
class SendLaterTimeTest {
    private val berlin = "Europe/Berlin"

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

    @Test
    fun earlyMorningDefaultsToNineToday() {
        // Tuesday 24 Nov 2026.
        assertEquals(at(2026, 11, 24, 9, 0), defaultSendLaterTime(at(2026, 11, 24, 6, 30), berlin))
        assertEquals(at(2026, 11, 24, 9, 0), defaultSendLaterTime(at(2026, 11, 24, 7, 59), berlin))
    }

    @Test
    fun fromEightOnDefaultsToNineTomorrow() {
        assertEquals(at(2026, 11, 25, 9, 0), defaultSendLaterTime(at(2026, 11, 24, 8, 0), berlin))
        assertEquals(at(2026, 11, 25, 9, 0), defaultSendLaterTime(at(2026, 11, 24, 8, 45), berlin))
        assertEquals(at(2026, 11, 25, 9, 0), defaultSendLaterTime(at(2026, 11, 24, 23, 50), berlin))
    }

    @Test
    fun weekendsAreNoDifferent() {
        // Saturday 28 Nov: Sunday 9:00; early Sunday: that Sunday's 9:00.
        assertEquals(at(2026, 11, 29, 9, 0), defaultSendLaterTime(at(2026, 11, 28, 14, 0), berlin))
        assertEquals(at(2026, 11, 29, 9, 0), defaultSendLaterTime(at(2026, 11, 29, 7, 0), berlin))
    }

    @Test
    fun theDefaultIsNeverInThePast() {
        var now = at(2026, 11, 23, 0, 0)
        repeat(7 * 24 * 4) {
            assertTrue(defaultSendLaterTime(now, berlin) > now)
            now += 15 * 60_000L
        }
    }

    @Test
    fun presetsAreResolvedInLocalTime() {
        val tuesday = at(2026, 11, 24, 14, 37) + 40_000
        assertEquals(
            listOf(
                "In 1 hour" to at(2026, 11, 24, 15, 37),
                "This evening" to at(2026, 11, 24, 18, 0),
                "Tomorrow 9:00" to at(2026, 11, 25, 9, 0),
                "Monday 9:00" to at(2026, 11, 30, 9, 0),
            ),
            sendLaterPresets(tuesday, berlin).map { it.label to it.ts },
        )
        // After 17:00 there is no This evening; on a Monday, Monday 9:00 is the next week's.
        val mondayNight = at(2026, 11, 30, 20, 0)
        val p = sendLaterPresets(mondayNight, berlin).associate { it.label to it.ts }
        assertFalse("This evening" in p)
        assertEquals(at(2026, 12, 7, 9, 0), p["Monday 9:00"])
        assertTrue(sendLaterPresets(mondayNight, berlin).all { it.ts > mondayNight })
    }

    @Test
    fun aPastTimeIsRefused() {
        val now = at(2026, 11, 24, 10, 0)
        assertEquals("Pick a time in the future.", sendTimeError(now - 60_000, now))
        assertEquals("Pick a time in the future.", sendTimeError(now, now))
        assertNull(sendTimeError(now + 60_000, now))
    }

    @Test
    fun exactSchedulingIsTheDefaultAndCanBeRestored() {
        val chosen = at(2026, 11, 24, 10, 0)
        val exact = SendLaterTiming(chosen)
        assertFalse(exact.randomize)
        assertEquals(chosen, exact.confirm(Random(1)).dueTs)
        assertEquals(chosen, exact.randomize(true).confirm(Random(2)).randomize(false).confirm(Random(3)).dueTs)
    }

    @Test
    fun randomConfirmationChoosesOneUniformNonnegativeOffsetAndKeepsItOnRetry() {
        val chosen = at(2026, 11, 24, 10, 0)
        val plan = SendLaterTiming(chosen, randomize = true)
        assertEquals(chosen, plan.dueTs)
        repeat(128) { seed ->
            val confirmed = plan.confirm(Random(seed))
            val expected = chosen + Random(seed).nextLong(300_001)
            assertTrue(confirmed.dueTs in chosen..chosen + 300_000L)
            assertEquals(expected, confirmed.dueTs)
            assertEquals(confirmed, confirmed.confirm(Random(seed + 1)))
            assertEquals(confirmed, confirmed.select(chosen).randomize(true))
        }
    }

    @Test
    fun selectingANewTimeCreatesANewWindow() {
        val chosen = at(2026, 11, 24, 10, 0)
        val moved = at(2026, 11, 24, 11, 0)
        val plan = SendLaterTiming(chosen, randomize = true).confirm(Random(1)).select(moved)
        assertEquals(moved, plan.dueTs)
        assertEquals(moved + Random(2).nextLong(300_001), plan.confirm(Random(2)).dueTs)
    }

    @Test
    fun translateAndSendLaterScheduleTheTranslation() {
        val ready = TranslatePreview.Ready(text = "Ahoj, uvidíme sa zajtra", from = "en", to = "sk")
        assertEquals("Ahoj, uvidíme sa zajtra", textToSchedule("Hi, see you tomorrow ", translating = true, preview = ready))
        // Never the original: without a ready translation nothing is scheduled.
        assertNull(textToSchedule("Hi", translating = true, preview = null))
        assertNull(textToSchedule("Hi", translating = true, preview = TranslatePreview.Failed("No model")))
        assertNull(textToSchedule("Hi", translating = true, preview = TranslatePreview.NeedsModels(listOf("sk"), "en", "sk")))
        // Send later alone schedules the draft.
        assertEquals("Hi", textToSchedule(" Hi ", translating = false, preview = ready))
        assertNull(textToSchedule("  ", translating = false, preview = null))
    }

    @Test
    fun sendBadgesFollowTheModes() {
        val plain = SendIconState(translate = false, later = false)
        assertFalse(plain.translateBadge || plain.clockBadge)
        assertEquals("Send", plain.description)

        val translate = SendIconState(translate = true, later = false)
        assertTrue(translate.translateBadge)
        assertFalse(translate.clockBadge)
        assertEquals("Send translation", translate.description)

        val later = SendIconState(translate = false, later = true)
        assertFalse(later.translateBadge)
        assertTrue(later.clockBadge)
        assertEquals("Schedule", later.description)

        val both = SendIconState(translate = true, later = true)
        assertTrue(both.translateBadge && both.clockBadge)
        assertEquals("Schedule translation", both.description)
    }
}
