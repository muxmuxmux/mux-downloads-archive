package io.most.shared

import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.toComposeImageBitmap
import androidx.compose.ui.window.DialogWindow
import com.google.zxing.BarcodeFormat
import com.google.zxing.qrcode.QRCodeWriter
import java.awt.Desktop
import java.awt.FileDialog
import java.awt.Frame
import java.awt.Toolkit
import java.awt.datatransfer.StringSelection
import java.io.File
import java.net.URI
import java.nio.file.Files
import java.text.Normalizer
import java.util.Locale
import javax.imageio.ImageIO
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

private const val Unavailable = "Unavailable on this Mac preview."

/** Window keyboard actions enter shared navigation through this stack. */
object DesktopBackActions {
    private val handlers = mutableListOf<() -> Unit>()
    internal fun add(handler: () -> Unit) { handlers.add(handler) }
    internal fun remove(handler: () -> Unit) { handlers.remove(handler) }
    fun back() { handlers.lastOrNull()?.invoke() }
}

@Composable actual fun PlatformBackHandler(enabled: Boolean, onBack: () -> Unit) {
    val current by rememberUpdatedState(onBack)
    DisposableEffect(enabled) {
        val handler = { current() }
        if (enabled) DesktopBackActions.add(handler)
        onDispose { if (enabled) DesktopBackActions.remove(handler) }
    }
}

@Composable actual fun PlatformPredictiveBackHandler(
    enabled: Boolean, onProgress: (Float) -> Unit, onCancel: () -> Unit, onBack: () -> Unit,
) = PlatformBackHandler(enabled, onBack)

@Composable actual fun ViewerDialog(
    edgeToEdge: Boolean, hideSystemBars: Boolean, onDismiss: () -> Unit, content: @Composable () -> Unit,
) = DialogWindow(onCloseRequest = onDismiss, title = "mux") {
    CompositionLocalProvider(LocalMacEmailWindow provides window, content = content)
}

actual fun normalizeNfkc(text: String): String = Normalizer.normalize(text, Normalizer.Form.NFKC)
actual fun platformLanguageName(code: String): String =
    Locale.forLanguageTag(code).getDisplayLanguage(Locale.ENGLISH).ifBlank { code }
@Composable actual fun rememberReducedMotion(): Boolean = false
@Composable actual fun rememberAppBuildInfo(): AppBuildInfo = AppBuildInfo("1.0.0", 1, null)
actual fun readBundledLicences(): String? = null

private fun openFile(path: String): String? =
    runCatching { Desktop.getDesktop().open(File(path)) }.exceptionOrNull()?.localizedMessage

private fun browse(url: String): String? = runCatching {
    val uri = URI(url)
    require(uri.scheme?.lowercase() in setOf("https", "http")) { "Unsupported link type." }
    Desktop.getDesktop().browse(uri)
}.exceptionOrNull()?.localizedMessage

@Composable actual fun rememberLinkPlatform(): LinkPlatform = remember {
    object : LinkPlatform {
        override fun open(url: String, how: LinkOpenHow, inAppBrowser: Boolean): String? =
            if (how == LinkOpenHow.AppOnly) Unavailable else browse(url)

        override fun share(url: String) {
            Toolkit.getDefaultToolkit().systemClipboard.setContents(StringSelection(url), null)
        }
    }
}

@Composable actual fun rememberUrlOpener(onError: (String) -> Unit): (String) -> Unit =
    { url -> browse(url)?.let(onError) }
@Composable actual fun rememberFileOpener(onError: (String) -> Unit): (String, String) -> Unit =
    { path, _ -> openFile(path)?.let(onError) }

@Composable actual fun rememberPicker(
    onPicked: (PickSource, PickedFile?) -> Unit,
    onError: (String) -> Unit,
    onGalleryPicked: ((List<PickedFile>) -> Unit)?,
): (PickSource) -> Unit = { source ->
    if (source != PickSource.File && source != PickSource.Gallery) onError(Unavailable)
    else runCatching {
        val dialog = FileDialog(null as Frame?, "Choose a file", FileDialog.LOAD)
        try {
            val gallery = onGalleryPicked.takeIf { source == PickSource.Gallery }
            dialog.isMultipleMode = gallery != null
            dialog.isVisible = true
            fun picked(file: File): PickedFile =
                PickedFile(file.absolutePath, Files.probeContentType(file.toPath()) ?: "application/octet-stream", file.name)
            if (gallery != null) gallery(dialog.files.map(::picked))
            else onPicked(source, dialog.files.firstOrNull()?.let(::picked))
        } finally {
            dialog.dispose()
        }
    }.onFailure { onError(it.localizedMessage ?: "Could not open the file picker.") }
}

actual fun decodeImage(bytes: ByteArray): ImageBitmap? =
    runCatching { ImageIO.read(bytes.inputStream())?.toComposeImageBitmap() }.getOrNull()

