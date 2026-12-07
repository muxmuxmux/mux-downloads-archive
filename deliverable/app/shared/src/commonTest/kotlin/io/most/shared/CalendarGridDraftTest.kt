package io.most.shared

import androidx.compose.ui.geometry.Offset
import kotlinx.serialization.json.Json
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull

class CalendarGridDraftTest {
    private val zone = "America/Toronto"
    private val spring = 20520L
    private val monday = spring + 1
    private val days = monday..monday + 2

    @Test
    fun emptySlotUsesGridGeometryAndFloorsToAQuarterHour() {
        fun draft(x: Float, y: Float, rtl: Boolean = false) =
            calendarGridDraftAt(Offset(x, y), 300f, 60f, days, rtl, zone)
        assertEquals(CalendarGridDraft(monday + 1, 555, 615), draft(135f, 569f))
        assertEquals(CalendarGridDraft(monday + 2, 555, 615), draft(35f, 569f, rtl = true))
        assertNull(draft(300f, 569f))
        assertNull(draft(100f, 1440f))
    }

    @Test
    fun lateDraftEndsAtNextMidnightAndMovesWithinVisibleDates() {
        val draft = assertNotNull(calendarGridDraftAt(Offset(10f, 1438f), 300f, 60f, days, false, zone))
        assertEquals(CalendarGridDraft(monday, 1425, 1440), draft)
        assertEquals(zoneMillis(monday + 1, 0, 0, zone), draft.times(zone)?.second)
        assertEquals(CalendarGridDraft(monday + 1, 1410, 1425), draft.adjust(1, -15, days, zone, resize = false))
        assertEquals(CalendarGridDraft(monday + 2, 1425, 1440), draft.adjust(5, 45, days, zone, resize = false))
        assertEquals(CalendarGridDraft(monday, 1425, 1440), draft.adjust(5, -45, days, zone, resize = true))
    }

    @Test
    fun moveKeepsTheDisplayedLengthAndResizeKeepsTheStart() {
        val draft = CalendarGridDraft(monday, 540, 600)
        assertEquals(CalendarGridDraft(monday + 1, 570, 630), draft.adjust(1, 30, days, zone, resize = false))
        assertEquals(CalendarGridDraft(monday, 540, 630), draft.adjust(2, 30, days, zone, resize = true))
        assertEquals(CalendarGridDraft(monday, 540, 555), draft.adjust(0, -90, days, zone, resize = true))
    }

    @Test
    fun springGapRejectsUnavailableEndpointsAndValidCrossingUsesDisplayedZone() {
        val days = spring..spring + 2
        assertNull(calendarGridDraftAt(Offset(20f, 135f), 300f, 60f, days, false, zone))
        assertNull(calendarGridDraftAt(Offset(20f, 90f), 300f, 60f, days, false, zone))
        val crossing = CalendarGridDraft(spring, 105, 180)
        val times = assertNotNull(crossing.times(zone))
        assertEquals(zoneMillis(spring, 1, 45, zone), times.first)
        assertEquals(zoneMillis(spring, 3, 0, zone), times.second)
        assertEquals(15 * 60_000L, times.second - times.first)
        assertNull(crossing.adjust(0, -30, days, zone, resize = true))
        assertNull(CalendarGridDraft(spring + 1, 135, 195).adjust(-1, 0, days, zone, resize = false))
    }

    @Test
    fun expandedDraftSurvivesRouteSerializationAndLegacyRouteStillDecodes() {
        val draft = CalendarGridDraft(monday, 1395, 1440)
        val route = calendarEventForm("fixture", CalendarWorkspace(), monday, zone, gridDraft = draft)
        val encoded = Json.encodeToString(Screen.serializer(), route)
        assertEquals(route, Json.decodeFromString(Screen.serializer(), encoded))
        assertEquals(draft, (BackStack.restore(BackStack(Screen.Hub, route).save())?.top?.screen as Screen.CalendarEventForm).gridDraft)
        val legacy = Screen.CalendarEventForm("fixture", monday, zone)
        val oldShape = Json.encodeToString(Screen.serializer(), legacy)
        assertEquals(legacy, Json.decodeFromString(Screen.serializer(), oldShape))
    }
}
