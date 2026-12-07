package io.most.shared

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

/** Each folder is an explicit opt-in for one account. Only direct children are considered. */
object AccountExportFolders {
    const val PeriodMs = 15 * 60_000L
    private const val MaxChildren = 2000
    private const val DownloadGraceMs = 60_000L
    private val lock = Mutex()
    internal val changed = MutableStateFlow(0)
    private val statuses = mutableMapOf<String, CheckStatus>()

    internal enum class CheckStatus(val message: String, val isError: Boolean = false, val folderIssue: String? = null) {
        NoNewExport("No new export found.", folderIssue = ""),
        Imported("New export imported.", folderIssue = ""),
        ChooseType("A new archive is ready. Choose full archive or Choose monthly archive.", folderIssue = ""),
        Unreadable("The newest file couldn't be read. Save a fresh export or choose a file manually.",
            isError = true, folderIssue = "unreadable"),
        Retry("Couldn't check the folder. Try again.", isError = true),
        CheckAccess("Couldn't check the folder. Check access or choose it again.", isError = true, folderIssue = "access"),
    }

    private class FolderLoading : IllegalStateException()

    @Serializable
    private data class Watch(val folder: String, val network: String, val skipped: String = "")

    private data class Archive(val id: String, val modified: Long, val size: Long) {
        val signature: String get() = "$modified:$size:$id"
    }

    private fun prefs(context: Context) = context.getSharedPreferences("account_export_folders", Context.MODE_PRIVATE)
    private fun watch(value: String?): Watch? = value?.let { runCatching { MostJson.decodeFromString(Watch.serializer(), it) }.getOrNull() }

    internal suspend fun state(context: Context, accountId: String): Pair<Boolean, CheckStatus?> = lock.withLock {
        (watch(prefs(context).getString(accountId, null)) != null) to statuses[accountId]
    }

    internal suspend fun choose(context: Context, accountId: String, network: String, tree: Uri) = withContext(Dispatchers.IO) {
        lock.withLock {
            val prefs = prefs(context)
            fun folderId(uri: Uri) = uri.authority to DocumentsContract.getTreeDocumentId(uri)
            val identity = folderId(tree)
            check(prefs.all.none { (id, raw) ->
                id != accountId && watch(raw as? String)?.let { folderId(Uri.parse(it.folder)) == identity } == true
            }) { "Choose a separate folder for this account." }
            context.contentResolver.takePersistableUriPermission(tree, Intent.FLAG_GRANT_READ_URI_PERMISSION)
            val prior = watch(prefs.getString(accountId, null))
            if (prior?.folder != tree.toString()) {
                check(prefs.edit().putString(accountId, MostJson.encodeToString(Watch.serializer(), Watch(tree.toString(), network))).commit())
            }
            statuses.remove(accountId)
            changed.value++
        }
    }

    internal suspend fun stop(context: Context, client: CoreClient, accountId: String) = withContext(Dispatchers.IO) {
        lock.withLock {
            val prefs = prefs(context)
            if (prefs.contains(accountId)) setFolderIssue(client, accountId, "")
            // SAF grants may also be used by a picker or another folder-backed feature.
            check(prefs.edit().remove(accountId).commit())
            statuses.remove(accountId)
            changed.value++
        }
    }

    private suspend fun setFolderIssue(client: CoreClient, accountId: String, issue: String) {
        client.call("directory.set_export_folder_issue", buildJsonObject {
            put("account_id", accountId)
            put("issue", issue)
        })
    }

    internal suspend fun importFile(client: CoreClient, accountId: String, fd: Int, incremental: Boolean): FileImportStatus = lock.withLock {
        client.request("directory.import", buildJsonObject {
            put("account_id", accountId)
            put("fd", fd)
            put("incremental", incremental)
        })
    }

    suspend fun scan(context: Context, client: CoreClient, onlyAccount: String? = null, manual: Boolean = false) = withContext(Dispatchers.IO) {
        lock.withLock {
            val prefs = prefs(context)
            val watches = prefs.all.mapNotNull { (accountId, raw) ->
                if (onlyAccount != null && onlyAccount != accountId) null
                else watch(raw as? String)?.let { accountId to it }
            }
            if (watches.isEmpty()) return@withLock
            val accounts = try {
                client.request<List<Account>>("accounts.list").associateBy { it.id }
            } catch (e: Exception) {
                e.rethrowCancellation()
                if (manual && onlyAccount != null) {
                    statuses[onlyAccount] = CheckStatus.Retry
                    changed.value++
                }
                return@withLock
            }
            for ((accountId, watch) in watches) {
                if (accounts[accountId]?.network != watch.network) {
                    prefs.edit().remove(accountId).commit()
                    statuses.remove(accountId)
                    continue
                }
                val params = buildJsonObject { put("account_id", accountId) }
                val previous = try {
                    client.request<FileImportStatus>("directory.import_status", params)
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    if (manual) statuses[accountId] = CheckStatus.Retry
                    continue
                }
                val result = try {
                    val tree = Uri.parse(watch.folder)
                    val latest = newest(context, tree, watch.network, previous.at)
                    if (latest == null) {
                        CheckStatus.NoNewExport
                    } else if (previous.requiresMetaArchiveType(watch.network)) {
                        CheckStatus.ChooseType
                    } else if (!manual && latest.signature == watch.skipped) {
                        CheckStatus.Unreadable
                    } else {
                        val child = DocumentsContract.buildDocumentUriUsingTree(tree, latest.id)
                        val fd = checkNotNull(context.contentResolver.openFileDescriptor(child, "r"))
                        fd.use {
                            try {
                                client.call("directory.import", buildJsonObject {
                                    put("account_id", accountId)
                                    put("fd", it.fd)
                                })
                                CheckStatus.Imported
                            } catch (e: Exception) {
                                e.rethrowCancellation()
                                if (e !is CoreError || e.message?.startsWith("Couldn't read this export.") != true) {
                                    CheckStatus.Retry
                                } else {
                                    val next = watch.copy(skipped = latest.signature)
                                    prefs.edit().putString(accountId, MostJson.encodeToString(Watch.serializer(), next)).commit()
                                    CheckStatus.Unreadable
                                }
                            }
                        }
                    }
                } catch (_: FolderLoading) {
                    CheckStatus.Retry
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    CheckStatus.CheckAccess
                }
                if (!manual && result == CheckStatus.NoNewExport) {
                    if (statuses[accountId]?.let { it.isError || it == CheckStatus.ChooseType } == true) statuses.remove(accountId)
                } else {
                    statuses[accountId] = result
                }
                val issue = result.folderIssue
                if (issue != null && issue != previous.folderIssue) {
                    try {
                        setFolderIssue(client, accountId, issue)
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                    }
                }
            }
            changed.value++
        }
    }

