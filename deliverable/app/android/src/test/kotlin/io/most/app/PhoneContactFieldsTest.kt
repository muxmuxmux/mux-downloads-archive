package io.most.app

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class PhoneContactFieldsTest {
    @Test
    fun `additional observed fields preserve labels and stay outside writable fields`() {
        val im = phoneContactReadDetail("im", "  alex@example.com  ", "  XMPP · Work  ")
        assertEquals(PhoneContactFieldValue("im", "XMPP · Work", "alex@example.com"), im)
        assertFalse(PhoneContactField.entries.any { it.kind == im?.kind })
        assertEquals(null, phoneContactReadDetail("department", "\u0000invalid"))
        assertEquals(null, phoneContactReadDetail("given_name", " "))
    }

    @Test
    fun importedPhonePreservesWrittenValueAndSeparatesNormalization() {
        val phone = PhoneContactField.PhoneNumber
        val detail = phone.detail("(613) 555-0101", "Desk", "CA", "+16135550101")
        assertEquals(PhoneContactFieldValue("phone", "Desk", "(613) 555-0101", "+16135550101"), detail)
        assertEquals("+16135550101", contactE164("+16135550101", "CA"))
        assertNull(contactE164("+16135550101 ext. 6", "CA", "+16135550101"))
        assertTrue(phone.sameValue("+16135550101", "+16135550101", "CA"))
        assertFalse(phone.sameValue("+16135550101;6", "+16135550101;7", "CA"))
    }

    @Test
    fun importerBoundsUtf8AndRetainsPostalComponents() {
        val title = PhoneContactField.Title
        assertNull(title.detail("漢".repeat(700), "", "CA"))
        assertEquals("", title.detail("Consultant", "é".repeat(42), "CA")?.label)
        assertEquals("Suite 3, Kingston, Canada", contactPostalValue(null, listOf("Suite 3", null, "Kingston", "Canada")))
        assertEquals("As saved", contactPostalValue(" As saved ", listOf("Elsewhere")))
    }

    @Test
    fun editableDatesAndWebsitesUseSupportedForms() {
        assertTrue(validContactBirthday("--02-29"))
        assertTrue(validContactBirthday("2000-02-29"))
        assertFalse(validContactBirthday("2001-02-29"))
        assertFalse(validContactBirthday("0000-01-01"))
        assertTrue(validContactWebsite("example.com/portfolio"))
        assertTrue(validContactWebsite("https://example.com/portfolio"))
        assertFalse(validContactWebsite("https://secret@example.com"))
        assertFalse(validContactWebsite("javascript:alert(1)"))
    }
}
