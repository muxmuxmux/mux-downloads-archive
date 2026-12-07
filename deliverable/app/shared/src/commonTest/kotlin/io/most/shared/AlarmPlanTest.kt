package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class AlarmPlanTest {
    @Test
    fun nothingDueCancels() {
        assertEquals(AlarmKind.Cancel, alarmKind(0, exact = true, exactAllowed = true))
        assertEquals(AlarmKind.Cancel, alarmKind(-1, exact = false, exactAllowed = false))
    }

    @Test
    fun exactOnlyWhenAskedAndAllowed() {
        assertEquals(AlarmKind.Exact, alarmKind(1_000, exact = true, exactAllowed = true))
        // A stretched connection check is inexact even when exact alarms are allowed.
        assertEquals(AlarmKind.Inexact, alarmKind(1_000, exact = false, exactAllowed = true))
    }

    @Test
    fun deniedExactAlarmsFallBackWithAWarning() {
        assertEquals(AlarmKind.Inexact, alarmKind(1_000, exact = true, exactAllowed = false))
        assertTrue(exactAlarmsLost(exact = true, exactAllowed = false))
        assertFalse(exactAlarmsLost(exact = false, exactAllowed = false))
        assertFalse(exactAlarmsLost(exact = true, exactAllowed = true))
    }
}
