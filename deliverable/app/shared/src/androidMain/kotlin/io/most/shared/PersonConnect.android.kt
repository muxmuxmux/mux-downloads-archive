package io.most.shared

import android.content.ContentValues
import android.content.Intent
import android.provider.ContactsContract
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.platform.LocalContext

/**
 * Opens Android's own new-contact screen with the name, numbers and addresses filled in; the user
 * saves it there, and mux writes nothing itself (people.md "Connect and add").
 */
@Composable
actual fun rememberAddToPhoneContacts(): ((name: String, phones: List<String>, emails: List<String>) -> Unit)? {
    val context = LocalContext.current
    return remember(context) {
        { name: String, phones: List<String>, emails: List<String> ->
            val rows = ArrayList<ContentValues>()
            phones.drop(1).forEach { phone ->
                rows += ContentValues().apply {
                    put(ContactsContract.Data.MIMETYPE, ContactsContract.CommonDataKinds.Phone.CONTENT_ITEM_TYPE)
                    put(ContactsContract.CommonDataKinds.Phone.NUMBER, phone)
                }
            }
            emails.drop(1).forEach { email ->
                rows += ContentValues().apply {
                    put(ContactsContract.Data.MIMETYPE, ContactsContract.CommonDataKinds.Email.CONTENT_ITEM_TYPE)
                    put(ContactsContract.CommonDataKinds.Email.ADDRESS, email)
                }
            }
            val intent = Intent(ContactsContract.Intents.Insert.ACTION).apply {
                type = ContactsContract.RawContacts.CONTENT_TYPE
                putExtra(ContactsContract.Intents.Insert.NAME, name)
                phones.firstOrNull()?.let { putExtra(ContactsContract.Intents.Insert.PHONE, it) }
                emails.firstOrNull()?.let { putExtra(ContactsContract.Intents.Insert.EMAIL, it) }
                if (rows.isNotEmpty()) putParcelableArrayListExtra(ContactsContract.Intents.Insert.DATA, rows)
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            }
            runCatching { context.startActivity(intent) }
            Unit
        }
    }
}
