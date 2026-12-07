package io.most.shared

import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.Intent
import android.graphics.Bitmap
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File

/**
 * How a shared picture is handed over (graph.md "Sharing a picture"): one file in the cache's
 * [Dir], overwritten each time, exposed through the app's FileProvider (most_files.xml "share",
 * the manifest's "<applicationId>.files" authority) with read permission only.
 */
internal object SharePicture {
    const val Dir = "share"
    const val File = "mux-share.png"
    const val Mime = "image/png"
    const val Grant = Intent.FLAG_GRANT_READ_URI_PERMISSION
    fun authority(packageName: String) = "$packageName.files"
}

@Composable
actual fun rememberImageSharer(onError: (String) -> Unit): (image: ImageBitmap, title: String) -> Unit {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val reportError by rememberUpdatedState(onError)
    return remember(context) {
        { image: ImageBitmap, title: String ->
            scope.launch {
                val file = try {
                    withContext(Dispatchers.IO) {
                        val dir = File(context.cacheDir, SharePicture.Dir).apply { mkdirs() }
                        File(dir, SharePicture.File).also { f ->
                            f.outputStream().use { image.asAndroidBitmap().compress(Bitmap.CompressFormat.PNG, 100, it) }
                        }
                    }
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    reportError("The picture could not be made")
                    return@launch
                }
                try {
                    val uri = FileProvider.getUriForFile(context, SharePicture.authority(context.packageName), file)
                    val send = Intent(Intent.ACTION_SEND).setType(SharePicture.Mime).putExtra(Intent.EXTRA_STREAM, uri)
                        .putExtra(Intent.EXTRA_TITLE, title).addFlags(SharePicture.Grant)
                    send.clipData = ClipData.newUri(context.contentResolver, title, uri)
                    // The chooser carries the grant too, so its preview can read the picture.
                    val chooser = Intent.createChooser(send, title).addFlags(SharePicture.Grant)
                    if (context !is android.app.Activity) chooser.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                    context.startActivity(chooser)
                } catch (e: ActivityNotFoundException) {
                    reportError("No app on this phone can share this")
                } catch (e: IllegalArgumentException) {
                    android.util.Log.w("most", "Share: no FileProvider path for the picture", e)
                    reportError("This picture cannot be shared")
                } catch (e: RuntimeException) {
                    android.util.Log.w("most", "Share: the share sheet did not open", e)
                    reportError("The share sheet could not open")
                }
            }
            Unit
        }
    }
}
