package io.most.shared

import android.Manifest
import android.annotation.SuppressLint
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.BitmapFactory
import android.location.LocationManager
import android.media.MediaMetadataRetriever
import android.media.MediaPlayer
import android.net.Uri
import android.os.Build
import android.os.CancellationSignal
import android.os.SystemClock
import android.provider.ContactsContract
import android.provider.OpenableColumns
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.core.content.ContextCompat
import androidx.core.content.FileProvider
import androidx.core.location.LocationManagerCompat
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File
import java.util.UUID

// Android pickers, recorder, location, viewer and player (views.md "Attachments and emoji").

private fun Context.fileAuthority() = "$packageName.files"

/** The app's scratch folder for picked and recorded files; the core copies them out. Files older
 * than a day are removed. */
internal fun Context.pickDir(): File = File(cacheDir, "picked").apply {
    mkdirs()
    val dayAgo = System.currentTimeMillis() - 24 * 3600_000L
    listFiles()?.filter { it.lastModified() < dayAgo }?.forEach { it.delete() }
}

private fun safeName(name: String): String = name.replace(Regex("[/\\\\:\\u0000]"), "_").take(120).ifBlank { "file" }

/** Copies a picked content URI into the scratch folder and reads what the core needs to know. */
private fun Context.copyPicked(uri: Uri, directory: File = pickDir(), normalizePhoto: Boolean = false): PickedFile? {
    var name = "file"
    contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { c ->
        if (c.moveToFirst() && !c.isNull(0)) name = c.getString(0)
    }
    val mime = contentResolver.getType(uri) ?: "application/octet-stream"
    val out = File(directory, UUID.randomUUID().toString() + "-" + safeName(name))
    val input = contentResolver.openInputStream(uri) ?: return null
    try {
        input.use { data -> out.outputStream().use { data.copyTo(it) } }
        if (normalizePhoto) normalizeOutgoingPhoto(out, mime)
        return describe(out, mime, name)
    } catch (e: Exception) {
        out.delete()
        throw e
    }
}

private suspend fun Context.copyGallery(uris: List<Uri>): List<PickedFile> {
    val directory = pickDir()
    val files = ArrayList<PickedFile>(uris.size)
    try {
        for (uri in uris) {
            currentCoroutineContext().ensureActive()
            files += copyPicked(uri, directory, normalizePhoto = true)
                ?: throw IllegalStateException("A selected file couldn’t be read")
        }
        return files
    } catch (e: Exception) {
        files.forEach { File(it.path).delete() }
        throw e
    }
}

/** Adds the dimensions and length of an image or video file. */
private fun describe(file: File, mime: String, name: String): PickedFile {
    var w = 0
    var h = 0
    var dur = 0
    when {
        mime.startsWith("image/") -> {
            val o = BitmapFactory.Options().apply { inJustDecodeBounds = true }
            BitmapFactory.decodeFile(file.path, o)
            w = o.outWidth.coerceAtLeast(0); h = o.outHeight.coerceAtLeast(0)
        }
        mime.startsWith("video/") || mime.startsWith("audio/") -> runCatching {
            MediaMetadataRetriever().apply {
                setDataSource(file.path)
                w = extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_WIDTH)?.toIntOrNull() ?: 0
                h = extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_HEIGHT)?.toIntOrNull() ?: 0
                dur = extractMetadata(MediaMetadataRetriever.METADATA_KEY_DURATION)?.toIntOrNull() ?: 0
                release()
            }
        }
    }
    return PickedFile(file.path, mime, name, w, h, dur)
}

/** Builds a vCard from one picked phone contact (no contacts permission needed for the picked row). */
private fun Context.contactCard(uri: Uri): PickedFile? {
    var name = ""
    var number = ""
    contentResolver.query(uri, arrayOf(ContactsContract.CommonDataKinds.Phone.DISPLAY_NAME, ContactsContract.CommonDataKinds.Phone.NUMBER),
        null, null, null)?.use { c ->
        if (c.moveToFirst()) {
            name = c.getString(0).orEmpty()
            number = c.getString(1).orEmpty()
        }
    }
    if (number.isBlank()) return null
    fun esc(s: String) = s.replace("\\", "\\\\").replace(";", "\\;").replace(",", "\\,").replace("\n", "\\n")
    val vcard = "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:${esc(name.ifBlank { number })}\r\nN:${esc(name)};;;;\r\nTEL;TYPE=CELL:${esc(number)}\r\nEND:VCARD\r\n"
    val fileName = safeName(name.ifBlank { "contact" }) + ".vcf"
    val out = File(pickDir(), UUID.randomUUID().toString() + "-" + fileName)
    out.writeText(vcard)
    return PickedFile(out.path, "text/vcard", fileName)
}

