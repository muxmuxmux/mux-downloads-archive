package io.most.shared

import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The rotary dial's gesture math and the dial pad style (phone.md "Rotary dial"). */
class RotaryDialTest {
    @AfterTest
    fun reset() {
        DialPadStyleHook.store = null
        DialPadStyleHook.style.value = DialPadStyle.Keypad
        DialPadStyleHook.liftHintSeen.value = false
    }

    @Test
    fun holesRunCounterClockwiseFromTheStopWithOneNearestAndZeroFarthest() {
        assertEquals(30f, rotaryHoleAngle('1'))
        assertEquals(0f, rotaryHoleAngle('2'))
        assertEquals(270f, rotaryHoleAngle('5'))
        assertEquals(120f, rotaryHoleAngle('0'))
        assertEquals(30f, rotaryStopTravel('1'))
        assertEquals(300f, rotaryStopTravel('0'))
        assertEquals((1..10).map { it * 30f }, RotaryDigits.map(::rotaryStopTravel))
    }

    @Test
    fun everyHoleIsFoundByItsAngle() {
        for (d in RotaryDigits) {
            val a = rotaryHoleAngle(d)
            assertEquals(d, rotaryDigitAt(a), "centre of $d")
            assertEquals(d, rotaryDigitAt(a + 12f), "clockwise edge of $d")
            assertEquals(d, rotaryDigitAt(a - 12f), "counter-clockwise edge of $d")
            assertEquals(d, rotaryDigitAt(a + 360f), "$d a turn later")
        }
        // Between 1 and 0, under and beside the finger stop, there is no hole.
        for (a in listOf(50f, 60f, 75f, 90f, 100f)) assertNull(rotaryDigitAt(a), "no hole at $a")
    }

    @Test
    fun travelFollowsClockwiseTurnsAndClampsAtTheStop() {
        assertEquals(20f, rotaryTravel(270f, 290f, rotaryStopTravel('5')))
        // A turn past 180° is followed step by step.
        var travel = 0f
        for (step in 1..25) travel = rotaryTravel(120f, 120f + step * 12f, rotaryStopTravel('0'), travel)
        assertEquals(300f, travel)
        // Turning on past the stop stays at the stop.
        assertEquals(150f, rotaryTravel(270f, 70f, rotaryStopTravel('5'), 140f))
        // Counter-clockwise is nothing.
        assertEquals(0f, rotaryTravel(270f, 240f, rotaryStopTravel('5')))
        assertEquals(0f, rotaryTravel(30f, 0f, rotaryStopTravel('1')))
    }

    @Test
    fun aReleaseEntersTheDigitOnlyAtItsStop() {
        for (d in RotaryDigits) {
            val stop = rotaryStopTravel(d)
            assertEquals(d, rotaryDigitOnRelease(d, stop), "$d at the stop")
            assertEquals(d, rotaryDigitOnRelease(d, stop - RotaryStopTolerance), "$d within the tolerance")
            assertNull(rotaryDigitOnRelease(d, stop - 10f), "$d short of the stop")
            assertNull(rotaryDigitOnRelease(d, 0f), "$d not turned")
        }
        // A counter-clockwise drag clamps to 0 and enters nothing.
        assertNull(rotaryDigitOnRelease('3', rotaryTravel(330f, 300f, rotaryStopTravel('3'))))
    }

    @Test
    fun theHandsetCallsOnlyPastTheThreshold() {
        assertTrue(handsetLiftCalls(72f, 72f))
        assertTrue(handsetLiftCalls(140f, 72f))
        assertFalse(handsetLiftCalls(71.9f, 72f))
        assertFalse(handsetLiftCalls(0f, 72f))
        assertFalse(handsetLiftCalls(10f, 0f))
    }

    @Test
    fun callShowsWithKeysAndWithRotaryOnlyForTouchExploration() {
        assertTrue(dialCallButtonVisible(DialPadStyle.Keypad, touchExploration = false))
        assertTrue(dialCallButtonVisible(DialPadStyle.Keypad, touchExploration = true))
        assertFalse(dialCallButtonVisible(DialPadStyle.Rotary, touchExploration = false))
        assertTrue(dialCallButtonVisible(DialPadStyle.Rotary, touchExploration = true))
    }

    @Test
    fun styleDefaultsToKeypadAndIsSaved() {
        assertEquals(DialPadStyle.Keypad, DialPadStyleHook.style.value)
        assertEquals(DialPadStyle.Keypad, DialPadStyle.fromKey(null))
        assertEquals(DialPadStyle.Keypad, DialPadStyle.fromKey("dial-o-matic"))
        assertEquals(DialPadStyle.Rotary, DialPadStyle.fromKey("rotary"))
        val saved = mutableListOf<String>()
        DialPadStyleHook.store = object : DialPadStyleStore {
            override fun saveStyle(style: DialPadStyle) { saved += style.key }
            override fun saveLiftHintSeen() { saved += "hint" }
        }
        DialPadStyleHook.choose(DialPadStyle.Rotary)
        assertEquals(DialPadStyle.Rotary, DialPadStyleHook.style.value)
        assertEquals(listOf("rotary"), saved)
    }

    @Test
    fun theLiftHintIsRetiredOnceAndSaved() {
        val saved = mutableListOf<String>()
        DialPadStyleHook.store = object : DialPadStyleStore {
            override fun saveStyle(style: DialPadStyle) { saved += style.key }
            override fun saveLiftHintSeen() { saved += "hint" }
        }
        assertFalse(DialPadStyleHook.liftHintSeen.value)
        DialPadStyleHook.markLiftHintSeen()
        DialPadStyleHook.markLiftHintSeen()
        assertTrue(DialPadStyleHook.liftHintSeen.value)
        assertEquals(listOf("hint"), saved)
    }
}
