package io.most.app

import android.content.Context
import android.net.Uri
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import java.io.File
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.put

internal object DataArchivePanel {
    enum class Screen { Import }

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private var input: File? = null
    private var verified: DataArchive.Receipt? = null
    private var cleanup: Job? = null
    var screen by mutableStateOf<Screen?>(null)
        private set
    var busy by mutableStateOf(false)
        private set
    var code by mutableStateOf("")
    var message by mutableStateOf("")
    var needsCode by mutableStateOf(false)
        private set
    var hasInput by mutableStateOf(false)
        private set
    var coverage by mutableStateOf<List<DataArchive.Coverage>?>(null)
        private set
    var selection by mutableStateOf(DataArchive.Selection(emptySet(), emptySet()))
    var prepared by mutableStateOf<DataArchive.Prepared?>(null)
        private set
    var restored by mutableStateOf(false)
        private set

    private fun directory(context: Context) = context.cacheDir.resolve("portable-data").apply {
        check(isDirectory || mkdirs())
    }

    fun initialize(context: Context) {
        if (cleanup != null) return
        cleanup = scope.launch(Dispatchers.IO) {
            context.cacheDir.resolve("portable-data").listFiles()?.forEach { it.delete() }
            runCatching { PortableBackup.call(context, "unified.cleanup") }
            runCatching { PortableBackup.call(context, "history.cleanup") }
        }
    }

    fun open(value: Screen) {
        if (screen != null || busy) return
        screen = value
    }

    fun close() {
        if (busy || prepared != null) return
        clearInput()
        screen = null
        message = ""

    }

    private fun clearInput() {
        input?.delete()
        input = null
        verified = null
        coverage = null
        selection = DataArchive.Selection(emptySet(), emptySet())
        hasInput = false
        needsCode = false
        code = ""
    }

    fun read(context: Context, uri: Uri?) {
        if (uri == null || screen != Screen.Import) return
        run("Reading archive…", "Could not read this data archive. Check the file or use an older backup option below.") {
            clearInput()
            val (file, protection) = withContext(Dispatchers.IO) {
                val draft = File.createTempFile("import-", ".tmp", directory(context))
                try {
                    val protection = checkNotNull(context.contentResolver.openInputStream(uri)).use { source ->
                        draft.outputStream().use { output -> DataArchive.stageInput(source, output) }
                    }
                    draft to protection
                } catch (error: Exception) {
                    draft.delete()
                    throw error
                }
            }
            input = file
            hasInput = true
            needsCode = protection == DataArchive.Protection.Encrypted
            message = ""
            if (!needsCode) {
                try {
                    preview(context)
                } catch (_: Exception) {
                    message = "Could not verify this archive. Choose a valid data archive."
                }
            }
        }
    }

    fun checkCode(context: Context) =
        run("Verifying archive…", "Could not verify this archive. Check the file and recovery code.") {
            preview(context)
        }

    private suspend fun preview(context: Context) {
        val file = checkNotNull(input)
        val secret = code
        val receipt = withContext(Dispatchers.IO) { DataArchive.verify(context, file, secret) }
        verified = receipt
        coverage = receipt.coverage
        selection = DataArchive.Selection(
            receipt.coverage.map { it.category }.toSet(),
            receipt.coverage.map { it.network }.filterNot { it == "local" }.toSet(),
        )
        message = ""
    }

    fun prepareRestore(context: Context) {
        if (prepared != null || AndroidCore.hasStore(context) || restored) return
        val file = input ?: return
        val receipt = verified ?: return
        val chosen = selection
        val secret = code
        if (coverage?.any(chosen::includes) != true) return
        run("Preparing selected data…", "Could not prepare this selection. Check available space and try again.") {
            prepared = withContext(Dispatchers.IO) {
                check(!AndroidCore.hasStore(context))
                DataArchive.prepare(context, file, secret, chosen, receipt)
            }
            message = ""
        }
    }

    fun cancelRestore(context: Context) {
        val staged = prepared ?: return
        run("Discarding prepared data…", "Could not discard the prepared data. Try again.") {
            withContext(Dispatchers.IO) {
                PortableBackup.call(context, "unified.discard") { put("token", staged.token) }
            }
            prepared = null
            message = ""
        }
    }

    fun restore(context: Context) {
        val staged = prepared?.takeIf { it.selectedRows > 0 } ?: return
        run("Restoring selected data…", "Could not restore this selection. Check space and try again.") {
            withContext(Dispatchers.IO) {
                PortableBackup.call(context, "unified.activate") { put("token", staged.token) }
            }
            prepared = null
            clearInput()
            screen = null
            restored = true
            message = ""
        }
    }

    fun acknowledge() {
        restored = false
    }

    private fun run(progress: String, failure: String, action: suspend () -> Unit) {
        if (busy) return
        busy = true
        message = progress
        scope.launch {
            try {
                cleanup?.join()
                action()
            } catch (_: Exception) {
                message = failure
            } finally {
                busy = false
            }
        }
    }
}
