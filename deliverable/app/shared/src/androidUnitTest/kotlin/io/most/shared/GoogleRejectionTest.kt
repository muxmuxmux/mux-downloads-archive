package io.most.shared

import kotlin.test.Test
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** Google's refusals to sign in inside the web view are noticed (login-and-health.md). */
class GoogleRejectionTest {
    @Test
    fun rejectionPages() {
        assertTrue(isGoogleRejection("https://accounts.google.com/v3/signin/rejected?continue=https%3A%2F%2Fchat.google.com%2F"))
        assertTrue(isGoogleRejection("https://accounts.google.com/o/oauth2/auth?error=disallowed_useragent"))
        assertFalse(isGoogleRejection("https://accounts.google.com/v3/signin/identifier?continue=https%3A%2F%2Fchat.google.com%2F"))
        assertFalse(isGoogleRejection("https://chat.google.com/u/0/"))
    }
}
