package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class LocalSendFingerprintComparisonTest {
    @Test
    fun stockV119ComparisonsUseExactOrderedGlyphs() {
        // Independent golden: v1.19.0 VerifyPage lines 17–21 and fingerprint_alphabet.dart lines 273–295.
        // https://github.com/localsend/localsend/blob/v1.19.0/app/lib/pages/verify_page.dart#L17-L21
        // https://github.com/localsend/localsend/blob/v1.19.0/app/lib/util/fingerprint_alphabet.dart#L273-L295
        val left = "0123456789ABCDEF".repeat(4)
        val right = "FEDCBA9876543210".repeat(4)
        val expected = listOf(
            0xe153, 0xe0dd, 0xe491, 0xe297,
            0xf07cc, 0xe53d, 0xf04fd, 0xe330,
            0xe6e3, 0xe365, 0xe3ae, 0xe199,
            0xf04d9, 0xe2bb, 0xf07ba, 0xe089,
        )
        assertEquals(left + right, localSendCombinedFingerprint(right, left))
        assertEquals(260, localSendIconAlphabet.size)
        assertEquals(expected, localSendFingerprintIcons(left, right).map { it.codePoint })
        assertEquals(expected, localSendFingerprintIcons(right, left).map { it.codePoint })
        assertEquals("\uDB81\uDFCC", localSendFingerprintGlyph(0xf07cc))
    }

    @Test
    fun base260RetainsLeadingZeroIconAndRejectsIncompleteFingerprints() {
        val left = "0".repeat(62) + "8E"
        val right = "F".repeat(64)
        assertEquals(
            listOf(0, 250, 106, 228, 248, 213, 58, 99, 68, 51, 107, 75, 86, 69, 139, 217),
            localSendFingerprintDigits(left + right, 260),
        )
        assertEquals(localSendIconAlphabet.first(), localSendFingerprintIcons(left, right).first())
        assertNull(localSendCombinedFingerprint(left.dropLast(1), right))
        assertEquals(emptyList(), localSendFingerprintIcons(left, "invalid"))
    }
}
