package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

/** Resolves the exact device contact first, otherwise a person mux already knows by number. */
internal suspend fun resolveDialContactProfile(
    number: String,
    lookupKey: suspend (String) -> String?,
    cardPerson: suspend (String) -> Long,
    knownPerson: suspend (String) -> DialContact,
): Long? {
    val key = lookupKey(number)
    return if (key != null) cardPerson(key) else (knownPerson(number) as? DialContact.Known)?.personId
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun DialContactProfileScreen(api: Api, number: String, onBack: () -> Unit, onResolved: (Long) -> Unit) {
    val access by PhoneContactsHook.access.collectAsState()
    val saveContact = LocalSaveContact.current
    var checking by remember(number) { mutableStateOf(true) }
    var failed by remember(number) { mutableStateOf(false) }
    var attempt by remember(number) { mutableStateOf(0) }
    LaunchedEffect(number, access, attempt) {
        checking = true
        failed = false
        try {
            val person = resolveDialContactProfile(number,
                lookupKey = { PhoneContactsHook.dialContactLookupKey?.invoke(it) },
                cardPerson = { key ->
                    // A newly imported device contact may be waiting for the current sync.
                    try {
                        api.savedContactPerson(key, attempts = 1)
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        PhoneContactsHook.resync?.invoke()
                        api.savedContactPerson(key)
                    }
                },
                knownPerson = api::dialContact,
            )
            if (person != null && person > 0) onResolved(person)
        } catch (e: Exception) {
            e.rethrowCancellation()
            failed = true
        } finally {
            checking = false
        }
    }
    Scaffold(topBar = {
        TopAppBar(title = { Text("Contact") }, navigationIcon = {
            IconButton(onClick = onBack) { Icon(Glyphs.Back, contentDescription = "Back") }
        })
    }) { inset ->
        Column(Modifier.fillMaxSize().padding(inset).padding(horizontal = 16.dp, vertical = 24.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp), horizontalAlignment = Alignment.CenterHorizontally) {
            Icon(Glyphs.Contact, contentDescription = null, modifier = Modifier.size(72.dp))
            Text(number, style = MaterialTheme.typography.headlineSmall)
            when {
                checking -> Text("Finding contact…")
                failed -> {
                    Text("Couldn’t look up this contact.")
                    TextButton(onClick = { attempt++ }) { Text("Retry") }
                }
                else -> {
                    Text("Unsaved contact")
                    if (saveContact != null) {
                        Button(onClick = { saveContact(SaveContactRequest(phone = number)) }) { Text("Create contact") }
                        TextButton(onClick = { saveContact(SaveContactRequest(phone = number, existing = true)) }) {
                            Text("Add to existing contact")
                        }
                    }
                    if (access == ContactsAccess.NotGranted) {
                        TextButton(onClick = { PhoneContactsHook.request?.invoke() }) { Text("Use phone contacts") }
                    }
                }
            }
        }
    }
}
