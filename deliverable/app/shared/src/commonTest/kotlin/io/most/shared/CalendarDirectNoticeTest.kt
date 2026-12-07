package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class CalendarDirectNoticeTest {
    @Test
    fun pendingAndUnconfirmedResultsAreNeverSentOrRetryable() {
        val pending = BroadcastRecipient(1, status = "accepted", itemStatus = "pending", sentTs = 100)
        assertEquals(CalendarNoticeStatus("Sending"), calendarNoticeStatus(pending))
        assertEquals(CalendarNoticeStatus("Delivery unconfirmed"), calendarNoticeStatus(pending.copy(status = "uncertain")))
        assertEquals(CalendarNoticeStatus("Sent", sent = true), calendarNoticeStatus(pending.copy(itemStatus = "sent")))
        assertTrue(calendarNoticeStatus(pending.copy(status = "failed", itemStatus = "failed")).canRetry)
        assertFalse(calendarNoticeStatus(pending.copy(status = "failed", itemStatus = "", itemNativeId = "possible")).canRetry)
    }

    @Test
    fun stalledChecksShowTheirReasonAndNeedAttention() {
        val waiting = BroadcastRecipient(2, status = "waiting", error = "checking the route")
        assertEquals(CalendarNoticeStatus("Waiting: checking the route"), calendarNoticeStatus(waiting))
        val attention = calendarNoticeStatus(waiting.copy(status = "attention", error = "the app's storage is busy"))
        assertEquals("Needs attention: the app's storage is busy", attention.text)
        assertTrue(attention.needsAttention)
        assertFalse(attention.canRetry)
    }
}
