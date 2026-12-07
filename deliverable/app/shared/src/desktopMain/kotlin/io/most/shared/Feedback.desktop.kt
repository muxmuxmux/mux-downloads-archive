package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import java.io.File
import java.io.OutputStream
import java.io.PrintStream
import java.nio.file.Files
import java.nio.file.attribute.PosixFilePermissions

// Feedback and app-log platform parts for the Mac (login-and-health.md "Feedback").

actual val feedbackPlatform: String = "mac"

actual fun feedbackDeviceInfo(): Map<String, String> = mapOf(
    "os" to "${System.getProperty("os.name").orEmpty()} ${System.getProperty("os.version").orEmpty()}".trim(),
    "arch" to System.getProperty("os.arch").orEmpty(),
    "java" to System.getProperty("java.runtime.version").orEmpty(),
)

/**
 * The app's recent console output, kept in memory only. [install] tees standard output and error
 * into a bounded ring of lines; nothing is written to disk.
 */
object AppConsoleLog {
    private const val MaxLines = 4000
    private val lines = ArrayDeque<String>()
    private var installed = false

    @Synchronized
    fun install() {
        if (installed) return
        installed = true
        System.setOut(PrintStream(Tee(System.out, "out"), true))
        System.setErr(PrintStream(Tee(System.err, "err"), true))
    }

    @Synchronized
    internal fun add(line: String) {
        if (lines.size >= MaxLines) lines.removeFirst()
        lines.addLast(line)
    }

    @Synchronized
    fun recent(limit: Int): List<String> = lines.toList().takeLast(limit)

    private class Tee(private val target: OutputStream, private val stream: String) : OutputStream() {
        private val pending = java.io.ByteArrayOutputStream()
        override fun write(b: Int) {
            target.write(b)
            if (b == '\n'.code) flushLine() else if (pending.size() < 16_384) pending.write(b)
        }
        override fun write(b: ByteArray, off: Int, len: Int) {
            target.write(b, off, len)
            for (i in off until off + len) {
                if (b[i] == '\n'.code.toByte()) flushLine() else if (pending.size() < 16_384) pending.write(b[i].toInt())
            }
        }
        override fun flush() = target.flush()
        private fun flushLine() {
            val text = pending.toString(Charsets.UTF_8)
            pending.reset()
            add("${java.time.Instant.now()} $stream $text")
        }
    }
}

actual suspend fun readAppLog(limit: Int): List<String> = AppConsoleLog.recent(limit)

/** A private folder for staged report and log files, readable only by the user. */
private fun stagingDir(): File {
    val dir = File(System.getProperty("java.io.tmpdir"), "mux-feedback-${ProcessHandle.current().pid()}")
    if (!dir.isDirectory) {
        Files.createDirectories(dir.toPath(), PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rwx------")))
        dir.deleteOnExit()
    }
    return dir
}

private fun saveToDownloads(name: String, bytes: ByteArray): File {
    val downloads = File(System.getProperty("user.home"), "Downloads").takeIf { it.isDirectory } ?: File(System.getProperty("user.home"))
    return File(downloads, name).also { it.writeBytes(bytes) }
}

@Composable
actual fun rememberFeedbackSender(api: Api): suspend (ByteArray, String, String) -> FeedbackHandoff = remember(api) {
    { zip: ByteArray, fileName: String, body: String ->
        try {
            val staged = withContext(Dispatchers.IO) { File(stagingDir(), fileName).also { it.writeBytes(zip); it.deleteOnExit() } }
            val composed = try {
                api.client.call("desktop.feedback.compose", buildJsonObject {
                    put("path", staged.absolutePath)
                    put("to", FEEDBACK_ADDRESS)
                    put("subject", FEEDBACK_SUBJECT)
                    put("body", body)
                })
                true
            } catch (e: Exception) {
                e.rethrowCancellation()
                false
            }
            if (composed) FeedbackHandoff.Composer
            else FeedbackHandoff.Saved(withContext(Dispatchers.IO) { saveToDownloads(fileName, zip) }.absolutePath)
        } catch (e: Exception) {
            e.rethrowCancellation()
            FeedbackHandoff.Failed("The report could not be saved.")
        }
    }
}

@Composable
actual fun rememberLogSharer(): suspend (String, String) -> FeedbackHandoff = remember {
    { text: String, fileName: String ->
        try {
            FeedbackHandoff.Saved(withContext(Dispatchers.IO) { saveToDownloads(fileName, text.encodeToByteArray()) }.absolutePath)
        } catch (e: Exception) {
            e.rethrowCancellation()
            FeedbackHandoff.Failed("The logs could not be saved.")
        }
    }
}

/** The Mac has no shake; feedback opens from Help → Send Feedback… and Diagnostics. */
@Composable
actual fun ShakeToFeedback(enabled: Boolean) {}
