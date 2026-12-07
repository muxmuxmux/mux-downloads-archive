package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class SelfAddressesTest {
    @Test
    fun notesSayWhereAnAddressCameFrom() {
        assertEquals("From your account", selfAddressNote(SelfAddress(network = "gmail", nativeId = "alice@example.com", account = true)))
        assertEquals("Marked by you", selfAddressNote(SelfAddress(network = "gmail", nativeId = "alice.alias@example.com", marked = true)))
        assertEquals("On 1 message you sent", selfCandidateNote(SelfAddress(nativeId = "alice.alias@example.com", messages = 1)))
        assertEquals("On 3 messages you sent", selfCandidateNote(SelfAddress(nativeId = "alice.alias@example.com", messages = 3)))
        assertEquals("A number or address on your own contact card",
            selfCandidateNote(SelfAddress(network = "androidcalllog", nativeId = "+16135550100", reason = "A number or address on your own contact card")))
    }

    @Test
    fun profileMenuMarksAndUnmarks() {
        fun selfGroup(s: ProfileMenuState) = profileMenu(s).flatten().filter {
            it in listOf(ProfileAction.ThisIsMe, ProfileAction.ThisIsntMe, ProfileAction.FromAccounts)
        }
        assertEquals(listOf(ProfileAction.ThisIsMe), selfGroup(ProfileMenuState()))
        assertEquals(listOf(ProfileAction.ThisIsntMe), selfGroup(ProfileMenuState(isSelf = true, hasThread = false, selfMarked = 2)))
        // Marks from accounts cannot be undone, and the menu says so in an item that never acts.
        assertEquals(listOf(ProfileAction.FromAccounts), selfGroup(ProfileMenuState(isSelf = true, hasThread = false, selfFromAccounts = true)))
        assertEquals(listOf(ProfileAction.ThisIsntMe, ProfileAction.FromAccounts),
            selfGroup(ProfileMenuState(isSelf = true, hasThread = false, selfMarked = 1, selfFromAccounts = true)))
        assertFalse(profileActionEnabled(ProfileAction.FromAccounts))
        assertTrue(profileActionEnabled(ProfileAction.ThisIsntMe))
    }

    @Test
    fun myAddressesIsUnderPeopleAndContacts() {
        assertEquals(SettingsSection.Contacts, SettingsSection.MyAddresses.parentSection)
        assertEquals(SettingsTarget.Page(SettingsSection.MyAddresses), settingsRoute("my-addresses"))
    }
}
