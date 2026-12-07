package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

// views.md "Person actions" and people.md "Hiding, blocking and forgetting".
class PersonActionsTest {
    @Test
    fun blockConfirmationNamesTheNetworksThatAreNotTold() {
        val text = blockInMuxText("Alice Example", listOf("whatsapp", "telegram", "gmail", "whatsapp"))
        assertTrue("WhatsApp and Telegram aren't told." in text, text)
        assertTrue("won't notify" in text, text)
        assertTrue("Unblock Alice" in text, text)
        assertTrue("Telegram isn't told." in blockInMuxText("Bob", listOf("telegram")))
        assertTrue("No network is told." in blockInMuxText("", listOf("gmail")))
    }

    @Test
    fun forgetSheetExplainsWhatIsKept() {
        assertEquals("In your contacts", forgetKeptReason(ForgetIdentity(network = "androidcontacts", kept = "card")))
        assertEquals("In your LinkedIn connections",
            forgetKeptReason(ForgetIdentity(network = "linkedin", kept = "directory", keptRelation = "connection")))
        assertEquals("From your LinkedIn import", forgetKeptReason(ForgetIdentity(network = "linkedin", kept = "import")))
        assertEquals("Has chat history", forgetKeptReason(ForgetIdentity(network = "whatsapp", kept = "history")))
        assertEquals("Found by search", forgetRemovedReason(ForgetIdentity(origins = listOf("search"))))
        assertEquals("Looked up by you", forgetRemovedReason(ForgetIdentity(origins = listOf("search", "lookup"))))
    }

    @Test
    fun historySwitchDecidesOnlyHistoryIdentities() {
        val history = ForgetIdentity(kept = "history")
        val card = ForgetIdentity(kept = "card")
        val searched = ForgetIdentity(origins = listOf("search"))
        assertTrue(forgetKeeps(history, deleteHistory = false))
        assertFalse(forgetKeeps(history, deleteHistory = true))
        assertTrue(forgetKeeps(card, deleteHistory = true))
        assertFalse(forgetKeeps(searched, deleteHistory = false))
        assertEquals("1 chat · 1 message", forgetChatsLine(listOf(ForgetChat(messages = 1))))
        assertEquals("2 chats · 48 messages", forgetChatsLine(listOf(ForgetChat(messages = 40), ForgetChat(messages = 8))))
    }

    @Test
    fun hiddenAndBlockedIsUnderPeopleAndContacts() {
        assertEquals(SettingsSection.Contacts, SettingsSection.HiddenPeople.parentSection)
        assertEquals(Screen.SettingsPage(SettingsSection.HiddenPeople), settingsRouteScreen("hidden-people"))
        assertTrue(searchSettings("blocked").any { it.key == "hidden-people" })
    }

    @Test
    fun markedLineSaysWhichMark() {
        assertEquals("Hidden", markedLine(MarkedPerson(hidden = true)))
        assertEquals("Blocked in mux", markedLine(MarkedPerson(blocked = true)))
    }
}
