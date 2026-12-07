package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.MutableStateFlow

// The phone's own contacts as contact cards (contacts.md "Phone contacts on Android"). The platform
// reads the address book; shared screens only offer the opt-in and show its state.

/** Whether the phone's contacts are used. */
enum class ContactsAccess { Unavailable, NotGranted, On }

/** The platform's side of phone contacts. Android sets it at start; elsewhere it stays unavailable. */
object PhoneContactsHook {
    /** The current access, refreshed by the platform whenever it may have changed. */
    val access = MutableStateFlow(ContactsAccess.Unavailable)

    /** Asks for READ_CONTACTS and, once granted, syncs. Called only from a "Use phone contacts" tap. */
    var request: (() -> Unit)? = null

    /** Reads the full address book when the user requests it or Graph is turned on. */
    var resync: (() -> Unit)? = null
    val syncing = MutableStateFlow(false)

    val writeAccess = MutableStateFlow(false)
    var requestWrite: (() -> Unit)? = null
    var writableTargets: (suspend (lookupKey: String) -> List<PhoneContactTarget>)? = null
    var addDetail: (suspend (target: PhoneContactTarget, kind: String, value: String, label: String) -> Unit)? = null
    var editDetail: (suspend (target: PhoneContactTarget, kind: String, oldValue: String, oldLabel: String, value: String, label: String) -> Unit)? = null

    // Saving new contacts and names (contacts.md "Saving and editing phone contacts").
    /** The card network the platform's contacts arrive on: androidcontacts, or maccontacts on a Mac. */
    var cardNetwork: String = "androidcontacts"
    /** Asks for read and write access at the first save; true once both are granted. */
    var requestSaveAccess: (suspend () -> Boolean)? = null
    /** The writable accounts, the system default's key or null, in the platform's order. */
    var chooseWritableAccount: (suspend () -> PhoneContactAccount?)? = null
    var dialContactLookupKey: (suspend (String) -> String?)? = null
    val nativeNoteSupported = MutableStateFlow(true)
    var writableAccounts: (suspend () -> Pair<List<PhoneContactAccount>, String?>)? = null
    /** The account key the user last saved to, and remembering a new one. */
    var lastAccount: (() -> String?)? = null
    var rememberAccount: ((String) -> Unit)? = null
    /** Saves a new contact in the account and returns its lookup key. Refuses a number already saved. */
    var createContact: (suspend (account: PhoneContactAccount, draft: PhoneContactDraft) -> String)? = null
    /** Changes the given and family name on one exact writable entry, checking it did not change. */
    var editName: (suspend (target: PhoneContactTarget, oldGiven: String, oldFamily: String, given: String, family: String) -> Unit)? = null
    /** The current given and family name on one exact writable entry. */
    var currentName: (suspend (target: PhoneContactTarget) -> Pair<String, String>)? = null
}

internal fun Account.isPhoneContactsAccount(): Boolean = network == "androidcontacts" && id == "androidcontacts:device"

internal class PhoneContactsFix(val label: String, val enabled: Boolean = true, val run: () -> Unit)

internal fun phoneContactsFix(account: Account, access: ContactsAccess, syncing: Boolean): PhoneContactsFix? {
    if (!account.isPhoneContactsAccount()) return null
    return when (access) {
        ContactsAccess.Unavailable -> null
        ContactsAccess.NotGranted -> PhoneContactsHook.request?.let { PhoneContactsFix("Use phone contacts", run = it) }
        ContactsAccess.On -> PhoneContactsHook.resync?.let { run ->
            val retry = account.attention?.fix?.takeIf { it == "contacts_sync" }?.let(::attentionFixLabel)
            val label = if (syncing) "Syncing…" else retry ?: "Sync now"
            PhoneContactsFix(label, enabled = !syncing, run = run)
        }
    }
}

/**
 * The phone contacts card for Settings → People & contacts and the Suggestions screen: an explicit "Use phone contacts"
 * button while access is not granted, and that Google contacts come through the phone's contacts.
 */
@Composable
fun PhoneContactsCard(modifier: Modifier = Modifier, showWhenOn: Boolean = true) {
    val access by PhoneContactsHook.access.collectAsState()
    if (access == ContactsAccess.Unavailable || (access == ContactsAccess.On && !showWhenOn)) return
    Card(modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp)) {
        Column(Modifier.padding(12.dp)) {
            Text("Phone contacts", style = MaterialTheme.typography.titleSmall)
            if (access == ContactsAccess.On) {
                Text("On. mux links SMS, WhatsApp, Telegram and email to the same person by the numbers and " +
                    "addresses in your phone's contacts, and suggests matches by name.",
                    style = MaterialTheme.typography.bodySmall)
            } else {
                Text("Link SMS/RCS, WhatsApp and Telegram chats to the right person by the numbers in your phone's " +
                    "contacts. No sign-in needed; contacts stay on this phone.", style = MaterialTheme.typography.bodySmall)
                Button(onClick = { PhoneContactsHook.request?.invoke() }, modifier = Modifier.padding(top = 6.dp)) {
                    Text("Use phone contacts")
                }
            }
            Text("Google contacts come in through your phone's contacts: keep contact sync on for your Google " +
                "account in the phone's settings.", style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 6.dp))
        }
    }
}
