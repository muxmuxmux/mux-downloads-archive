package io.most.shared

import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.Context
import android.content.Intent
import android.os.Build
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.platform.LocalContext
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.io.File

// Feedback and app-log platform parts for Android (login-and-health.md "Feedback").

actual val feedbackPlatform: String = "android"

actual fun feedbackDeviceInfo(): Map<String, String> = mapOf(
    "manufacturer" to Build.MANUFACTURER.orEmpty(),
    "model" to Build.MODEL.orEmpty(),
    "os" to "Android ${Build.VERSION.RELEASE}",
    "sdk" to Build.VERSION.SDK_INT.toString(),
    "abi" to (Build.SUPPORTED_ABIS.firstOrNull() ?: ""),
)

/** This process's own logcat lines; an app may read its own log without any permission. */
actual suspend fun readAppLog(limit: Int): List<String> = withContext(Dispatchers.IO) {
    val pid = android.os.Process.myPid()
    val process = ProcessBuilder("logcat", "-d", "-v", "threadtime", "--pid=$pid", "-t", limit.coerceIn(1, 5000).toString())
        .redirectErrorStream(true).start()
    try {
        process.inputStream.bufferedReader().useLines { lines -> lines.filter { it.isNotBlank() && !it.startsWith("---------") }.toList() }
            .takeLast(limit)
    } finally {
        process.destroy()
    }
}

/** Report and log files handed to other apps live in the FileProvider's "share" cache path. */
private fun stage(context: Context, name: String, bytes: ByteArray, prefix: String): File {
    val dir = File(context.cacheDir, SharePicture.Dir).apply { mkdirs() }
    // Only the newest report or log file is kept, so earlier ones do not pile up in the cache.
    dir.listFiles()?.filter { it.name.startsWith(prefix) && it.name != name }?.forEach { it.delete() }
    return File(dir, name).also { it.writeBytes(bytes) }
}

@Composable
actual fun rememberFeedbackSender(api: Api): suspend (ByteArray, String, String) -> FeedbackHandoff {
    val context = LocalContext.current
    return remember(context) {
        { zip: ByteArray, fileName: String, body: String ->
            try {
                val file = withContext(Dispatchers.IO) { stage(context, fileName, zip, "mux-feedback-") }
                val uri = FileProvider.getUriForFile(context, SharePicture.authority(context.packageName), file)
                val send = Intent(Intent.ACTION_SEND).setType("application/zip")
                    .putExtra(Intent.EXTRA_EMAIL, arrayOf(FEEDBACK_ADDRESS))
                    .putExtra(Intent.EXTRA_SUBJECT, FEEDBACK_SUBJECT)
                    .putExtra(Intent.EXTRA_TEXT, body)
                    .putExtra(Intent.EXTRA_STREAM, uri)
                    .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                send.clipData = ClipData.newUri(context.contentResolver, fileName, uri)
                val chooser = Intent.createChooser(send, "Send feedback by email").addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                if (context !is android.app.Activity) chooser.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                context.startActivity(chooser)
                FeedbackHandoff.Composer
            } catch (e: ActivityNotFoundException) {
                FeedbackHandoff.Failed("No email app is available.")
            } catch (e: Exception) {
                e.rethrowCancellation()
                FeedbackHandoff.Failed("The report could not be prepared.")
            }
        }
    }
}

@Composable
actual fun rememberLogSharer(): suspend (String, String) -> FeedbackHandoff {
    val context = LocalContext.current
    return remember(context) {
        { text: String, fileName: String ->
            try {
                val file = withContext(Dispatchers.IO) { stage(context, fileName, text.encodeToByteArray(), "mux-logs-") }
                val uri = FileProvider.getUriForFile(context, SharePicture.authority(context.packageName), file)
                val send = Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_STREAM, uri)
                    .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                send.clipData = ClipData.newUri(context.contentResolver, fileName, uri)
                val chooser = Intent.createChooser(send, "Share logs").addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                if (context !is android.app.Activity) chooser.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                context.startActivity(chooser)
                FeedbackHandoff.Composer
            } catch (e: ActivityNotFoundException) {
                FeedbackHandoff.Failed("No app can receive the logs.")
            } catch (e: Exception) {
                e.rethrowCancellation()
                FeedbackHandoff.Failed("The logs could not be shared.")
            }
        }
    }
}
