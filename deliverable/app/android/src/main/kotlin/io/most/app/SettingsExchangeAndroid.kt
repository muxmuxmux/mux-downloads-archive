package io.most.app

import android.app.job.JobInfo
import android.app.job.JobScheduler
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import io.most.shared.ExchangeFolder
import io.most.shared.ExchangeFolders
import io.most.shared.SettingsExchangeHook
import io.most.shared.request
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal object SettingsExchangeAndroid {
    const val JobId = 117828
    private const val MaxBytes = 16 * 1024
    private const val PeriodMillis = 15 * 60 * 1000L
    private const val Read = Intent.FLAG_GRANT_READ_URI_PERMISSION
    private const val Write = Intent.FLAG_GRANT_WRITE_URI_PERMISSION
    private val settingsFile = Regex("mux-settings-v1-[0-9a-f]{64}\\.json")
    private val mutex = Mutex()

    @Serializable
    private data class Export(
        @SerialName("file_name") val name: String,
        val contents: String,
    )

    @Serializable
    private data class Import(val changed: Int)

    private data class Folder(val tree: Uri, val id: String, val name: String)
    private data class DocumentEntry(val id: String, val name: String)
    private class FolderLoading : IllegalStateException()
    private class SameFolder : IllegalArgumentException()

    fun picker(direction: ExchangeFolder) = Intent(Intent.ACTION_OPEN_DOCUMENT_TREE).addFlags(
        grantFlags(direction) or Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION or Intent.FLAG_GRANT_PREFIX_URI_PERMISSION,
    )

    private fun grantFlags(direction: ExchangeFolder) = if (direction == ExchangeFolder.Outbox) Read or Write else Read
    private fun prefs(context: Context) = context.getSharedPreferences("mux_settings_exchange", Context.MODE_PRIVATE)
    private fun key(direction: ExchangeFolder) = if (direction == ExchangeFolder.Inbox) "inbox" else "outbox"
    private fun other(direction: ExchangeFolder) =
        if (direction == ExchangeFolder.Inbox) ExchangeFolder.Outbox else ExchangeFolder.Inbox

    private fun configured(context: Context, direction: ExchangeFolder): Uri? =
        prefs(context).getString(key(direction), null)?.let(Uri::parse)

    private fun publishState(context: Context, busy: Boolean = false, status: String? = null) {
        val saved = prefs(context)
        SettingsExchangeHook.folders.value = ExchangeFolders(
            inbox = saved.getString("inbox_name", null),
            outbox = saved.getString("outbox_name", null),
            status = status ?: saved.getString("status", null),
            busy = busy,
        )
    }

    fun pickerFailed(context: Context) {
        publishState(context, status = "Android could not open a folder picker.")
    }

    private fun checkMatch(a: Uri, b: Uri): Boolean =
        a.authority == b.authority && DocumentsContract.isTreeUri(a) &&
            DocumentsContract.getTreeDocumentId(a) == DocumentsContract.getTreeDocumentId(b)

    suspend fun select(context: Context, direction: ExchangeFolder, tree: Uri, flags: Int) = withContext(Dispatchers.IO) {
        mutex.withLock {
            try {
                check(DocumentsContract.isTreeUri(tree))
                if (configured(context, other(direction))?.let { checkMatch(it, tree) } == true) throw SameFolder()
                val mode = grantFlags(direction)
                check(flags and mode == mode)
                context.contentResolver.takePersistableUriPermission(tree, mode)
                val folder = readFolder(context, tree, direction)
                val name = key(direction)
                check(prefs(context).edit().putString(name, tree.toString()).putString("${name}_name", folder.name)
                    .remove("status").commit())
                restoreSchedule(context)
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (_: SameFolder) {
                publishState(context, status = "Choose separate import and export folders.")
            } catch (_: Exception) {
                publishState(context, status = "Mux could not use the selected folder.")
            }
        }
    }

    suspend fun clear(context: Context, direction: ExchangeFolder) = withContext(Dispatchers.IO) {
        mutex.withLock {
            val name = key(direction)
            // A document-tree grant can also be in use by another Mux feature.
            if (prefs(context).edit().remove(name).remove("${name}_name").remove("status").commit()) {
                restoreSchedule(context)
            } else {
                publishState(context, status = "Mux could not disconnect the selected folder.")
            }
        }
    }

    suspend fun restore(context: Context) = withContext(Dispatchers.IO) {
        mutex.withLock { restoreSchedule(context) }
    }

    private fun restoreSchedule(context: Context) {
        try {
            reconcileJob(context)
            publishState(context)
        } catch (_: Exception) {
            publishState(context, status = "Automatic preference checks unavailable. You can still check manually.")
        }
    }

    private fun reconcileJob(context: Context) {
        val scheduler = context.getSystemService(JobScheduler::class.java)
        val service = ComponentName(context, SettingsExchangeJob::class.java)
        val current = scheduler.getPendingJob(JobId)
        check(current == null || current.service == service)
        if (configured(context, ExchangeFolder.Inbox) == null && configured(context, ExchangeFolder.Outbox) == null) {
            if (current != null) scheduler.cancel(JobId)
        } else if (current == null) {
            val scheduled = JobInfo.Builder(JobId, service)
                .setPersisted(true)
                .setPeriodic(PeriodMillis)
                .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY)
                .build()
            check(scheduler.schedule(scheduled) == JobScheduler.RESULT_SUCCESS)
        }
    }

    suspend fun sync(context: Context) = withContext(Dispatchers.IO) {
        mutex.withLock {
            val inbox = configured(context, ExchangeFolder.Inbox)
            val outbox = configured(context, ExchangeFolder.Outbox)
            if (inbox == null && outbox == null) return@withLock
            publishState(context, busy = true, status = "Exchanging settings…")
            var status: String? = null
            try {
                val messages = mutableListOf<String>()
                if (outbox != null) {
                    messages += try {
                        AndroidCore.ensureStarted(context)
                        exportSettings(context, readFolder(context, outbox, ExchangeFolder.Outbox))
                    } catch (cancelled: CancellationException) {
                        throw cancelled
                    } catch (_: Exception) {
                        "Export folder needs attention."
                    }
                }
                if (inbox != null) {
                    messages += try {
                        AndroidCore.ensureStarted(context)
                        importSettings(context, readFolder(context, inbox, ExchangeFolder.Inbox))
                    } catch (cancelled: CancellationException) {
                        throw cancelled
                    } catch (_: Exception) {
                        "Import folder needs attention."
                    }
                }
                status = messages.joinToString(" ")
                prefs(context).edit().putString("status", status).commit()
            } finally {
                publishState(context, status = status)
            }
        }
    }

    private fun readFolder(context: Context, tree: Uri, direction: ExchangeFolder): Folder {
        val grant = context.contentResolver.persistedUriPermissions.any {
            checkMatch(it.uri, tree) && it.isReadPermission &&
                (direction == ExchangeFolder.Inbox || it.isWritePermission)
        }
        check(grant)
        val id = DocumentsContract.getTreeDocumentId(tree)
        val uri = DocumentsContract.buildDocumentUriUsingTree(tree, id)
        val fields = arrayOf(Document.COLUMN_MIME_TYPE, Document.COLUMN_DISPLAY_NAME, Document.COLUMN_FLAGS)
        return checkNotNull(context.contentResolver.query(uri, fields, null, null, null)).use { row ->
            check(row.moveToFirst() && row.getString(0) == Document.MIME_TYPE_DIR)
            if (direction == ExchangeFolder.Outbox) check(row.getInt(2) and Document.FLAG_DIR_SUPPORTS_CREATE != 0)
            Folder(tree, id, row.getString(1)?.takeIf(String::isNotBlank) ?: "Selected folder")
        }
    }

    private suspend fun entries(context: Context, folder: Folder): List<DocumentEntry> =
        retryFolderLoading(isLoading = { it is FolderLoading }, query = {
            val childUri = DocumentsContract.buildChildDocumentsUriUsingTree(folder.tree, folder.id)
            val fields = arrayOf(Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME, Document.COLUMN_MIME_TYPE)
            val coroutine = currentCoroutineContext()
            checkNotNull(context.contentResolver.query(childUri, fields, null, null, null)).use { rows ->
                if (rows.extras.getBoolean(DocumentsContract.EXTRA_LOADING)) throw FolderLoading()
                check(rows.extras.getString(DocumentsContract.EXTRA_ERROR).isNullOrEmpty())
                buildList {
                    while (rows.moveToNext()) {
                        coroutine.ensureActive()
                        val name = rows.getString(1) ?: continue
                        if (rows.getString(2) != Document.MIME_TYPE_DIR && settingsFile.matches(name)) {
                            add(DocumentEntry(checkNotNull(rows.getString(0)), name))
                        }
                    }
                }
            }
        })

    private fun document(folder: Folder, id: String) = DocumentsContract.buildDocumentUriUsingTree(folder.tree, id)

    private fun readBytes(context: Context, uri: Uri): ByteArray =
        checkNotNull(context.contentResolver.openInputStream(uri)).use { source ->
            val data = ByteArray(MaxBytes + 1)
            var size = 0
            while (size < data.size) {
                val obtained = source.read(data, size, data.size - size)
                if (obtained == -1) break
                check(obtained > 0)
                size += obtained
            }
            check(size in 1..MaxBytes)
            data.copyOf(size)
        }

    private suspend fun exportSettings(context: Context, folder: Folder): String {
        val outgoing = AndroidCore.request<Export>("settings.exchange.export")
        if (outgoing.name.isEmpty() && outgoing.contents.isEmpty()) return "No local settings to export."
        val bytes = outgoing.contents.encodeToByteArray()
        check(settingsFile.matches(outgoing.name) && bytes.size in 1..MaxBytes)
        suspend fun existing() = entries(context, folder).filter { it.name == outgoing.name }
        val prior = existing()
        if (prior.isNotEmpty()) {
            check(prior.size == 1 && readBytes(context, document(folder, prior.single().id)).contentEquals(bytes))
            return "Export is current."
        }
        val resolver = context.contentResolver
        val stage = checkNotNull(DocumentsContract.createDocument(
            resolver, document(folder, folder.id), "application/octet-stream", "mux-settings-pending-${UUID.randomUUID()}.tmp",
        ))
        var renamed = false
        try {
            checkNotNull(resolver.openOutputStream(stage, "wt")).use { it.write(bytes) }
            check(readBytes(context, stage).contentEquals(bytes))
            currentCoroutineContext().ensureActive()
            check(existing().isEmpty())
            val complete = checkNotNull(DocumentsContract.renameDocument(resolver, stage, outgoing.name))
            renamed = true
            val visible = existing()
            check(visible.size == 1 && visible.single().id == DocumentsContract.getDocumentId(complete))
            check(readBytes(context, document(folder, visible.single().id)).contentEquals(bytes))
            return "Settings exported."
        } finally {
            if (!renamed) runCatching { DocumentsContract.deleteDocument(resolver, stage) }
        }
    }

    private suspend fun importSettings(context: Context, folder: Folder): String {
        var changed = 0
        var skipped = 0
        for (entry in entries(context, folder)) {
            currentCoroutineContext().ensureActive()
            try {
                val contents = readBytes(context, document(folder, entry.id)).decodeToString(throwOnInvalidSequence = true)
                val result = AndroidCore.request<Import>("settings.exchange.import", buildJsonObject {
                    put("file_name", entry.name)
                    put("contents", contents)
                })
                changed += result.changed
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (_: Exception) {
                skipped++
            }
        }
        val summary = when (changed) {
            0 -> "No imported changes."
            1 -> "Imported 1 setting change."
            else -> "Imported $changed setting changes."
        }
        return if (skipped == 0) summary else "$summary Some settings files could not be read."
    }
}
