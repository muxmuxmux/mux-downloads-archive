package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class CalendarTest {
    // The core's devicecalendar.Payload as the event card reads it (calendar-meetings.md "Event card").
    @Test
    fun eventPayloadFromCore() {
        val item = MostJson.decodeFromString(Item.serializer(), """
            {"id":7,"conversation_id":3,"kind":"event","ts":1000,"summary":"📅 Team sync",
              "payload":{"calendar_id":"1","calendar":"Work","color":"#3366CC","event_id":"20","title":"Team sync",
                "start":1000,"end":2000,"attendees":[{"name":"Eve","email":"eve@work.com","status":"tentative"}],
                "self_status":"accepted","organized_by_me":true,"reminders":[10],"join_url":"https://zoom.us/j/1",
                "join_kind":"zoom","daily":true,"surface_at":0}}
        """.trimIndent())
        val p = item.eventPayload()!!
        assertEquals("zoom", p.joinKind)
        assertEquals(listOf(10), p.reminders)
        assertEquals(true, p.organizedByMe)
        assertEquals("Eve", p.attendees.single().name)
        assertEquals("Join Zoom", joinLabel(p.joinKind))
        assertEquals(androidx.compose.ui.graphics.Color(0xFF3366CC), parseHexColor(p.color))
        assertNull(Item(id = 1, kind = "message").eventPayload())
    }

    // A calendar account's settings: each calendar's Show and Remind switches.
    @Test
    fun calendarSettingsFromCore() {
        val s = MostJson.decodeFromString(CalendarSettings.serializer(), """
            {"reminders":false,"calendars":[{"id":"3","account_name":"me@work.com","account_type":"com.google",
              "name":"Work","color":4281558732,"owner":"me@work.com","access":700,"visible":true,"on":true,"notify":true}]}
        """.trimIndent())
        assertEquals(true, s.calendars.single().notify)
        assertEquals(false, s.reminders)
    }
}
