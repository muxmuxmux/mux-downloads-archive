package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** A cookie step's failed submit and its diagnostics (login-and-health.md "Login errors"). */
class CookieFailureTest {
    @Test
    fun failureNamesTheNetworkAndTheReason() {
        val p = LoginProblem("Google sent its app download page instead of Chat, as it does for phones.")
        assertEquals("Google Chat didn't accept this sign-in. Google sent its app download page instead of Chat, as it does for phones.",
            cookieFailureMessage("Google Chat", p))
        assertEquals("Slack didn't accept this sign-in. ${LoginProblem.NO_REASON}", cookieFailureMessage("Slack", LoginProblem("  ")))
        assertTrue(cookieFailureMessage("", p).startsWith("The network didn't accept this sign-in."))
    }

    @Test
    fun fallbackButton() {
        assertEquals("Paste from desktop", fallbackButtonLabel("Paste from a desktop browser"))
        assertEquals("Token (advanced)", fallbackButtonLabel("Token (advanced)"))
    }

    @Test
    fun cookieNamesNeverCarryValues() {
        val summary = cookieNamesSummary(listOf(
            "chat.google.com" to "COMPASS=dynamite-ui=CgAQ0123; OSID=osid-1; SID=sid-1",
            "google.com" to "SID=sid-1; HSID=hsid-1; SSID=ssid-1; __Secure-1PSID=p1",
            "mail.google.com" to null,
            "chat.google.com" to "ignored=1",
        ))
        assertEquals("chat.google.com: COMPASS, OSID, SID; google.com: SID, HSID, SSID, __Secure-1PSID; mail.google.com: none", summary)
        for (value in listOf("dynamite", "CgAQ", "osid-1", "sid-1", "hsid-1", "p1")) assertFalse(value in summary, value)
    }

    @Test
    fun userAgentIsNeverCapturedFromRequests() {
        assertTrue(isUserAgentHeader(CookieSource(type = "request_header", name = "user-agent")))
        assertFalse(isUserAgentHeader(CookieSource(type = "request_header", name = "Cookie")))
        assertFalse(isUserAgentHeader(CookieSource(type = "cookie", name = "User-Agent")))
    }

    @Test
    fun fallbackIsReadFromTheStep() {
        val r = MostJson.decodeFromString(LoginStepResponse.serializer(),
            """{"login_id":"l1","fallback":{"id":"paste","name":"Paste from a desktop browser"}}""")
        assertEquals(LoginFallback("paste", "Paste from a desktop browser"), r.fallback)
        assertNull(MostJson.decodeFromString(LoginStepResponse.serializer(), """{"login_id":"l1"}""").fallback)
    }
}
