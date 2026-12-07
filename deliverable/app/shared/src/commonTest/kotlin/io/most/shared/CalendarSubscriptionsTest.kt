package io.most.shared

import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class CalendarSubscriptionsTest {
    private val phone = WorkspaceCalendar("12", "phone", name = "Work", shown = true, writable = true)
    private val feed = WorkspaceCalendar("feed-example", name = "Workshop", shown = true, writable = true, source = "subscription")

    @Test
    fun subscriptionStaysVisibleWithoutPhonePermissionAndCannotBeWritable() {
        val workspace = CalendarWorkspace(listOf(phone, feed, feed.copy(id = "hidden", shown = false)), phone.id)
        val noPhone = workspace.forCalendarAccess(false)
        assertEquals(CalendarSourceIds(emptySet(), setOf(feed.id)), noPhone.calendarSourceIds())
        assertTrue(noPhone.writable.isEmpty())
        assertFalse(noPhone.calendars.first().writable)
        val allowed = workspace.forCalendarAccess(true)
        assertEquals(CalendarSourceIds(setOf(phone.id), setOf(feed.id)), allowed.calendarSourceIds())
        assertEquals(listOf(phone), allowed.writable)
    }

    @Test
    fun visibleMacCalendarUsesNativeReadWithItsOpaqueId() = runTest {
        val mac = MostJson.decodeFromString<WorkspaceCalendar>(
            """{"id":"mac-Y2FsZW5kYXI","account_id":"maccalendar:eventkit/source-fixture","name":"Work","shown":true}""",
        )
        val hidden = mac.copy(id = "mac-other", shown = false)
        val invalidPhone = phone.copy(id = "mac-foreign", writable = false)
        val blankMac = mac.copy(id = "")
        val workspace = CalendarWorkspace(listOf(mac, hidden, invalidPhone, blankMac, feed))
        val permitted = workspace.forCalendarAccess(true)
        assertEquals(CalendarSourceIds(setOf(mac.id), setOf(feed.id)), permitted.calendarSourceIds())
        assertTrue(permitted.writable.isEmpty())
        assertEquals(CalendarSourceIds(emptySet(), setOf(feed.id)), workspace.forCalendarAccess(false).calendarSourceIds())

        val event = CalendarOccurrence("fixture-event", mac.id, 1000L, 2000L, title = "Planning")
        val result = readCalendarSources(permitted.calendarSourceIds(),
            phone = { ids -> assertEquals(setOf(mac.id), ids); listOf(event, event.copy(calendarId = hidden.id)) },
            subscriptions = { ids -> assertEquals(setOf(feed.id), ids); emptyList() })
        assertEquals(listOf(event), result.events)
        assertFalse(result.failed)
    }

    @Test
    fun eventReadsStayScopedAndAFeedFailureKeepsNativeResults() = runTest {
        val native = CalendarOccurrence("event", phone.id, 500L, 600L, title = "Planning")
        val linked = CalendarOccurrence("event", feed.id, 500L, 600L, title = "Workshop")
        val sources = CalendarSourceIds(setOf(phone.id), setOf(feed.id))
        val both = readCalendarSources(sources,
            phone = { ids -> assertEquals(setOf(phone.id), ids); listOf(native, linked) },
            subscriptions = { ids -> assertEquals(setOf(feed.id), ids); listOf(linked, native) })
        assertEquals(listOf(native, linked), both.events)
        assertFalse(both.failed)
        val failedFeed = readCalendarSources(sources, phone = { listOf(native) }, subscriptions = { error("synthetic failure") })
        assertEquals(listOf(native), failedFeed.events)
        assertTrue(failedFeed.failed)
    }

    @Test
    fun urlInputAcceptsFeedSchemesAndStatusNeverDisplaysAPathOrQuery() {
        assertEquals("webcal://example.com/team.ics?token=example", calendarFeedLink("  webcal://example.com/team.ics?token=example  "))
        assertEquals("example.com", calendarFeedHost("https://example.com"))
        assertEquals("", calendarFeedHost("https://example.com/team.ics?token=example"))
        assertNull(calendarFeedLink("http://example.com/team.ics"))
        assertNull(calendarFeedLink("https://"))
        assertNull(calendarFeedLink("file:///example.ics"))
        assertFalse(CalendarSubscriptionAction.Add("https://example.com/?token=example").toString().contains("token"))
    }

    @Test
    fun subscriptionOccurrenceDecodesTheSharedCalendarFields() {
        val event = MostJson.decodeFromString<CalendarOccurrence>(
            """{"event_id":"feed-event","calendar_id":"feed-example","start":1000,"end":2000,"all_day":false,"title":"Workshop"}""",
        )
        assertEquals("feed-example/feed-event/1000", event.key)
        assertEquals(1000L, event.providerStart)
    }
}