@Composable
actual fun rememberPicker(
    onPicked: (PickSource, PickedFile?) -> Unit,
    onError: (String) -> Unit,
    onGalleryPicked: ((List<PickedFile>) -> Unit)?,
): (PickSource) -> Unit {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val latestGallery = rememberUpdatedState(onGalleryPicked)
    fun <T> deliver(onResult: (T) -> Unit, work: suspend () -> T) {
        scope.launch {
            try {
                onResult(withContext(Dispatchers.IO) { work() })
            } catch (e: Exception) {
                e.rethrowCancellation()
                onError(e.message ?: "The file cannot be read")
            }
        }
    }
    fun deliver(source: PickSource, work: () -> PickedFile?) = deliver({ onPicked(source, it) }) { work() }
    val cameraFile = remember { arrayOfNulls<File>(1) }
    val chatCamera = remember { booleanArrayOf(false) }
    val camera = rememberLauncherForActivityResult(ActivityResultContracts.TakePicture()) { ok ->
        val f = cameraFile[0]
        if (!ok || f == null || f.length() == 0L) onPicked(PickSource.Camera, null)
        else {
            val normalize = chatCamera[0]
            deliver(PickSource.Camera) {
                if (normalize) normalizeOutgoingPhoto(f, "image/jpeg")
                describe(f, "image/jpeg", "photo.jpg")
            }
        }
    }
    val gallery = rememberLauncherForActivityResult(ActivityResultContracts.PickVisualMedia()) { uri ->
        if (uri == null) onPicked(PickSource.Gallery, null) else deliver(PickSource.Gallery) { context.copyPicked(uri) }
    }
    val galleryBatch = rememberLauncherForActivityResult(ActivityResultContracts.PickMultipleVisualMedia()) { uris ->
        if (uris.isEmpty()) latestGallery.value?.invoke(emptyList())
        else deliver({ files -> latestGallery.value?.invoke(files) }) { context.copyGallery(uris) }
    }
    val file = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        if (uri == null) onPicked(PickSource.File, null) else deliver(PickSource.File) { context.copyPicked(uri) }
    }
    val contact = rememberLauncherForActivityResult(ActivityResultContracts.StartActivityForResult()) { res ->
        val uri = res.data?.data
        if (uri == null) onPicked(PickSource.Contact, null) else deliver(PickSource.Contact) { context.contactCard(uri) }
    }
    return { source ->
        try {
            when (source) {
                PickSource.Camera -> {
                    val f = File(context.pickDir(), "camera-${UUID.randomUUID()}.jpg")
                    cameraFile[0] = f
                    chatCamera[0] = onGalleryPicked != null
                    camera.launch(FileProvider.getUriForFile(context, context.fileAuthority(), f))
                }
                PickSource.Gallery -> {
                    val request = PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageAndVideo)
                    if (onGalleryPicked != null) galleryBatch.launch(request) else gallery.launch(request)
                }
                PickSource.File -> file.launch(arrayOf("*/*"))
                // Events come from the device calendar or the quick form (EventPicker), never a file picker.
                PickSource.Event -> onPicked(PickSource.Event, null)
                PickSource.Contact -> contact.launch(Intent(Intent.ACTION_PICK, ContactsContract.CommonDataKinds.Phone.CONTENT_URI))
            }
        } catch (e: ActivityNotFoundException) {
            onError("No app on this phone can do that")
        }
    }
}

@SuppressLint("MissingPermission")
private fun Context.currentLocation(onLocation: (Double, Double) -> Unit, onError: (String) -> Unit) {
    val lm = getSystemService(LocationManager::class.java)
    val enabled = listOf("fused", LocationManager.GPS_PROVIDER, LocationManager.NETWORK_PROVIDER)
        .filter { runCatching { lm.isProviderEnabled(it) }.getOrDefault(false) }
    if (enabled.isEmpty()) {
        onError("Location is turned off")
        return
    }
    val fine = ContextCompat.checkSelfPermission(this, Manifest.permission.ACCESS_FINE_LOCATION) == PackageManager.PERMISSION_GRANTED
    val providers = if (fine) enabled else enabled.filter { it != LocationManager.GPS_PROVIDER }
    if (providers.isEmpty()) {
        onError("The current location is not available")
        return
    }
    val now = SystemClock.elapsedRealtimeNanos()
    val last = providers.mapNotNull { runCatching { lm.getLastKnownLocation(it) }.getOrNull() }
        .filter { now - it.elapsedRealtimeNanos in 0 until 2 * 60_000_000_000L }
        .maxByOrNull { it.elapsedRealtimeNanos }
    if (last != null) {
        onLocation(last.latitude, last.longitude)
        return
    }
    val cancellationSignal: CancellationSignal? = null
    LocationManagerCompat.getCurrentLocation(lm, providers.first(), cancellationSignal, mainExecutor) { loc ->
        if (loc != null) onLocation(loc.latitude, loc.longitude) else onError("The current location is not available")
    }
}

@Composable
actual fun rememberLocationRequest(onLocation: (lat: Double, lng: Double) -> Unit, onError: (String) -> Unit,
    permissionError: String): () -> Unit {
    val context = LocalContext.current
    fun readLocation() {
        try {
            context.currentLocation(onLocation, onError)
        } catch (_: SecurityException) {
            onError(permissionError)
        }
    }
    val permission = rememberLauncherForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) { granted ->
        if (granted.values.any { it }) readLocation() else onError(permissionError)
    }
    return {
        val fine = ContextCompat.checkSelfPermission(context, Manifest.permission.ACCESS_FINE_LOCATION) == PackageManager.PERMISSION_GRANTED
        val coarse = ContextCompat.checkSelfPermission(context, Manifest.permission.ACCESS_COARSE_LOCATION) == PackageManager.PERMISSION_GRANTED
        if (fine || coarse) readLocation()
        else permission.launch(arrayOf(Manifest.permission.ACCESS_FINE_LOCATION, Manifest.permission.ACCESS_COARSE_LOCATION))
    }
}

