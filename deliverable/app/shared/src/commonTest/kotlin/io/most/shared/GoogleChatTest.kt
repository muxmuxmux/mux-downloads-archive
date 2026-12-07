package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Google Chat in the app (chat-networks.md "Google Chat"): label, real mark, colour, rail, warning. */
class GoogleChatTest {
    @Test
    fun branding() {
        assertEquals("Google Chat", networkLabel("googlechat"))
        assertEquals(BrandMarks.GoogleChat, networkGlyph("googlechat"))
        assertNotEquals(Glyphs.Generic, networkGlyph("googlechat"))
        assertNotEquals(networkColor("unknown"), networkColor("googlechat"))
        assertEquals("googlechat", simpleIconsSlug("googlechat"))
        assertEquals(androidx.compose.ui.graphics.Color(0xFF34A853), networkColours("googlechat")?.background)
    }

    @Test
    fun railChatsGroup() {
        assertEquals(RailGroup.Chats, railGroupOf(RailChannel("net:googlechat", "Google Chat", "googlechat")))
    }

    @Test
    fun identityRowsAfterLine() {
        val rows = identityRows(listOf(
            IdentityInfo(id = 1, network = "googlechat", nativeId = "100"),
            IdentityInfo(id = 2, network = "line", nativeId = "u1"),
        ))
        assertEquals(listOf("line", "googlechat"), rows.map { it.network })
    }

    @Test
    fun onlyTheChatPageIsADesktopSite() {
        // The core's step response for Google Chat's browser step (fake values).
        val resp = MostJson.decodeFromString(LoginStepResponse.serializer(), """
            {"login_id":"l1","network":"googlechat","done":false,
             "step":{"type":"cookies","step_id":"fi.mau.googlechat.cookies","cookies":{"url":"https://accounts.google.com/ServiceLogin?continue=https%3A%2F%2Fchat.google.com%2F"}},
             "desktop":{"url_pattern":"^https://chat\\.google\\.com/","user_agent":"Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/150.0.0.0",
               "url":"https://chat.google.com/",
               "app_page_pattern":"(?i)standalone app|install the google chat|play\\.google\\.com/store/apps/details\\?id=com\\.google\\.android\\.apps\\.dynamite"}}
        """.trimIndent())
        val d = resp.desktop!!
        assertTrue(d.wants("https://chat.google.com/u/0/"))
        assertTrue(!d.wants(resp.step!!.cookies!!.url))
        assertTrue(!d.wants("https://accounts.google.com/v3/signin/challenge/pwd"))
        assertTrue(d.isAppPage("Install the Google Chat standalone app"))
        assertTrue(d.isAppPage("https://play.google.com/store/apps/details?id=com.google.android.apps.dynamite&hl=en"))
        assertTrue(!d.isAppPage("Chat with Alice Example"))
        // Without a user agent nothing switches.
        assertTrue(!d.copy(userAgent = "").wants("https://chat.google.com/"))
    }

    @Test
    fun webViewStepCarriesTheAccountWarning() {
        val warning = loginStepWarning("googlechat", "cookies")
        assertEquals(GoogleChatAccountWarning, warning)
        assertTrue(warning!!.contains("whole Google account") && warning.contains("secondary Google account"))
        // The paste step shows the core's instructions, which carry the warning themselves.
        assertNull(loginStepWarning("googlechat", "user_input"))
        assertNull(loginStepWarning("linkedin", "cookies"))
    }
}
