package io.most.shared

import kotlinx.serialization.json.JsonPrimitive
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The mux profile's Scheduled section (mux-ai.md "Scheduled follow-ups"). Synthetic data only. */
class MuxAIFollowupsTest {
    private val list = MostJson.decodeFromString(MuxAIFollowupList.serializer(), """{
        "followups":[
          {"id":"fu_1","profile_id":"everything","instruction":"check whether Alice replied","due_ts":1796241600000,
           "zone":"America/Toronto","local":"2026-12-02T12:00","next_local":"2026-12-02T12:00","anchor":"instant",
           "context":{"conversation_ids":["7"]},"created_ts":1,"updated_ts":1,"last_run_ts":0,"runs":0,"state":"active",
           "when":"Wed, Dec 2 at 12:00 (America/Toronto)"},
          {"id":"fu_2","profile_id":"everything","instruction":"list my meetings","due_ts":1796302800000,
           "zone":"America/Toronto","local":"2026-12-03T08:00","next_local":"2026-12-03T08:00","anchor":"wall",
           "repeat":{"freq":"daily","by_day":["MO","TU","WE","TH","FR"],"by_hour":[8],"by_minute":[0]},
           "context":{},"runs":0,"state":"active","rrule":"FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR;BYHOUR=8;BYMINUTE=0"}
        ],
        "zone":"America/Toronto","now_local":"2026-12-02T10:00"}""")

    @Test
    fun decodesCoreFieldNames() {
        assertEquals(2, list.followups.size)
        val once = list.followups[0]
        assertEquals("check whether Alice replied", once.instruction)
        assertEquals("2026-12-02T12:00", once.nextLocal)
        assertNull(once.repeat)
        val daily = list.followups[1]
        assertEquals(listOf("MO", "TU", "WE", "TH", "FR"), daily.repeat?.byDay)
        assertEquals(listOf(8), daily.repeat?.byHour)
        assertEquals("2026-12-02T10:00", list.nowLocal)
    }

    @Test
    fun whenLineIsRelativeToTodayAndNamesAForeignZone() {
        val now = "2026-12-02T10:00"
        val tz = "America/Toronto"
        assertEquals("Today at 12:00", muxAIFollowupWhen(list.followups[0], now, tz))
        assertEquals("Next: Tomorrow at 08:00", muxAIFollowupWhen(list.followups[1], now, tz))
        val later = list.followups[0].copy(nextLocal = "2026-12-10T09:30")
        assertEquals("Thu, Dec 10 at 09:30", muxAIFollowupWhen(later, now, tz))
        // Saved in Toronto, shown on a phone now in Paris: the time stays Toronto's and says so.
        assertEquals("Today at 12:00 (America/Toronto)", muxAIFollowupWhen(list.followups[0], now, "Europe/Paris"))
        // Across a month and a year end.
        val newYear = list.followups[0].copy(nextLocal = "2027-01-01T00:15")
        assertEquals("Tomorrow at 00:15", muxAIFollowupWhen(newYear, "2026-12-31T23:00", tz))
        assertEquals("Fri, Jan 1, 2027 at 00:15", muxAIFollowupWhen(newYear, "2026-12-20T23:00", tz))
        assertEquals("Mon, Mar 1 at 09:00",
            muxAIFollowupWhen(list.followups[0].copy(nextLocal = "2027-03-01T09:00"), "2027-02-20T08:00", tz))
        assertEquals("Tomorrow at 09:00",
            muxAIFollowupWhen(list.followups[0].copy(nextLocal = "2028-02-29T09:00"), "2028-02-28T08:00", tz))
    }

    @Test
    fun repeatLineSaysTheRuleInWords() {
        val base = list.followups[1]
        assertEquals("Every weekday at 08:00", muxAIFollowupRepeatLine(base))
        assertNull(muxAIFollowupRepeatLine(list.followups[0]))
        fun line(r: MuxAIFollowupRepeat, runs: Int = 0) = muxAIFollowupRepeatLine(base.copy(repeat = r, runs = runs))
        assertEquals("Every Monday at 09:00", line(MuxAIFollowupRepeat("weekly", listOf("MO"), listOf(9), listOf(0))))
        assertEquals("Every day at 18:00", line(MuxAIFollowupRepeat("daily", byHour = listOf(18))))
        assertEquals("Every Monday and Wednesday at 07:15", line(MuxAIFollowupRepeat("weekly", listOf("WE", "MO"), listOf(7), listOf(15))))
        assertEquals("Every day at 08:30 and 18:30", line(MuxAIFollowupRepeat("daily", byHour = listOf(18, 8), byMinute = listOf(30))))
        assertEquals("Every weekend day at 10:00, until Dec 31, 2026",
            line(MuxAIFollowupRepeat("daily", listOf("SA", "SU"), listOf(10), until = "2026-12-31")))
        assertEquals("Every day at 09:00, 3 more runs", line(MuxAIFollowupRepeat("daily", byHour = listOf(9), count = 5), runs = 2))
        assertEquals("Every day at 09:00, 1 more run", line(MuxAIFollowupRepeat("daily", byHour = listOf(9), count = 5), runs = 4))
    }