@Composable
actual fun rememberFileOpener(onError: (String) -> Unit): (path: String, mime: String) -> Unit {
    val context = LocalContext.current
    return { path, mime ->
        try {
            // A Quick Share arrival is opened where it is, with most's read grant passed on (nearby-share.md).
            val uri = if (isContentUri(path)) Uri.parse(path) else FileProvider.getUriForFile(context, context.fileAuthority(), File(path))
            val intent = Intent(Intent.ACTION_VIEW).setDataAndType(uri, mime.substringBefore(';').ifBlank { "*/*" })
                .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
            context.startActivity(intent)
        } catch (e: ActivityNotFoundException) {
            onError("No app on this phone opens this file")
        } catch (e: IllegalArgumentException) {
            onError("This file cannot be opened")
        }
    }
}

@Composable
actual fun rememberUrlOpener(onError: (String) -> Unit): (url: String) -> Unit {
    val context = LocalContext.current
    return { url ->
        try {
            val uri = Uri.parse(url)
            val intent = if (uri.scheme == "smsto") {
                Intent(Intent.ACTION_SENDTO, uri).apply {
                    android.provider.Telephony.Sms.getDefaultSmsPackage(context)?.let { setPackage(it) }
                }
            } else Intent(Intent.ACTION_VIEW, uri)
            context.startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        } catch (e: ActivityNotFoundException) {
            onError("No app on this phone opens this link")
        }
    }
}

private class AndroidAudioPlayer : AudioPlayer {
    private var player: MediaPlayer? = null
    private var current: String? = null

    override fun toggle(path: String) {
        val p = player
        if (p != null && current == path) {
            if (p.isPlaying) p.pause() else p.start()
            return
        }
        release()
        val mp = MediaPlayer()
        try {
            mp.setDataSource(path)
            mp.setOnCompletionListener { release() }
            mp.prepare()
            mp.start()
        } catch (e: Exception) {
            mp.release()
            return
        }
        player = mp
        current = path
    }

    override fun isPlaying(path: String): Boolean = current == path && runCatching { player?.isPlaying == true }.getOrDefault(false)

    override fun positionMs(path: String): Int = if (current == path) runCatching { player?.currentPosition ?: 0 }.getOrDefault(0) else 0

    fun release() {
        player?.release()
        player = null
        current = null
    }
}

@Composable
actual fun rememberAudioPlayer(): AudioPlayer {
    val player = remember { AndroidAudioPlayer() }
    DisposableEffect(player) { onDispose { player.release() } }
    return player
}

actual fun loadVideoFrame(path: String, maxSize: Int): ImageBitmap? = if (isContentUri(path)) loadContentThumbnail(path, maxSize, video = true) else runCatching {
    val r = MediaMetadataRetriever()
    try {
        r.setDataSource(path)
        r.getScaledFrameAtTime(0, MediaMetadataRetriever.OPTION_CLOSEST_SYNC, maxSize, maxSize)?.asImageBitmap()
    } finally {
        r.release()
    }
}.getOrNull()

/** The Voice clone page's device pickers (talk-mode.md "The Voice clone page"): any audio or video file, or a gallery video. */
@Composable
actual fun rememberClipPicker(
    onPicked: (PickedFile?) -> Unit,
    onError: (String) -> Unit,
    onImporting: (Boolean) -> Unit,
): (ClipPick) -> Unit {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val picked by rememberUpdatedState(onPicked)
    val error by rememberUpdatedState(onError)
    val importing by rememberUpdatedState(onImporting)

    fun deliver(uri: Uri?) {
        if (uri == null) { picked(null); return }
        scope.launch {
            var staged: PickedFile? = null
            try {
                importVoiceClip(
                    copy = {
                        withContext(Dispatchers.IO) {
                            context.copyPicked(uri)?.also { staged = it }
                        }
                    },
                    onImporting = { importing(it) },
                    onPicked = {
                        picked(it)
                        staged = null
                    },
                    onError = { error(it) },
                )
            } finally {
                // Leaving the page cancels the result, even if the provider's stream finishes later.
                staged?.let { file ->
                    withContext(NonCancellable + Dispatchers.IO) { File(file.path).delete() }
                }
            }
        }
    }
    val document = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { deliver(it) }
    val video = rememberLauncherForActivityResult(ActivityResultContracts.PickVisualMedia()) { deliver(it) }
    return { pick ->
        try {
            when (pick) {
                ClipPick.Audio -> document.launch(arrayOf("audio/*", "video/*"))
                ClipPick.Video -> video.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.VideoOnly))
            }
        } catch (e: ActivityNotFoundException) {
            error("No app on this phone can do that")
        }
    }
}
