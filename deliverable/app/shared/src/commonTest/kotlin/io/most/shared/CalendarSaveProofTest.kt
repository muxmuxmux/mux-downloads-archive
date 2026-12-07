package io.most.shared

import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.long
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class CalendarSaveProofTest {
    @Test
    fun proofSendsTheNormalizedOccurrenceAndOnlyTheReviewFields() {
        val proof = CalendarSavedNoticeProof(
            CalendarNoticeSaveRequest("global", "01234567-0123-4123-8123-0123456789ab"),
            "androidcalendar:example/alice@example.com", "20", "21", "event@most.local",
            providerStart = 1_800_000_000_000L, providerEnd = 1_800_086_400_000L,
            start = 1_800_018_000_000L, end = 1_800_104_400_000L,
            allDay = true, tz = "America/Toronto", title = "Design workshop",
        )
        val params = proof.recordParams()
        assertEquals(setOf("profile_id", "calendar_account_id", "calendar_id", "event_id", "uid",
            "occurrence_start", "title", "start", "end", "all_day", "tz"), params.keys)
        assertEquals(proof.start, params.getValue("occurrence_start").jsonPrimitive.long)
        assertEquals(proof.start, params.getValue("start").jsonPrimitive.long)
        assertEquals(proof.end, params.getValue("end").jsonPrimitive.long)
        assertTrue(params.getValue("all_day").jsonPrimitive.boolean)
        assertEquals("21", params.getValue("event_id").jsonPrimitive.content)
    }
}