    @Test
    fun weekdaysAndClocks() {
        assertEquals(2, muxAIWeekday(2026, 12, 2)) // a Wednesday
        assertEquals(6, muxAIWeekday(2026, 3, 8)) // a Sunday
        assertEquals(0, muxAIWeekday(2027, 3, 1)) // a Monday
        assertEquals("09:05", normalizeMuxAIClock("9:05"))
        assertEquals("23:59", normalizeMuxAIClock(" 23:59 "))
        assertNull(normalizeMuxAIClock("24:00"))
        assertNull(normalizeMuxAIClock("9am"))
        assertNull(parseMuxAIWallTime("2026-02-29T09:00"))
        assertEquals("2028-02-29", parseMuxAIWallTime("2028-02-29T09:00")?.date)
    }

    @Test
    fun editValidation() {
        val now = "2026-12-02T10:00"
        assertNull(validateMuxAIFollowupEdit("check whether Alice replied", "2026-12-03", "9:00", recurring = false, nowLocal = now))
        assertEquals("Enter what mux should do", validateMuxAIFollowupEdit("   ", "2026-12-03", "09:00", recurring = false))
        assertEquals("Keep it to 1,000 characters", validateMuxAIFollowupEdit("a".repeat(1001), "2026-12-03", "09:00", recurring = false))
        assertEquals("Enter the time as HH:MM, like 09:00", validateMuxAIFollowupEdit("x", "2026-12-03", "9", recurring = false))
        assertEquals("Enter the date as YYYY-MM-DD", validateMuxAIFollowupEdit("x", "Dec 3", "09:00", recurring = false))
        assertEquals("Enter the date as YYYY-MM-DD", validateMuxAIFollowupEdit("x", "2026-02-30", "09:00", recurring = false))
        assertEquals("That time has already passed", validateMuxAIFollowupEdit("x", "2026-12-02", "10:00", recurring = false, nowLocal = now))
        // In another zone the device's clock cannot tell; Core checks.
        assertNull(validateMuxAIFollowupEdit("x", "2026-12-02", "09:00", recurring = false, nowLocal = null))
        // A recurring follow-up changes its time of day only.
        assertNull(validateMuxAIFollowupEdit("list my meetings", "", "07:45", recurring = true))
        assertEquals("A repeating follow-up has no date", validateMuxAIFollowupEdit("x", "2026-12-03", "07:45", recurring = true))
    }

    @Test
    fun editSendsOnlyWhatChanged() {
        val once = list.followups[0]
        assertTrue(muxAIFollowupEditParams(once, "check whether Alice replied", "2026-12-02", "12:00").isEmpty())
        val text = muxAIFollowupEditParams(once, " check whether Alice or Bob replied ", "2026-12-02", "12:00")
        assertEquals(setOf("id", "instruction"), text.keys)
        assertEquals(JsonPrimitive("check whether Alice or Bob replied"), text["instruction"])
        val time = muxAIFollowupEditParams(once, once.instruction, "2026-12-02", "13:30")
        assertEquals(mapOf("id" to JsonPrimitive("fu_1"), "date" to JsonPrimitive("2026-12-02"), "time" to JsonPrimitive("13:30")), time.toMap())
        val date = muxAIFollowupEditParams(once, once.instruction, "2026-12-04", "12:00")
        assertEquals(JsonPrimitive("2026-12-04"), date["date"])
        assertEquals(JsonPrimitive("12:00"), date["time"])
        val daily = muxAIFollowupEditParams(list.followups[1], "list my meetings", "", "7:45")
        assertEquals(mapOf("id" to JsonPrimitive("fu_2"), "time" to JsonPrimitive("07:45")), daily.toMap())
    }
}
