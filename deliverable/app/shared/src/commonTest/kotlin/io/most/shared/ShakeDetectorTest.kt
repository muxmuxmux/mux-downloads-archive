package io.most.shared

import kotlin.math.PI
import kotlin.math.sin
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** Synthetic accelerometer traces at 50 Hz (login-and-health.md "Feedback"). */
class ShakeDetectorTest {
    private val g = 9.80665f
    private val step = 20L

    private class Trace { val samples = mutableListOf<Pair<Long, FloatArray>>() }

    private fun Trace.hold(ms: Long, gravity: FloatArray, from: Long = (samples.lastOrNull()?.first ?: -step) + step,
                           extra: (Long) -> FloatArray = { floatArrayOf(0f, 0f, 0f) }): Trace {
        var t = 0L
        while (t < ms) {
            val e = extra(t)
            samples += (from + t) to floatArrayOf(gravity[0] + e[0], gravity[1] + e[1], gravity[2] + e[2])
            t += step
        }
        return this
    }

    private val upright = floatArrayOf(0f, g, 0f)
    private val flat = floatArrayOf(0f, 0f, g)

    /** True when any sample completes a shake. */
    private fun shakes(trace: Trace, sensitivity: ShakeSensitivity = ShakeSensitivity.Normal): Int {
        val d = ShakeDetector(sensitivity)
        return trace.samples.count { (t, v) -> d.sample(v[0], v[1], v[2], t) }
    }

    private fun sine(gs: Float, hz: Double, axis: Int = 0): (Long) -> FloatArray = { t ->
        FloatArray(3).also { it[axis] = (gs * g * sin(2 * PI * hz * t / 1000.0)).toFloat() }
    }

    @Test
    fun aDeliberateShakeCounts() {
        val t = Trace().hold(1000, upright).hold(1000, upright, extra = sine(3.2f, 5.0))
        assertEquals(1, shakes(t))
    }

    @Test
    fun aWeakShakeCountsOnlyOnHigh() {
        val t = Trace().hold(1000, upright).hold(1000, upright, extra = sine(2.1f, 5.0))
        assertEquals(0, shakes(t))
        assertEquals(1, shakes(t, ShakeSensitivity.High))
    }

    @Test
    fun lowNeedsMoreAndFirmer() {
        val t = Trace().hold(1000, upright).hold(500, upright, extra = sine(2.8f, 5.0))
        assertEquals(1, shakes(t))
        assertEquals(0, shakes(t, ShakeSensitivity.Low))
    }

    @Test
    fun aSlideAcrossTheTableDoesNotCount() {
        // Flat; a firm push, a glide, a firm stop.
        val t = Trace().hold(1000, flat)
            .hold(80, flat, extra = { floatArrayOf(2.8f * g, 0f, 0f) })
            .hold(200, flat)
            .hold(80, flat, extra = { floatArrayOf(-2.8f * g, 0f, 0f) })
            .hold(1000, flat)
        assertEquals(0, shakes(t))
        assertEquals(0, shakes(t, ShakeSensitivity.High))
    }

    @Test
    fun shovingThePhoneBackAndForthOnTheTableDoesNotCount() {
        val t = Trace().hold(1000, flat).hold(1000, flat, extra = sine(3.2f, 5.0))
        assertEquals(0, shakes(t))
    }

    @Test
    fun aPickUpDoesNotCount() {
        // Flat to upright over 600 ms, with the lift's jolt.
        val t = Trace().hold(1000, flat).hold(600, flat) { ms ->
            val f = ms / 600f
            floatArrayOf(0f, g * f, -g * f + if (ms < 120) 1.8f * g else 0f)
        }.hold(1000, upright)
        assertEquals(0, shakes(t))
        assertEquals(0, shakes(t, ShakeSensitivity.High))
    }

    @Test
    fun walkingWithThePhoneInAPocketDoesNotCount() {
        val t = Trace().hold(1000, upright).hold(4000, upright) { ms ->
            val step = (ms % 500) < 60
            floatArrayOf((0.3f * g * sin(2 * PI * 1.0 * ms / 1000.0)).toFloat(), if (step) 1.2f * g else 0f, 0f)
        }
        assertEquals(0, shakes(t))
        assertEquals(0, shakes(t, ShakeSensitivity.High))
    }

    @Test
    fun aTapDoesNotCount() {
        val t = Trace().hold(1000, upright).hold(20, upright, extra = { floatArrayOf(0f, 0f, 5f * g) }).hold(1000, upright)
        assertEquals(0, shakes(t))
        assertEquals(0, shakes(t, ShakeSensitivity.High))
    }

    @Test
    fun aSecondShakeRightAfterTheFirstIsIgnoredUntilTheCooldownEnds() {
        val soon = Trace().hold(1000, upright).hold(1000, upright, extra = sine(3.2f, 5.0))
            .hold(500, upright).hold(1000, upright, extra = sine(3.2f, 5.0))
        assertEquals(1, shakes(soon))
        val later = Trace().hold(1000, upright).hold(1000, upright, extra = sine(3.2f, 5.0))
            .hold(3500, upright).hold(1000, upright, extra = sine(3.2f, 5.0))
        assertEquals(2, shakes(later))
    }

    @Test
    fun sensitivityKeys() {
        assertEquals(ShakeSensitivity.Normal, ShakeSensitivity.of(null))
        assertEquals(ShakeSensitivity.Low, ShakeSensitivity.of("low"))
        assertEquals(ShakeSensitivity.Normal, ShakeSensitivity.of("bogus"))
        assertTrue(ShakeSensitivity.Low.thresholdG > ShakeSensitivity.Normal.thresholdG)
        assertFalse(ShakeSensitivity.High.reversals > ShakeSensitivity.Normal.reversals)
    }
}
