package io.most.shared

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class OneTimeCodesTest {
    private fun evt(otp: String) = Json.parseToJsonElement("""
        {"type":"item.added","conversation_id":7,"item":{"id":42,"conversation_id":7},
         "conversation":{"id":7,"title":"Revolut","network":"gmessages"},"notify":true $otp}
    """).jsonObject

    @Test
    fun parsesTheEventsCode() {
        val c = oneTimeCodeOf(evt(""","otp":{"code":"123456","display":"123 456","issuer":"Revolut","network":"gmessages","expires_at":1000,"confidence":"high","auto_copy":true}"""))!!
        assertEquals(7L, c.conversationId)
        assertEquals(42L, c.itemId)
        assertEquals("123456", c.code)
        assertEquals("123 456", c.display)
        assertEquals("Revolut · SMS", c.source)
        assertTrue(c.autoCopy)
        assertTrue(c.expired(1000))
        assertFalse(c.expired(999))
    }

    @Test
    fun noCodeWithoutOtp() {
        assertNull(oneTimeCodeOf(evt("")))
        assertNull(oneTimeCodeOf(evt(""","otp":{"code":""}""")))
    }

    @Test
    fun sourceFallsBackToTheChat() {
        val c = oneTimeCodeOf(evt(""","otp":{"code":"4521","network":"whatsapp","expires_at":5}"""))!!
        assertEquals("Revolut · WhatsApp", c.source)
        assertEquals("4521", c.display)
        assertFalse(c.autoCopy)
    }

    @Test
    fun expiryText() {
        assertEquals("Expires in 10 min", expiresInText(600_000, 0))
        assertEquals("Expires in 40 s", expiresInText(40_000, 0))
        assertEquals("", expiresInText(0, 5))
    }

    @Test
    fun handledCodesAreNotOfferedAgain() {
        val c = oneTimeCodeOf(evt(""","otp":{"code":"1234","network":"gmessages","expires_at":9999999999999}"""))!!.copy(itemId = 9001)
        OneTimeCodeState.offer(c)
        assertEquals(9001L, OneTimeCodeState.current?.itemId)
        OneTimeCodeState.handled(9001)
        assertNull(OneTimeCodeState.current)
        OneTimeCodeState.offer(c)
        assertNull(OneTimeCodeState.current)
    }
}
