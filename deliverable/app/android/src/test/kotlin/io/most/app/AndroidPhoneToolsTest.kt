package io.most.app

import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AndroidPhoneToolsTest {
    @Test
    fun sensorSummaryHasNoSeries() {
        val s = sensorSummary("accelerometer", listOf(floatArrayOf(0f, 1f, 9f), floatArrayOf(2f, 3f, 10f)))
        assertEquals(2, s["samples"]!!.jsonPrimitive.content.toInt())
        assertEquals(listOf("0.0", "1.0", "9.0"), s["min"]!!.jsonArray.map { it.jsonPrimitive.content })
        assertEquals(listOf("2.0", "3.0", "10.0"), s["max"]!!.jsonArray.map { it.jsonPrimitive.content })
        assertEquals(listOf("1.0", "2.0", "9.5"), s["mean"]!!.jsonArray.map { it.jsonPrimitive.content })
        assertEquals(setOf("kind", "samples", "min", "max", "mean"), s.keys)
    }

    @Test
    fun emptyCaptureHasOnlyCount() {
        val s = sensorSummary("light", emptyList())
        assertEquals("0", s["samples"]!!.jsonPrimitive.content)
        assertNull(s["mean"])
    }

    @Test
    fun approximateLocationIsSnappedAndCoarse() {
        val shown = shownLocation(45.4215, -75.6972, 12.0, precise = false)
        assertFalse(shown.precise)
        assertEquals(2000.0, shown.accuracyM, 0.0)
        assertEquals("45.42, -75.70 (about ±2 km)", shown.text)
        assertEquals(45.42, shown.latitude, 1e-9)
        assertEquals(-75.70, shown.longitude, 1e-9)
    }

    @Test
    fun preciseLocationKeepsAccuracy() {
        val shown = shownLocation(45.4215, -75.6972, 12.0, precise = true)
        assertTrue(shown.precise)
        assertEquals(12.0, shown.accuracyM, 0.0)
        assertTrue(shown.text.startsWith("45.42150, -75.69720"))
    }
}
