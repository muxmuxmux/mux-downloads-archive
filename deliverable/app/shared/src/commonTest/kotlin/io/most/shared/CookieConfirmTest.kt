package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The cookie step's confirmation (login-and-health.md "Confirming the account"), with fake accounts. */
class CookieConfirmTest {
    // Google Chat's picker as the core sends it: the connector uses only /u/0.
    private val google = AccountPicker(
        probe = "(async function(){return {accounts: []};})()",
        usableIndex = "0",
        switchUrl = "https://accounts.google.com/Logout?continue=",
        switchContinue = "https://accounts.google.com/ServiceLogin?continue=https%3A%2F%2Fchat.google.com%2F&Email={email}",
        isolated = true,
    )
    private val three = DetectedAccounts(
        accounts = listOf(
            DetectedAccount("0", "Alice Example", "alice@example.com"),
            DetectedAccount("1", "", "bob@example.com"),
            DetectedAccount("2", "Carol Example", "carol@example.com"),
        ),
        current = "2",
    )

    @Test
    fun messengerReconnectPrefersOnlyTheKnownBrowserForTheLinkedAccount() {
        val messenger = LoginFlow("messenger", recommended = true)
        val facebook = LoginFlow("facebook")
        val password = LoginFlow("messenger-lite", recommended = true)
        val tabs = mapOf(
            "https://www.messenger.com/" to "c_user=112; xs=fixture-x; datr=fixture-d",
            "https://www.facebook.com/" to "c_user=115; xs=fixture-x; datr=fixture-d",
        )
        val methods = listOf(messenger, facebook, password)
        assertEquals("facebook", preferredMessengerBrowserFlow("115", methods, tabs::get))
        assertEquals("messenger", preferredMessengerBrowserFlow("112", methods, tabs::get))
        assertNull(preferredMessengerBrowserFlow("116", methods, tabs::get))
        assertNull(preferredMessengerBrowserFlow("115", listOf(password)) { error("not a browser method") })
    }

    @Test
    fun messengerReconnectIgnoresIncompleteOrAmbiguousBrowserSessions() {
        val browser = listOf(LoginFlow("messenger"))
        for (header in listOf(
            "c_user=112; xs=fixture-x",
            "c_user=112; c_user=113; xs=fixture-x; datr=fixture-d",
            "c_user=112; xs=; datr=fixture-d",
        )) assertNull(preferredMessengerBrowserFlow("112", browser) { header })
        assertNull(preferredMessengerBrowserFlow("", browser) { error("no linked account") })
    }

    @Test
    fun neverSubmitsWithoutConfirmation() {
        val gate = CookieConfirmGate()
        val values = mapOf("SID" to "fake-sid", "COMPASS" to "fake-compass")
        // Every value present on a signed-in page: the step asks; it does not submit.
        assertTrue(gate.shouldAsk(values, complete = true, urlOk = true))
        assertFalse(gate.confirmed)
        // Not yet complete, or not on a signed-in page: it doesn't even ask.
        assertFalse(gate.shouldAsk(values, complete = false, urlOk = true))
        assertFalse(gate.shouldAsk(values, complete = true, urlOk = false))
        // Cancel: the same values are not asked about again, new ones are.
        gate.decline(values)
        assertFalse(gate.shouldAsk(values, complete = true, urlOk = true))
        assertTrue(gate.shouldAsk(values + ("SID" to "other-fake-sid"), complete = true, urlOk = true))
        // Only Confirm marks it confirmed; then it stops asking.
        gate.confirm()
        assertTrue(gate.confirmed)
        assertFalse(gate.shouldAsk(values + ("SID" to "third"), complete = true, urlOk = true))
        // A failed submit lets the user confirm again.
        gate.reopen()
        assertTrue(gate.shouldAsk(values + ("SID" to "third"), complete = true, urlOk = true))
    }

    @Test
    fun threeGoogleAccountsPickingTheThird() {
        // The page shows /u/2, so it is preselected.
        val pre = preselectedAccount(three, google)
        assertEquals("2", pre?.index)
        assertEquals("Carol Example (carol@example.com)", pre?.label)
        // The connector reads only /u/0: picking /u/2 signs the login browser in to only that account.
        val choice = accountChoice(google, three.accounts[2])
        assertIs<AccountChoice.SwitchTo>(choice)
        assertTrue(choice.url.startsWith("https://accounts.google.com/Logout?continue="))
        val cont = choice.url.removePrefix("https://accounts.google.com/Logout?continue=")
        assertTrue(cont.startsWith("https%3A%2F%2Faccounts.google.com%2FServiceLogin%3Fcontinue%3Dhttps%253A%252F%252Fchat.google.com%252F"), cont)
        assertTrue(cont.endsWith("%26Email%3Dcarol%2540example.com"), cont)
        // The first account is the one the connector uses: it submits as it is.
        assertEquals(AccountChoice.Submit, accountChoice(google, three.accounts[0]))
    }

    @Test
    fun withoutAPickerTheValuesAreSubmittedAsTheyAre() {
        assertEquals(AccountChoice.Submit, accountChoice(null, three.accounts[2]))
        assertEquals(AccountChoice.Submit, accountChoice(google.copy(usableIndex = ""), three.accounts[2]))
        assertEquals(AccountChoice.Submit, accountChoice(google, null))
        assertEquals("Account 3", DetectedAccount("3").label)
    }

    @Test
    fun probeResultDecodes() {
        val found = MostJson.decodeFromString(DetectedAccounts.serializer(),
            """{"accounts":[{"index":"0","email":"alice@example.com"},{"index":"1","email":"bob@example.com"}],"current":"0"}""")
        assertEquals(2, found.accounts.size)
        assertEquals("0", preselectedAccount(found, google)?.index)
    }
}
