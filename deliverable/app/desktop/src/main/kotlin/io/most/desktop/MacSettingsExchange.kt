package io.most.desktop

import io.most.shared.CoreClient
import io.most.shared.ExchangeFolder
import io.most.shared.ExchangeFolders
import io.most.shared.SettingsExchangeHook
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.*
import java.awt.FileDialog
import java.awt.Frame
import java.io.IOException
import java.nio.file.Files
import java.nio.file.LinkOption.NOFOLLOW_LINKS
import java.nio.file.Path
import java.util.prefs.Preferences

private val exchangeName = Regex("mux-settings-v1-[0-9a-f]{64}\\.json")
private const val maxBytes = 16 * 1024

internal class MacSettingsExchange(
    private val core: CoreClient,
    private val executable: Path,
    private val prefs: Preferences,
    private val window: Frame,
    private val scope: CoroutineScope,
) {
    private var inbox = prefs.get("exchange-inbox", null)?.let(Path::of)
    private var outbox = prefs.get("exchange-outbox", null)?.let(Path::of)

    fun bind() {
        update()
        SettingsExchangeHook.pick = ::pick
        SettingsExchangeHook.clear = ::clear
        SettingsExchangeHook.sync = ::sync
    }

    fun unbind() {
        SettingsExchangeHook.pick = null
        SettingsExchangeHook.clear = null
        SettingsExchangeHook.sync = null
    }

    private fun update(status: String? = null, busy: Boolean = false) {
        SettingsExchangeHook.folders.value = ExchangeFolders(
            inbox?.fileName?.toString(), outbox?.fileName?.toString(), status, busy,
        )
    }

    private fun pick(direction: ExchangeFolder) {
        val chosen = chooseMacFolder(window, "Choose settings ${direction.name.lowercase()} folder") ?: return

        update(busy = true)
        scope.launch {
            val other = if (direction == ExchangeFolder.Inbox) outbox else inbox
            val path = withContext(Dispatchers.IO) {
                runCatching {
                    chosen.toRealPath().takeIf { folder ->
                        Files.isDirectory(folder) && Files.isReadable(folder) &&
                            (direction != ExchangeFolder.Outbox || Files.isWritable(folder)) &&
                            (other == null || !Files.exists(other) || !Files.isSameFile(folder, other))
                    }
                }.getOrNull()
            }
            if (path == null) update("Choose an accessible folder distinct from the other direction.")
            else {
                save(direction, path)
                update()
                sync()
            }
        }
    }

    private fun clear(direction: ExchangeFolder) {
        save(direction, null)
        update()
    }

    fun disconnectImport() = clear(ExchangeFolder.Inbox)

    private fun save(direction: ExchangeFolder, path: Path?) {
        if (direction == ExchangeFolder.Inbox) inbox = path else outbox = path
        val key = "exchange-${direction.name.lowercase()}"
        if (path == null) prefs.remove(key) else prefs.put(key, path.toString())
    }

    fun sync() {
        if (SettingsExchangeHook.folders.value.busy || (inbox == null && outbox == null)) return
        val input = inbox
        val output = outbox
        update("Checking folders…", busy = true)
        scope.launch {
            try {
                val result = withContext(Dispatchers.IO) {
                    if (input != null && output != null && Files.exists(input) && Files.exists(output) &&
                        Files.isSameFile(input, output)) return@withContext "Choose separate inbox and outbox folders."
                    val read = input?.let { folder ->
                        attempt("Inbox unavailable") { scan(folder) }
                    }
                    val write = output?.let { folder ->
                        attempt("Outbox unavailable") { publish(folder) }
                    }
                    listOfNotNull(read, write).joinToString(" · ")
                }
                update(result)
            } finally {
                if (SettingsExchangeHook.folders.value.busy) update()
            }
        }
    }

    private suspend fun attempt(errorText: String, action: suspend () -> String): String =
        try {
            action()
        } catch (error: CancellationException) {
            throw error
        } catch (_: Exception) {
            errorText
        }

    private suspend fun scan(folder: Path): String {
        var applied = 0
        var rejected = 0
        var foundSettings = false
        var foundArchive = false
        require(Files.isDirectory(folder, NOFOLLOW_LINKS))
        Files.newDirectoryStream(folder) {
            val name = it.fileName.toString()
            exchangeName.matches(name) || isMuxArchiveName(name)
        }.use { entries ->
            for (entry in entries) {
                if (!Files.isRegularFile(entry, NOFOLLOW_LINKS)) continue
                val name = entry.fileName.toString()
                if (!exchangeName.matches(name)) {
                    foundArchive = true
                    continue
                }
                foundSettings = true
                val result = attempt("rejected") {
                    val bytes = read(entry)
                    core.call("settings.exchange.import", buildJsonObject {
                        put("file_name", name)
                        put("contents", bytes.decodeToString(throwOnInvalidSequence = true))
                    }).jsonObject.getValue("status").jsonPrimitive.content
                }
                if (result == "applied") applied++
                if (result == "rejected") rejected++
            }
        }
        return when {
            rejected > 0 -> "Inbox applied $applied, skipped $rejected"
            applied > 0 -> "Inbox applied $applied"
            !foundSettings && foundArchive -> "No settings bundles found. Open backups with Import mux archive."
            !foundSettings -> "No settings bundles found."
            else -> "Inbox up to date"
        }
    }

    private suspend fun publish(folder: Path): String {
        require(Files.isDirectory(folder, NOFOLLOW_LINKS))
        val result = core.call("settings.exchange.export").jsonObject
        val name = result.getValue("file_name").jsonPrimitive.content
        val contents = result.getValue("contents").jsonPrimitive.content
        if (name.isEmpty() && contents.isEmpty()) return "No local settings to publish"
        require(exchangeName.matches(name))
        val bytes = contents.encodeToByteArray()
        require(bytes.size in 1..maxBytes)
        val final = folder.resolve(name)
        if (!Files.exists(final, NOFOLLOW_LINKS)) {
            val temporary = Files.createTempFile(folder, ".mux-settings-", ".part")
            try {
                Files.write(temporary, bytes)
                val publish = ProcessBuilder(executable.toString(), "--publish-settings", temporary.toString(), final.toString())
                    .redirectError(ProcessBuilder.Redirect.DISCARD).start()
                try {
                    check(publish.waitFor(30, java.util.concurrent.TimeUnit.SECONDS) && publish.exitValue() == 0)
                } finally {
                    if (publish.isAlive) publish.destroyForcibly()
                }
            } finally {
                Files.deleteIfExists(temporary)
            }
        }
        check(bytes.contentEquals(read(final)))
        return "Outbox verified"
    }

    private fun read(path: Path): ByteArray {
        if (!Files.isRegularFile(path, NOFOLLOW_LINKS)) throw IOException("Not a settings file")
        return Files.newInputStream(path, NOFOLLOW_LINKS).use { input ->
            input.readNBytes(maxBytes + 1).also { require(it.size in 1..maxBytes) }
        }
    }
}

private fun isMuxArchiveName(name: String): Boolean =
    name.substringAfterLast('.', "").lowercase() in setOf("age", "most", "mux")

internal fun chooseMacFolder(window: Frame, title: String): Path? {
    val property = "apple.awt.fileDialogForDirectories"
    val previous = System.getProperty(property)
    return try {
        System.setProperty(property, "true")
        chooseMacPath(window, title)
    } finally {
        if (previous == null) System.clearProperty(property) else System.setProperty(property, previous)
    }
}

internal fun chooseMacPath(window: Frame, title: String): Path? =
    FileDialog(window, title, FileDialog.LOAD).let { dialog ->
        try {
            dialog.isVisible = true
            dialog.files.firstOrNull()?.toPath()
        } finally {
            dialog.dispose()
        }
    }
