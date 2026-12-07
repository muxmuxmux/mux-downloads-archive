package io.most.shared

import androidx.compose.ui.graphics.Color
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertSame
import kotlin.test.assertTrue

/** Outlook in the app (email.md "Outlook"): its icon, its rail entry and its email actions. */
class OutlookTest {
    private val gmail = Account("gmail:alice.test@gmail.com", "email", "gmail", remoteName = "alice.test@gmail.com")
    private val outlook = Account("outlook:alice.test@outlook.com", "email", "outlook", remoteName = "alice.test@outlook.com")

    @Test
    fun outlookHasTheAppsOwnGlyphOnOutlookBlue() {
        assertSame(Glyphs.Outlook, networkGlyph("outlook"))
        val c = networkColours("outlook")!!
        assertEquals(Color(0xFF0078D4), c.background)
        assertEquals(Color.White, c.mark)
        assertNull(c.official) // Microsoft's logo is not bundled
        assertNull(simpleIconsSlug("outlook"))
        assertEquals("Outlook", networkLabel("outlook"))
        assertEquals("Email", chipLabel("outlook"))
    }

    @Test
    fun eachEmailAccountIsARailEntryGmailFirst() {
        val mail = railChannels(listOf(outlook, gmail)).filter { !it.accountId.isNullOrBlank() }
        assertEquals(listOf("acct:gmail:alice.test@gmail.com", "acct:outlook:alice.test@outlook.com"), mail.map { it.key })
        assertEquals("outlook", mail[1].network)
        assertEquals("alice.test@outlook.com", mail[1].label)
    }

    @Test
    fun outlookThreadsAreEmailOnly() {
        assertTrue(Thread("t", networks = listOf("outlook")).isEmailOnly())
        assertTrue(Thread("t", networks = listOf("gmail", "outlook")).isEmailOnly())
        assertFalse(Thread("t", networks = listOf("outlook", "whatsapp")).isEmailOnly())
        assertEquals("outlook", emailNetworkOf("outlook:alice.test@outlook.com"))
        assertEquals("gmail", emailNetworkOf("gmail:alice.test@gmail.com"))
        assertEquals("gmail", emailNetworkOf(""))
    }

    @Test
    fun theMenuOffersOnlyTheAccountsActions() {
        val outlookActions = listOf("archive", "delete", "read", "unread", "star", "unstar", "spam")
        val gmailActions = listOf("archive", "inbox", "delete", "read", "unread", "star", "unstar", "label", "unlabel", "move", "spam")
        assertEquals(listOf("archive", "delete", "read", "unread", "star", "unstar", "spam"),
            emailMenuEntries(outlookActions, thread = true, starred = false, archived = false, hasUserLabels = false))
        // An archived Outlook thread cannot move back to the Inbox from most.
        assertEquals(listOf("delete", "read", "unread", "unstar", "spam"),
            emailMenuEntries(outlookActions, thread = false, starred = true, archived = true, hasUserLabels = true))
        assertEquals(listOf("inbox", "delete", "read", "unread", "unstar", "label", "move", "unlabel", "spam"),
            emailMenuEntries(gmailActions, thread = true, starred = true, archived = true, hasUserLabels = true))
        // Until the account's list arrives, only what every account can do.
        assertEquals(emailMenuEntries(outlookActions, true, false, false, false), emailMenuEntries(emptyList(), true, false, false, false))
    }
}
