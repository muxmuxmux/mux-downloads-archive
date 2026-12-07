package io.most.shared

import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class PhoneTorchAutoOffTest {
    @Test
    fun turnsOffAfterTheDelay() = runTest {
        val offs = mutableListOf<String>()
        val torch = PhoneTorchAutoOff(backgroundScope, 30_000) { offs += it }
        torch.started("0")
        runCurrent()
        advanceTimeBy(29_999); runCurrent()
        assertEquals(emptyList(), offs)
        assertTrue(torch.on)
        advanceTimeBy(2); runCurrent()
        assertEquals(listOf("0"), offs)
        assertFalse(torch.on)
    }

    @Test
    fun turningOnAgainRestartsWithoutTurningOff() = runTest {
        val offs = mutableListOf<String>()
        val torch = PhoneTorchAutoOff(backgroundScope, 30_000) { offs += it }
        torch.started("0")
        advanceTimeBy(20_000); runCurrent()
        torch.started("0")
        runCurrent()
        assertEquals(emptyList(), offs, "the replaced countdown must not turn the torch off")
        advanceTimeBy(20_000); runCurrent()
        assertEquals(emptyList(), offs)
        advanceTimeBy(10_001); runCurrent()
        assertEquals(listOf("0"), offs)
    }

    @Test
    fun stopTurnsOffOnce() = runTest {
        val offs = mutableListOf<String>()
        val torch = PhoneTorchAutoOff(backgroundScope, 30_000) { offs += it }
        torch.stop()
        assertEquals(emptyList(), offs, "stop without a running torch does nothing")
        torch.started("0")
        runCurrent()
        torch.stop()
        runCurrent()
        advanceTimeBy(31_000); runCurrent()
        assertEquals(listOf("0"), offs)
    }
}
