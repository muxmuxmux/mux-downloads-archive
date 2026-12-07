package io.most.shared

import java.math.BigInteger
import java.security.MessageDigest

internal actual fun localSendFingerprintDigits(combined: String, alphabetSize: Int): List<Int> {
    val prefix = MessageDigest.getInstance("SHA-256").digest(combined.encodeToByteArray()).copyOf(16)
    val radix = BigInteger.valueOf(alphabetSize.toLong())
    var remaining = BigInteger(1, prefix)
    return List(16) {
        val (quotient, remainder) = remaining.divideAndRemainder(radix)
        remaining = quotient
        remainder.toInt()
    }.asReversed()
}

internal actual fun localSendFingerprintGlyph(codePoint: Int): String = String(Character.toChars(codePoint))