actual fun loadImageFile(path: String, maxSize: Int): ImageBitmap? = runCatching {
    ImageIO.createImageInputStream(File(path)).use { input ->
        val reader = ImageIO.getImageReaders(input).asSequence().firstOrNull() ?: return null
        try {
            reader.input = input
            val sample = (maxOf(reader.getWidth(0), reader.getHeight(0)) / maxSize.coerceAtLeast(1)).coerceAtLeast(1)
            val options = reader.defaultReadParam.apply { setSourceSubsampling(sample, sample, 0, 0) }
            reader.read(0, options).toComposeImageBitmap()
        } finally {
            reader.dispose()
        }
    }
}.getOrNull()

actual fun loadImageUpright(path: String, maxSize: Int): ImageBitmap? = loadImageFile(path, maxSize)
actual fun writeSquareCrop(path: String, left: Float, top: Float, width: Float, height: Float, outPx: Int): String? = null
actual suspend fun findFace(path: String): FaceBox? = null
actual suspend fun findFaces(path: String): List<FaceBox> = emptyList()
actual fun copyContentPhoto(uri: String): String? = null
actual fun viewerImageInfo(path: String): ViewerImageInfo? = null
actual fun decodeViewerImage(path: String, info: ViewerImageInfo, sample: Int): ImageBitmap? = loadImageFile(path, 2048)
actual fun openViewerRegionSource(path: String): ViewerRegionSource? = null
actual fun fileSizeOf(path: String): Long = File(path).length()
actual fun loadVideoFrame(path: String, maxSize: Int): ImageBitmap? = null
actual fun pdfPageCount(path: String): Int = 0
actual fun renderPdfPage(path: String, index: Int, width: Int): ImageBitmap? = null
actual fun loadPdfFirstPage(path: String, maxSize: Int): ImageBitmap? = null
@Composable actual fun AnimatedMedia(path: String, isVideo: Boolean, modifier: Modifier) {
    if (isVideo) VideoPlayer(path, modifier)
    else {
        val image = remember(path) { loadImageFile(path, 1024) }
        if (image != null) androidx.compose.foundation.Image(image, contentDescription = null, modifier = modifier)
    }
}

@Composable internal actual fun VideoPlayer(
    path: String, modifier: Modifier, onPlayback: ((Boolean) -> Unit)?, photoPlayback: PhotoVideoPlayback?,
    waitForFirstFrame: Boolean,
    onPresented: (() -> Unit)?,
    playing: Boolean,
    onPlayerError: ((Int, Int) -> Unit)?,
    onProgress: ((Long, Long) -> Unit)?,
    onEnded: (() -> Unit)?,
) {
    if (waitForFirstFrame) androidx.compose.runtime.LaunchedEffect(path) { onPlayback?.invoke(true) }
    androidx.compose.material3.TextButton(onClick = {
        if (openFile(path) == null) onPresented?.invoke()
    }, modifier = modifier) { Text("Open video") }
}

@Composable internal actual fun rememberEmailAttachmentFiles(api: Api): EmailAttachmentFiles = remember(api) {
    EmailAttachmentFiles { id, attachment, preview ->
        val file = api.emailAttachment(id, attachment.part, preview)
        file.path.takeIf { it.isNotBlank() }?.let { EmailAttachmentFile(file, it) }
    }
}

@Composable actual fun rememberAttachmentActions(onError: (String) -> Unit, onDone: (String) -> Unit): AttachmentActions =
    object : AttachmentActions {
        override fun open(path: String, mime: String) { openFile(path)?.let(onError) }
        override fun openWith(path: String, mime: String) = open(path, mime)
        override fun share(path: String, mime: String, name: String) { onError(Unavailable) }
        override suspend fun saveToDownloads(path: String, mime: String, name: String) {
            withContext(Dispatchers.IO) {
                runCatching {
                    val target = File(System.getProperty("user.home"), "Downloads").resolve(File(name).name)
                    File(path).copyTo(target)
                }
            }.fold({ onDone("Saved to Downloads") }, { onError(it.localizedMessage ?: "Could not save the file.") })
        }
    }

actual fun encodeQr(text: String): QrMatrix? = runCatching {
    val qr = QRCodeWriter().encode(text, BarcodeFormat.QR_CODE, 1, 1)
    QrMatrix(qr.width, BooleanArray(qr.width * qr.height) { qr[it % qr.width, it / qr.width] })
}.getOrNull()

internal actual suspend fun logStoryVideoFailure(
    stage: StoryVideoFailure, path: String?, mime: String, what: Int?, extra: Int?,
) = Unit

/** Friends' voices are Android only (talk-mode.md "Platforms"). */
@Composable actual fun rememberClipPicker(
    onPicked: (PickedFile?) -> Unit,
    onError: (String) -> Unit,
    onImporting: (Boolean) -> Unit,
): (ClipPick) -> Unit = { onError(Unavailable) }