    private fun newest(context: Context, tree: Uri, network: String, after: Long): Archive? {
        val children = DocumentsContract.buildChildDocumentsUriUsingTree(tree, DocumentsContract.getTreeDocumentId(tree))
        val columns = arrayOf(Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME, Document.COLUMN_SIZE, Document.COLUMN_LAST_MODIFIED)
        val resolver = context.contentResolver
        val now = System.currentTimeMillis()
        return checkNotNull(resolver.query(children, columns, null, null, null)).use { rows ->
            check(!rows.extras.containsKey(DocumentsContract.EXTRA_ERROR))
            if (rows.extras.getBoolean(DocumentsContract.EXTRA_LOADING)) throw FolderLoading()
            var newest: Archive? = null
            var scanned = 0
            while (rows.moveToNext()) {
                check(++scanned <= MaxChildren)
                val id = rows.getString(0) ?: continue
                val name = rows.getString(1)?.lowercase() ?: continue
                if (!name.endsWith(".zip") && when (network) {
                        "linkedin" -> name != "connections.csv"
                        "messenger" -> name != "friends.json" && name != "your_friends.json"
                        else -> true
                    }) continue
                val size = rows.getLong(2)
                val modified = rows.getLong(3)
                if (size <= 0 || modified <= after || modified > now - DownloadGraceMs) continue
                val prior = newest
                if (prior == null || modified > prior.modified || modified == prior.modified && id > prior.id) {
                    newest = Archive(id, modified, size)
                }
            }
            newest
        }
    }
}

@Composable
internal actual fun exportFolderConfigured(accountId: String): Boolean? {
    val context = LocalContext.current.applicationContext
    val changes by AccountExportFolders.changed.collectAsState()
    val configured by androidx.compose.runtime.produceState<Boolean?>(null, accountId, changes) {
        value = withContext(Dispatchers.IO) { AccountExportFolders.state(context, accountId).first }
    }
    return configured
}

@Composable
internal actual fun ExportFolderControls(
    api: Api, accountId: String, network: String, enabled: Boolean, chooseArchiveType: Boolean,
): suspend () -> Unit {
    val context = LocalContext.current.applicationContext
    val scope = rememberCoroutineScope()
    val changes by AccountExportFolders.changed.collectAsState()
    val state by androidx.compose.runtime.produceState<Pair<Boolean, AccountExportFolders.CheckStatus?>>(false to null, accountId, changes) {
        value = AccountExportFolders.state(context, accountId)
    }
    var error by remember(accountId) { mutableStateOf("") }
    var checking by remember(accountId) { mutableStateOf(false) }
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocumentTree()) { tree ->
        if (tree != null) scope.launch {
            try {
                error = ""
                AccountExportFolders.choose(context, accountId, network, tree)
                AccountExportFolders.scan(context, api.client, accountId)
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = if (e.message == "Choose a separate folder for this account.") e.message.orEmpty()
                    else "Couldn't keep access to this folder."
            }
        }
    }
    Text(if (chooseArchiveType) "The watched folder can check for new archives. Choose the type in Mux before importing."
        else "For automatic imports, save completed exports for this account in a dedicated folder.")
    TextButton(onClick = { picker.launch(null) }, enabled = enabled && !checking) {
        Text(if (state.first) "Change watched folder" else "Choose export folder")
    }
    if (state.first) {
        TextButton(enabled = enabled && !checking, onClick = {
            error = ""
            checking = true
            scope.launch {
                try {
                    AccountExportFolders.scan(context, api.client, accountId, manual = true)
                } finally {
                    checking = false
                }
            }
        }) {
            Text(if (checking) "Checking…" else "Check folder")
        }
        if (!checking && error.isBlank()) {
            state.second?.let { status ->
                Text(status.message, color = if (status.isError) MaterialTheme.colorScheme.error
                    else MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
        TextButton(enabled = enabled && !checking, onClick = {
            scope.launch {
                try { AccountExportFolders.stop(context, api.client, accountId) } catch (e: Exception) {
                    e.rethrowCancellation()
                    error = "Couldn't stop watching the folder."
                }
            }
        }) { Text("Stop watching") }
    }
    if (error.isNotBlank() && !checking) Text(error, color = MaterialTheme.colorScheme.error)
    return { AccountExportFolders.stop(context, api.client, accountId) }
}

internal actual suspend fun importDirectoryFile(api: Api, accountId: String, fd: Int, incremental: Boolean): FileImportStatus =
    AccountExportFolders.importFile(api.client, accountId, fd, incremental)
