package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class AvatarLetterTest {
    @Test
    fun phoneNumberTitlesAreDetected() {
        assertTrue(isPhoneTitle("+1 613-555-0123"))
        assertTrue(isPhoneTitle("(613) 555.0147"))
        assertTrue(isPhoneTitle("+16135550199"))
        assertTrue(isPhoneTitle("613 555 01"))
        // Fewer than 7 digits: a short code, not a phone number.
        assertFalse(isPhoneTitle("69877"))
        assertFalse(isPhoneTitle("123456"))
        // Any other character makes it a name.
        assertFalse(isPhoneTitle("Alice 6135550123"))
        assertFalse(isPhoneTitle("+1 613-555-0123 x2"))
        assertFalse(isPhoneTitle(""))
    }

    @Test
    fun phoneNumberShowsItsLastThreeDigits() {
        assertEquals("123", avatarLetter("+1 613-555-0123"))
        assertEquals("147", avatarLetter("(613) 555.0147"))
        assertEquals("199", avatarLetter("+16135550199"))
    }

    @Test
    fun otherTitlesShowTheirFirstCharacter() {
        assertEquals("6", avatarLetter("69877"))
        assertEquals("A", avatarLetter("alice"))
        assertEquals("A", avatarLetter("Alice 6135550123"))
        assertEquals("B", avatarLetter("(bob)"))
        assertEquals("?", avatarLetter("  "))
    }

    @Test
    fun threeDigitsGetASmallerFont() {
        assertEquals(44f / 2.4f, avatarTextSize(44f, "A"))
        assertEquals(44f / 4.2f, avatarTextSize(44f, "123"))
        assertTrue(avatarTextSize(44f, "123") < avatarTextSize(44f, "A"))
    }
}
