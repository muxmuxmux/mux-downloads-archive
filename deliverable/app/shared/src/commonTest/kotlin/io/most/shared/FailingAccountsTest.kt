package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class FailingAccountsTest {
    private fun acc(id: String, state: String, attention: AccountAttention? = null, network: String = "whatsapp") =
        Account(id = id, network = network, state = state, attention = attention)

    private val mixed = listOf(
        acc("a", "CONNECTED"),
        acc("b", "BAD_CREDENTIALS", AccountAttention("bad_credentials", "Logged out by the network", "relogin")),
        acc("c", "TRANSIENT_DISCONNECT"),
        acc("d", "TRANSIENT_DISCONNECT", AccountAttention("stuck", "Not connected for 2 h", "reconnect")),
        // A bridge installed with no login: red by its state, but the core does not count it.
        acc("e", "UNCONFIGURED", network = "irc"),
        // Google Photos is connected, and waits for a sign-in.
        acc("g", "CONNECTED", AccountAttention("gphotos_sign_in", "Sign in to continue the export", "gphotos_sign_in"), network = GPhotosNetwork),
    )

    @Test
    fun theHubCountEqualsTheRedRowsOnAccounts() {
        val red = mixed.count { accountHealth(it).level == HealthLevel.Bad }
        assertEquals(3, failingAccountCount(mixed))
        assertEquals(red, failingAccountCount(mixed))
        for (a in mixed) assertEquals(accountFailing(a), accountHealth(a).level == HealthLevel.Bad, a.id)
    }

    @Test
    fun legacyImportAttentionKeepsConnectedAccountsOutOfAccountBadges() {
        val imports = listOf("instagram", "linkedin", "messenger").map { network ->
            acc("$network:fixture", "CONNECTED",
                AccountAttention("export_error", "Export import needs attention", "account_export"), network)
        }
        for (account in imports) {
            assertFalse(accountFailing(account))
            assertEquals(HealthLevel.Good, accountHealth(account).level)
            assertEquals("Connected", accountHealth(account).label)
        }
        assertEquals(OverflowDot.None, overflowDot(failingAccountCount(imports), suggestionCount = 0))
        assertEquals(1, failingAccountCount(imports + mixed[1]))
    }

    @Test
    fun aRedRowSaysWhyAndOffersItsFix() {
        val photos = accountHealth(mixed.last())
        assertEquals(HealthLevel.Bad, photos.level)
        assertEquals("Sign in to continue the export", photos.label)
        assertEquals("Sign in again", attentionFixLabel("gphotos_sign_in"))
        assertEquals("Not connected for 2 h", accountHealth(mixed[3]).label)
        assertTrue(accountHealth(mixed[1]).relogin)
    }

    @Test
    fun phoneContactsRetryUsesReadAccessAndAppearsInMore() {
        val failure = acc("androidcontacts:device", "UNKNOWN_ERROR",
            AccountAttention("contacts_sync_error", "Contact sync failed", "contacts_sync"), "androidcontacts")
        val request = PhoneContactsHook.request
        val resync = PhoneContactsHook.resync
        try {
            var asked = 0
            var synced = 0
            PhoneContactsHook.request = { asked++ }
            PhoneContactsHook.resync = { synced++ }
            assertEquals(OverflowDot.Failing, overflowDot(failingAccountCount(listOf(failure)), suggestionCount = 0))
            assertEquals("Contact sync failed", accountHealth(failure).label)
            assertEquals(null, phoneContactsFix(failure.copy(id = "maccontacts:device", network = "maccontacts"), ContactsAccess.On, syncing = false))
            requireNotNull(phoneContactsFix(failure, ContactsAccess.NotGranted, syncing = false)).let { fix ->
                assertEquals("Use phone contacts", fix.label)
                fix.run()
            }
            requireNotNull(phoneContactsFix(failure, ContactsAccess.On, syncing = false)).let { fix ->
                assertEquals("Retry sync", fix.label)
                fix.run()
            }
            val waiting = requireNotNull(phoneContactsFix(failure, ContactsAccess.On, syncing = true))
            assertEquals("Syncing…", waiting.label)
            assertFalse(waiting.enabled)
            assertEquals(1, asked)
            assertEquals(1, synced)
            val healthy = failure.copy(state = "CONNECTED", attention = null)
            assertEquals("Sync now", phoneContactsFix(healthy, ContactsAccess.On, syncing = false)?.label)
            assertEquals(OverflowDot.None, overflowDot(failingAccountCount(listOf(healthy)), suggestionCount = 0))
        } finally {
            PhoneContactsHook.request = request
            PhoneContactsHook.resync = resync
        }
    }

    @Test
    fun whatTheCoreDoesNotCountIsNotRed() {
        // A short reconnect stays amber; an installed network with no login is grey, not red.
        assertEquals(HealthLevel.Busy, accountHealth(mixed[2]).level)
        assertEquals(HealthLevel.Unknown, accountHealth(mixed[4]).level)
        assertFalse(accountFailing(mixed[4]))
        assertEquals(0, failingAccountCount(listOf(acc("x", "CONNECTED"), acc("y", "CONNECTING"))))
    }

    @Test
    fun googlePhotosSignInSkipsExpiredAndCompletedExports() {
        val live = GPhotosExport(id = "x1")
        val old = GPhotosExport(id = "x0", expired = true)
        fun part(export: String, state: String) = GPhotosPart(exportId = export, state = state)
        assertEquals("x1", signInExport(GPhotosStatus(exports = listOf(live, old), parts = listOf(part("x0", "sign_in"), part("x1", "sign_in"))))?.id)
        assertEquals(null, signInExport(GPhotosStatus(exports = listOf(live, old), parts = listOf(part("x0", "sign_in"), part("x1", "queued")))))
        assertEquals(null, signInExport(GPhotosStatus(
            exports = listOf(live.copy(parts = 2, done = 2)),
            parts = listOf(part("x1", "sign_in")),
            auto = mapOf("x1" to "sign_in"),
        )))
    }

    @Test
    fun redWinsOverTheSuggestionDot() {
        assertEquals(OverflowDot.None, overflowDot(failingAccounts = 0, suggestionCount = 0))
        assertEquals(OverflowDot.Suggestions, overflowDot(failingAccounts = 0, suggestionCount = 3))
        assertEquals(OverflowDot.Failing, overflowDot(failingAccounts = 1, suggestionCount = 0))
        assertEquals(OverflowDot.Failing, overflowDot(failingAccounts = 2, suggestionCount = 3))
    }

    @Test
    fun theAttentionArrivesFromTheCore() {
        val a = MostJson.decodeFromString(Account.serializer(),
            """{"id":"whatsapp:1","state":"BAD_CREDENTIALS","attention":{"reason":"bad_credentials","text":"Logged out by the network","fix":"relogin"}}""")
        assertEquals(AccountAttention("bad_credentials", "Logged out by the network", "relogin"), a.attention)
        assertFalse(accountFailing(MostJson.decodeFromString(Account.serializer(), """{"id":"whatsapp:1","state":"CONNECTED"}""")))
    }
}
