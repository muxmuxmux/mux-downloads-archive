package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class FeedbackRedactionTest {
    private fun r(s: String, personal: Boolean = false) = FeedbackRedactor.redact(s, personal)

    @Test
    fun masksJsonSecretFields() {
        val line = """{"level":"info","access_token":"ya29.a0AfH6SMBx","password":"hunter2","session_key":"abc","pin_code":1234,"message":"Login"}"""
        val out = r(line, personal = true)
        assertFalse("ya29" in out)
        assertFalse("hunter2" in out)
        assertFalse("\"abc\"" in out)
        assertFalse("1234" in out)
        assertTrue("\"message\":\"Login\"" in out)
        assertTrue(out.startsWith("{") && out.endsWith("}"))
    }

    @Test
    fun masksHeadersCookiesAndBearer() {
        val text = """
            Authorization: Bearer abcdefghijklmnop
            Cookie: SID=xyz123; HSID=qqq
            Set-Cookie: c_user=42; Path=/
            X-Api-Key: k-998877
            sent with token Bearer zzzzzzzzzzzzzzzz
        """.trimIndent()
        val out = r(text, personal = true)
        for (secret in listOf("abcdefghijklmnop", "xyz123", "HSID=qqq", "c_user=42", "k-998877", "zzzzzzzzzzzzzzzz")) {
            assertFalse(secret in out, "leaked $secret in:\n$out")
        }
    }

    @Test
    fun masksKeyValueSecretsInPlainText() {
        val out = r("GET /cb?code_verifier=v1v2v3&state=ok&api_key=AIza123 password=p@ss secret='s3' otp=\"9988\"", personal = true)
        for (secret in listOf("v1v2v3", "AIza123", "p@ss", "s3", "9988")) assertFalse(secret in out, "leaked $secret in $out")
        assertTrue("state=ok" in out)
    }

    @Test
    fun masksSecretsEmbeddedInJsonMessages() {
        val out = r("""{"message":"refresh failed token=abcd1234 for client"}""", personal = true)
        assertFalse("abcd1234" in out)
        assertTrue(out.endsWith("for client\"}"))
    }

    @Test
    fun masksJwtUrlCredentialsAndOpaqueKeys() {
        val jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"
        val key = "A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8S9t0UvWx"
        val out = r("jwt $jwt url https://user:pa55@imap.example.com/ key $key", personal = true)
        assertFalse(jwt in out)
        assertFalse("pa55" in out)
        assertFalse(key in out)
        assertTrue("imap.example.com" in out)
    }

    @Test
    fun secretsAreMaskedEvenWhenPersonalDataIsIncluded() {
        val out = r("""{"cookie":"datr=1","body":"See you at 5","email":"alice@example.com"}""", personal = true)
        assertFalse("datr=1" in out)
        assertTrue("See you at 5" in out)
        assertTrue("alice@example.com" in out)
    }

    @Test
    fun masksEmailsAndPhonesByDefault() {
        val out = r("from alice@example.com to bob.smith+tag@mail.example.org, call +1 613 555 0123 or (613) 555-0199, tel:+16135550100")
        for (pii in listOf("alice@example.com", "bob.smith", "555 0123", "555-0199", "6135550100")) {
            assertFalse(pii in out, "leaked $pii in $out")
        }
        assertTrue(FeedbackRedactor.EMAIL in out && FeedbackRedactor.PHONE in out)
    }

    @Test
    fun masksNumbersInsideNetworkIdentifiers() {
        val out = r("ghost @whatsapp_16135550101:mux.local and 16135550102@s.whatsapp.net")
        assertFalse("6135550101" in out)
        assertFalse("6135550102" in out)
    }

    @Test
    fun dropsMessageTextFieldsByDefault() {
        val out = r("""{"level":"debug","body":"Dinner at 8?","subject":"Hello \"there\"","message":"Message saved"}""")
        assertFalse("Dinner" in out)
        assertFalse("there" in out)
        assertTrue("\"message\":\"Message saved\"" in out)
        assertTrue("\"body\":\"${FeedbackRedactor.TEXT}\"" in out)
    }

    @Test
    fun leavesOrdinaryDiagnosticsReadable() {
        val line = """{"level":"warn","network":"telegram","time":"2026-12-02T09:27:24-05:00","attempt":3,"message":"Reconnect in 30s","error":"context deadline exceeded"}"""
        assertEquals(line, r(line))
        val logcat = "12-02 09:27:24.123  4321  4400 W MuxSync: retry 2 after 1500 ms (version 0.1.0, build 1, 802c6d9)"
        assertEquals(logcat, r(logcat))
    }

    @Test
    fun masksNamesAndIdentifiersInLogFieldsByDefault() {
        val line = """{"level":"warn","network":"whatsapp","ghost_id":"16135550123","expected_name":"Alice Example","portal_receiver":"login-1","user_ids":["a","b"],"message":"Ghost profile drifted"}"""
        val out = r(line)
        for (leak in listOf("16135550123", "Alice Example", "login-1", "\"a\"")) assertFalse(leak in out, "leaked $leak in $out")
        assertTrue("\"network\":\"whatsapp\"" in out)
        assertTrue("\"message\":\"Ghost profile drifted\"" in out)
        val kept = r(line, personal = true)
        assertTrue("Alice Example" in kept && "16135550123" in kept)
    }
}
