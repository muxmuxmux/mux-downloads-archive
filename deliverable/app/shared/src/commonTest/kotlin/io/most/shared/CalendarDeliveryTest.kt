package io.most.shared

import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

class CalendarDeliveryTest {
    private val zone = "UTC"
    private val day = 20_800L
    private val midnight = zoneMillis(day, 0, 0, zone)

    @Test
    fun dateOnlyEstimateJoinsCalendarWithoutProviderPermission() = runTest {
        val estimate = CalendarDeliveryEstimate(
            32, "Home order", midnight, zoneMillis(day + 1, 0, 0, zone),
            allDay = true, status = "Ordered", evidence = "Source email",
        ).occurrence()
        val result = readCalendarSources(CalendarSourceIds(emptySet(), emptySet()),
            phone = { error("No native permission") },
            subscriptions = { error("No subscription") },
            deliveries = { listOf(estimate, estimate) },
        )
        assertFalse(result.failed)
        assertEquals(listOf(estimate), result.events)
        assertTrue(estimate.isDelivery && estimate.allDay)
        assertEquals(32L, estimate.deliveryId)
        assertTrue(calendarMatch(estimate, "delivery home"))
        assertEquals(1, calendarBars(listOf(estimate), day..day, zone).single().length)
    }

    @Test
    fun overnightWindowStaysOnTimedGridAndKeepsItsDetailIdentity() {
        val next = zoneMillis(day + 1, 0, 0, zone)
        val window = CalendarDeliveryEstimate(
            33, "Night parcel", zoneMillis(day, 23, 30, zone), zoneMillis(day + 1, 1, 30, zone),
            allDay = false, status = "In transit", evidence = "Tracking service",
        ).occurrence()
        val first = assertNotNull(calendarTimedDayPart(window, day, zone))
        val second = assertNotNull(calendarTimedDayPart(window, day + 1, zone))
        assertEquals(next, first.end)
        assertEquals(next, second.start)
        assertEquals(window.deliveryId, second.deliveryId)
        assertEquals(0, calendarTimed(listOf(second), zone, minimumDisplayMinutes = 10).single().start)
        assertEquals(90, calendarTimed(listOf(second), zone, minimumDisplayMinutes = 10).single().end)
        assertNull(calendarTimedDayPart(window, day + 2, zone))
    }

    @Test
    fun aFailedNativeReadLeavesAnAvailableDeliveryVisible() = runTest {
        val estimate = CalendarDeliveryEstimate(
            34, "Parcel", midnight, midnight + 24 * 60 * 60 * 1000L,
            allDay = true, status = "In transit", evidence = "Tracking service",
        ).occurrence()
        val result = readCalendarSources(CalendarSourceIds(setOf("5"), emptySet()),
            phone = { error("Synthetic calendar failure") },
            subscriptions = { error("No subscription") },
            deliveries = { listOf(estimate) },
        )
        assertTrue(result.failed)
        assertEquals(listOf(estimate), result.events)
    }
}
