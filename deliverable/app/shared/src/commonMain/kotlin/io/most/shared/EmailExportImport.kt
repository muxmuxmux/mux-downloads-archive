package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
internal data class EmailExportImport(
    val network: String,
    @SerialName("account_ids") val accountIds: List<String>,
)

/** The user's explicit choice, or the only eligible account, which needs no choosing. */
internal fun chosenImportAccount(accounts: List<Account>, chosenId: String?): Account? =
    accounts.firstOrNull { it.id == chosenId } ?: accounts.singleOrNull()

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun EmailExportImportScreen(api: Api, itemId: Long, onBack: () -> Unit) {
    val profiles = LocalProfiles.current
    val profileId = if (profiles == null || profiles.loaded) profiles?.scopeId ?: EverythingProfileId else null
    val display by key(api, profileId, itemId) {
        produceState<Result<EmailDisplay>?>(null) {
            if (profileId == null) return@produceState
            suspend fun load() {
                value = try {
                    Result.success(api.emailDisplay(itemId, profileId))
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    Result.failure(e)
                }
            }
            load()
            api.client.events.collect { event ->
                if (event.type() in AccountListEvents || event.type() == "profiles.changed") load()
            }
        }
    }
    val shortcut = display?.getOrNull()?.exportImport
    val guide = shortcut?.let { AccountExportGuide.forNetwork(it.network) }
    val accounts = if (shortcut == null || guide == null) emptyList() else {
        LocalAccounts.current.filter { it.network == shortcut.network && it.id in shortcut.accountIds }
    }
    var chosenId by rememberSaveable(itemId, profiles?.active) { mutableStateOf<String?>(null) }
    val chosen = chosenImportAccount(accounts, chosenId)
    val title = if (guide == null) "Open import" else "${guide.provider} Import"

    Scaffold(topBar = { TopAppBar(title = { Text(title) }, navigationIcon = { BackIconButton(onBack) }) }) { padding ->
        when {
            chosen != null && guide != null -> Column(Modifier.fillMaxSize().padding(padding)) {
                key(chosen.id) {
                    FileImportPanel(api, chosen.id, guide.network, accountName = chosen.remoteName,
                        onDone = onBack)
                }
            }
            display == null -> Text("Checking import accounts…", Modifier.padding(padding).padding(16.dp))
            display?.isFailure == true -> Text("Couldn’t check this export email", Modifier.padding(padding).padding(16.dp))
            accounts.isEmpty() -> Text("No matching import account in this profile", Modifier.padding(padding).padding(16.dp))
            else -> LazyColumn(Modifier.fillMaxSize().padding(padding)) {
                item {
                    Text("Choose the account that requested this export.",
                        Modifier.padding(16.dp), style = MaterialTheme.typography.bodyMedium)
                }
                items(accounts, key = { it.id }) { account ->
                    AccountImportEntry(accountDisplayName(account), null,
                        icon = { NetworkIcon(account.network, 24) }, onOpen = { chosenId = account.id })
                }
            }
        }
    }
}
