package io.most.app

import android.net.Uri
import androidx.activity.ComponentActivity
import androidx.activity.result.contract.ActivityResultContracts
import io.most.shared.ArchiveFingerprint
import io.most.shared.exportAfterChoosing
import io.most.shared.ArchiveInput
import io.most.shared.ArchiveTransferFiles
import io.most.shared.ArchiveTransferHook
import io.most.shared.ArchiveTransferHost
import java.io.File
import java.io.InputStream
import java.nio.file.Files
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/** SAF permissions stay with this picker session. Schedules use their own persisted folder grant. */
internal class AndroidArchiveTransfer(private val activity: ComponentActivity) : ArchiveTransferHost {
    private var importResult: CompletableDeferred<Uri?>? = null
    private var exportResult: CompletableDeferred<Uri?>? = null
    private val importer = activity.registerForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        importResult?.complete(uri)
    }
    private val exporter = activity.registerForActivityResult(ActivityResultContracts.OpenDocumentTree()) { uri ->
        exportResult?.complete(uri)
    }

    fun bind() { ArchiveTransferHook.host = this }

    fun unbind() {
        if (ArchiveTransferHook.host === this) ArchiveTransferHook.host = null
        importResult?.cancel()
        exportResult?.cancel()
    }

    override fun protectKey(on: Boolean) = ScreenShareGuard.requireSecure(activity, on)

    override suspend fun copyExportKey(key: String): Boolean =
        CodeNotifications.copySensitive(activity, key, "Export key")

    override suspend fun chooseImport(): ArchiveInput? {
        val result = CompletableDeferred<Uri?>()
        importResult = result
        val uri = try {
            importer.launch(arrayOf("*/*"))
            result.await()
        } finally {
            importResult = null
        } ?: return null
        return withContext(Dispatchers.IO) {
            stagePickedArchive(privateFile()) {
                checkNotNull(activity.contentResolver.openInputStream(uri))
            }
        }
    }

    override suspend fun export(): Boolean = exportAfterChoosing(
        AndroidCore,
        choose = {
            val result = CompletableDeferred<Uri?>()
            exportResult = result
            try {
                exporter.launch(null)
                result.await()
            } finally {
                exportResult = null
            }
        },
        scratch = { Files.createTempDirectory(activity.cacheDir.toPath(), "mux-export-").toFile() },
    ) { tree, draft, receipt, verify ->
        val folder = AndroidArchiveFolder(activity, tree, transientGrant = true)
        val timestamp = java.time.Instant.now().toString().replace(':', '-')
        val name = "mux-data-$timestamp-${java.util.UUID.randomUUID()}.mux"
        folder.publish(name, draft, ArchiveFingerprint(receipt.sha256, receipt.bytes)) {
            verify(folder.open(it))
        }
    }

    private fun privateFile(): File = File.createTempFile("archive-", ".tmp", activity.cacheDir)

}

internal suspend fun stagePickedArchive(file: File, open: () -> InputStream): ArchiveInput {
    var complete = false
    try {
        open().use { input -> file.outputStream().use { ArchiveTransferFiles.copy(input, it) } }
        complete = true
        return ArchiveTransferFiles.input(file)
    } finally {
        if (!complete) file.delete()
    }
}
