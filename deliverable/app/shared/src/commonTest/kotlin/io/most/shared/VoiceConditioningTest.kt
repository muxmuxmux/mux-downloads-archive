package io.most.shared

import kotlin.math.abs
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class VoiceConditioningTest {
    @Test
    fun silenceDcAndLowSignalAreIneligible() {
        assertFalse(audibleVoice(FloatArray(1_000)))
        assertFalse(audibleVoice(FloatArray(1_000) { 0.25f }))
        assertFalse(audibleVoice(FloatArray(1_000) { if (it % 2 == 0) 0.0001f else -0.0001f }))
        assertFalse(audibleVoice(floatArrayOf(Float.NaN, 1f)))
        assertTrue(audibleVoice(FloatArray(1_000) { if (it % 2 == 0) 0.015f else -0.015f }))
    }

    @Test
    fun rankedIntervalsAreCappedAndRestoredToSourceOrder() {
        val tail = VoiceReferencePiece(1, 4, floatArrayOf(0.3f, -0.3f, 0.3f, -0.3f))
        val head = VoiceReferencePiece(1, 0, floatArrayOf(-0.2f, 0.2f, -0.2f, 0.2f))
        val other = VoiceReferencePiece(2, 0, floatArrayOf(0.4f, -0.4f, 0.4f, -0.4f))
        val packed = packVoiceReference(listOf(tail, head, other), maxReferenceSamples = 12, gapSamples = 2)
        assertEquals(10, packed.speechSamples)
        assertEquals(2, packed.clips)
        assertEquals(12, packed.samples.size)
        assertTrue(packed.samples[0] < 0 && packed.samples[4] > 0)
        assertEquals(listOf(0f, 0f), packed.samples.slice(8..9))
        assertTrue(packed.samples[10] > 0)
    }

    @Test
    fun bestSpeechFitsTheActualPocketPrefixIncludingPauses() {
        val rate = 16_000
        val clean = List(3) { interval ->
            VoiceReferencePiece(1, interval * 3 * rate, FloatArray(3 * rate) {
                if (it % 32 < 16) 0.1f else -0.1f
            })
        }
        val noisy = List(3) { interval ->
            VoiceReferencePiece(0, interval * 4 * rate, FloatArray(4 * rate) {
                if (it % 2 == 0) 0.25f else -0.25f
            })
        }
        val packed = packVoiceReference(clean + noisy, POCKET_REFERENCE_SECONDS * rate, rate / 5, rate)
        assertEquals(9 * rate, packed.speechSamples)
        assertEquals(1, packed.clips)
        assertEquals(9 * rate, packed.samples.size)
        // The distinctive noisy alternating samples would change the sign at the second frame.
        assertTrue(packed.samples[0] > 0 && packed.samples[1] > 0)
    }

    @Test
    fun gapIsBudgetedWhenATrimmedIntervalNoLongerReachesTheNextOne() {
        val first = VoiceReferencePiece(0, 0, FloatArray(5) { 0.1f })
        val later = VoiceReferencePiece(0, 5, FloatArray(4) { -0.1f })
        val packed = packVoiceReference(listOf(later, first), maxReferenceSamples = 8, gapSamples = 2)
        assertEquals(6, packed.speechSamples)
        assertEquals(8, packed.samples.size)
        assertEquals(listOf(0f, 0f), packed.samples.slice(2..3))
        assertTrue(packed.samples[0] > 0 && packed.samples[4] < 0)
    }

    @Test
    fun equalUnrelatedSpeakersDoNotMakeADominantVoice() {
        val speakerA = floatArrayOf(1f, 0f)
        val speakerB = floatArrayOf(0f, 1f)
        assertEquals(emptyList(), dominantVoiceIndices(listOf(speakerA, speakerB), 0.45f))
        assertEquals(listOf(0, 2, 3), dominantVoiceIndices(listOf(speakerA, speakerB, speakerA, speakerA), 0.45f))
    }

    @Test
    fun levelsAnImpulseWithoutFlatteningThePeakOrAddingDc() {
        val samples = FloatArray(200) { 0.1f }.apply { this[0] = 0.9f; this[1] = 0.6f }
        val out = packVoiceReference(listOf(VoiceReferencePiece(1, 0, samples)), 200, 0).samples
        assertTrue(out.maxOf { abs(it) } <= 0.95f)
        assertTrue(out[0] > out[1])
        assertTrue(abs(out.average()) < 0.000001)
    }
}
