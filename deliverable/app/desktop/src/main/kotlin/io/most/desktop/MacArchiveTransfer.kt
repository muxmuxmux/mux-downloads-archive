package io.most.desktop

import io.most.shared.ArchiveFingerprint
import io.most.shared.ArchiveInput
import io.most.shared.exportAfterChoosing
import io.most.shared.ArchiveTransferFiles
import io.most.shared.ArchiveTransferHost
import java.awt.FileDialog
import java.awt.Frame
import java.io.File
import java.nio.file.Files
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonObject

internal class MacArchiveTransfer(private val client: HostClient, private val window: Frame) : ArchiveTransferHost {
    override fun protectKey(on: Boolean) = MacWindowSharing.requireSecure(on)

    override suspend fun copyExportKey(key: String): Boolean =
        client.call("desktop.phone.run", buildJsonObject {
            put("tool", "phone.clipboard.copy_text")
            putJsonObject("args") { put("text", key) }
        }).jsonObject["result"]?.jsonObject?.get("copied")?.jsonPrimitive?.booleanOrNull == true

    override suspend fun chooseImport(): ArchiveInput? {
        val selected = chooseMacPath(window, "Choose Mux archive") ?: return null
        return withContext(Dispatchers.IO) {
            val staged = Files.createTempFile("mux-archive-import-", ".tmp").toFile()
            var complete = false
            try {
                Files.newInputStream(selected).use { source ->
                    staged.outputStream().use { output -> ArchiveTransferFiles.copy(source, output) }
                }
                complete = true
                ArchiveTransferFiles.input(staged)
            } finally {
                if (!complete) staged.delete()
            }
        }
    }

    override suspend fun export(): Boolean = exportAfterChoosing(
        client,
        choose = {
            FileDialog(window, "Save Mux archive", FileDialog.SAVE).let { dialog ->
                try {
                    dialog.file = "mux-data.mux"
                    dialog.isVisible = true
                    val folder = dialog.directory
                    val name = dialog.file
                    if (folder != null && name != null) File(folder, name).toPath() else null
                } finally {
                    dialog.dispose()
                }
            }
        },
        scratch = { Files.createTempDirectory("mux-archive-export-").toFile() },
    ) { destination, draft, receipt, verify ->
        val folder = MacArchiveScheduleFolder(destination.parent.toRealPath())
        val filename = destination.fileName.toString().let { if (it.endsWith(".mux", ignoreCase = true)) it else "$it.mux" }
        folder.publish(filename, draft, ArchiveFingerprint(receipt.sha256, receipt.bytes)) {
            verify(folder.open(it))
        }
    }
}
