package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

// File previews by type in bubbles and email attachments, and the PDF and text viewers (views.md
// "Attachments and emoji").

enum class FileKind { Pdf, Image, Video, Audio, Text, Code, Word, Excel, PowerPoint, VCard, Calendar, Other }

private val textExts = setOf("txt", "md", "markdown", "log", "rtf")
private val codeExts = setOf("json", "csv", "tsv", "xml", "yaml", "yml", "toml", "ini", "kt", "kts", "java", "go", "py", "js", "ts",
    "swift", "c", "h", "cpp", "rs", "sh", "sql", "html", "css")

/** What kind of file a name and type are, for its preview. The extension wins over a vague type. */
fun fileKind(mime: String, name: String): FileKind {
    val m = mime.substringBefore(';').trim().lowercase()
    val ext = name.substringAfterLast('.', "").lowercase()
    return when {
        m == "application/pdf" || ext == "pdf" -> FileKind.Pdf
        m.startsWith("text/vcard") || m == "text/x-vcard" || ext == "vcf" -> FileKind.VCard
        m.startsWith("text/calendar") || ext == "ics" -> FileKind.Calendar
        ext in setOf("doc", "docx", "odt") || "wordprocessingml" in m || m == "application/msword" -> FileKind.Word
        ext in setOf("xls", "xlsx", "ods") || "spreadsheetml" in m || m == "application/vnd.ms-excel" -> FileKind.Excel
        ext in setOf("ppt", "pptx", "odp") || "presentationml" in m || m == "application/vnd.ms-powerpoint" -> FileKind.PowerPoint
        ext in codeExts || m == "application/json" || m == "text/csv" || m == "application/xml" -> FileKind.Code
        ext in textExts || m.startsWith("text/") -> FileKind.Text
        m.startsWith("image/") -> FileKind.Image
        m.startsWith("video/") -> FileKind.Video
        m.startsWith("audio/") -> FileKind.Audio
        else -> FileKind.Other
    }
}

/** "1.2 MB", "340 KB", "12 bytes". */
fun humanSize(bytes: Long): String = when {
    bytes >= 1_000_000 -> "${(bytes / 100_000) / 10.0} MB"
    bytes >= 1_000 -> "${bytes / 1_000} KB"
    bytes > 0 -> "$bytes bytes"
    else -> ""
}

/** The first [lines] lines of a text, at most [chars] characters. */
fun excerpt(text: String, lines: Int = 6, chars: Int = 400): String =
    text.replace("\r\n", "\n").lineSequence().take(lines).joinToString("\n").take(chars).trimEnd()

internal fun Item.fileSize(): Long =
    (((payload as? JsonObject)?.get("info") as? JsonObject)?.get("size") as? JsonPrimitive)?.content?.toLongOrNull() ?: 0

/** The PDF and text viewers, opened from cards anywhere. */
object DocumentViewerState {
    private var selection by mutableStateOf<Pair<String, String>?>(null)
    private var onPdfClosed: (() -> Unit)? = null
    var pdf: Pair<String, String>?
        get() = selection
        set(value) = replacePdf(value, null)
    var text by mutableStateOf<Triple<String, String, Boolean>?>(null)

    internal fun openPdf(path: String, name: String, onClose: () -> Unit) = replacePdf(path to name, onClose)

    private fun replacePdf(file: Pair<String, String>?, onClose: (() -> Unit)?) {
        val release = onPdfClosed
        onPdfClosed = onClose
        selection = file
        release?.invoke()
    }
}

/** The preview of a chat file by its type; plain files keep the file chip. */
@Composable
fun DocumentCard(api: Api, item: Item) {
    val kind = fileKind(item.mime(), item.fileName())
    val path by produceState<String?>(null, item.blobRef) {
        value = runCatching { api.mediaPath("mxc://most.local/${item.blobRef}") }.getOrNull()
    }
    val size = item.fileSize().takeIf { it > 0 } ?: path?.let { fileSizeOf(it) } ?: 0
    when (kind) {
        FileKind.Pdf -> PdfCard(path, item.fileName(), size)
        FileKind.Audio -> Column {
            VoiceNotePlayer(api, item)
            Text(item.fileName(), style = MaterialTheme.typography.labelSmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
                modifier = Modifier.padding(horizontal = 10.dp))
        }
        FileKind.Text, FileKind.Code -> TextCard(path, item.fileName(), kind == FileKind.Code)
        FileKind.Word, FileKind.Excel, FileKind.PowerPoint -> OfficeCard(path, item.fileName(), item.mime(), kind, size)
        else -> FileChip(api, item)
    }
}

/** A PDF's first page, name, pages and size; tapping opens the PDF viewer. */
@Composable
fun PdfCard(path: String?, name: String, size: Long) {
    val thumb by produceState<ImageBitmap?>(null, path) { value = path?.let { loadPdfFirstPage(it, 480) } }
    val pages by produceState(0, path) { value = path?.let { pdfPageCount(it) } ?: 0 }
    Column(Modifier.padding(start = 6.dp, end = 6.dp, top = 6.dp).fillMaxWidth().clip(RoundedCornerShape(10.dp))
        .background(MaterialTheme.colorScheme.surface.copy(alpha = 0.6f))
        .clickable(enabled = path != null) { path?.let { DocumentViewerState.pdf = it to name } }) {
        thumb?.let { Image(it, contentDescription = name, contentScale = ContentScale.Crop, alignment = Alignment.TopCenter,
            modifier = Modifier.fillMaxWidth().heightIn(max = 180.dp).aspectRatio(1.4f)) }
        Row(Modifier.padding(8.dp), verticalAlignment = Alignment.CenterVertically) {
            TypeMark("PDF", Color(0xFFD93025))
            Column(Modifier.padding(start = 8.dp)) {
                Text(name.ifBlank { "Document.pdf" }, maxLines = 1, overflow = TextOverflow.Ellipsis, fontWeight = FontWeight.Medium)
                Text(listOfNotNull(pages.takeIf { it > 0 }?.let { if (it == 1) "1 page" else "$it pages" }, humanSize(size).ifBlank { null })
                    .joinToString(" · "), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
    }
}

@Composable
private fun TextCard(path: String?, name: String, code: Boolean) {
    val services = rememberDeviceServices()
    val text by produceState<String?>(null, path) { value = path?.let { services.readText(it) } }
    val t = text
    Column(Modifier.padding(start = 6.dp, end = 6.dp, top = 6.dp).fillMaxWidth().clip(RoundedCornerShape(10.dp))
        .background(MaterialTheme.colorScheme.surface.copy(alpha = 0.6f))
        .clickable(enabled = t != null) { t?.let { DocumentViewerState.text = Triple(name, it, code) } }.padding(8.dp)) {
        Text(name, maxLines = 1, overflow = TextOverflow.Ellipsis, fontWeight = FontWeight.Medium)
        if (t != null) Text(excerpt(t), fontFamily = if (code) FontFamily.Monospace else FontFamily.Default, fontSize = 12.sp,
            maxLines = 6, overflow = TextOverflow.Ellipsis, color = MaterialTheme.colorScheme.onSurfaceVariant)
        else Text("Too large to preview", style = MaterialTheme.typography.labelSmall)
    }
}

@Composable
private fun OfficeCard(path: String?, name: String, mime: String, kind: FileKind, size: Long) {
    val open = rememberFileOpener {}
    val (mark, color, app) = when (kind) {
        FileKind.Word -> Triple("W", Color(0xFF2B579A), "Word document")
        FileKind.Excel -> Triple("X", Color(0xFF217346), "Excel spreadsheet")
        else -> Triple("P", Color(0xFFB7472A), "PowerPoint presentation")
    }
    Row(Modifier.padding(start = 6.dp, end = 6.dp, top = 6.dp).fillMaxWidth().clip(RoundedCornerShape(10.dp))
        .background(MaterialTheme.colorScheme.surface.copy(alpha = 0.6f))
        .clickable(enabled = path != null) { path?.let { open(it, mime.ifBlank { "application/octet-stream" }) } }.padding(8.dp),
        verticalAlignment = Alignment.CenterVertically) {
        TypeMark(mark, color)
        Column(Modifier.padding(start = 8.dp)) {
            Text(name.ifBlank { app }, maxLines = 1, overflow = TextOverflow.Ellipsis, fontWeight = FontWeight.Medium)
            Text(listOf(app, humanSize(size)).filter { it.isNotBlank() }.joinToString(" · "), style = MaterialTheme.typography.labelSmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

@Composable
private fun TypeMark(label: String, color: Color) {
    Box(Modifier.size(34.dp).clip(RoundedCornerShape(6.dp)).background(color), contentAlignment = Alignment.Center) {
        Text(label, color = Color.White, fontWeight = FontWeight.Bold, fontSize = if (label.length > 1) 11.sp else 16.sp)
    }
}

/** The PDF and text viewers, placed once at the app's root. */
@Composable
fun DocumentViewerHost() {
    DocumentViewerState.pdf?.let { (path, name) -> PdfViewer(path, name) { DocumentViewerState.pdf = null } }
    DocumentViewerState.text?.let { (name, text, code) ->
        AlertDialog(
            onDismissRequest = { DocumentViewerState.text = null },
            title = { Text(name, maxLines = 1, overflow = TextOverflow.Ellipsis) },
            text = {
                SelectionContainer {
                    Text(text, fontFamily = if (code) FontFamily.Monospace else FontFamily.Default, fontSize = 13.sp,
                        modifier = Modifier.heightIn(max = 480.dp).verticalScroll(rememberScrollState()))
                }
            },
            confirmButton = { TextButton(onClick = { DocumentViewerState.text = null }) { Text("Close") } },
        )
    }
}

/** A PDF's pages in a scrolling list; pinch zooms the pages. */
@Composable
private fun PdfViewer(path: String, name: String, onClose: () -> Unit) {
    val scope = rememberCoroutineScope()
    var note by remember { mutableStateOf<String?>(null) }
    val actions = rememberAttachmentActions(onError = { note = it }, onDone = { note = it })
    val pages by produceState(0, path) { value = pdfPageCount(path) }
    var zoom by remember { mutableFloatStateOf(1f) }
    val fileName = if (name.endsWith(".pdf", true)) name else "$name.pdf"
    Dialog(onDismissRequest = onClose, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize(), color = Color(0xFF303030)) {
            Column(Modifier.fillMaxSize()) {
                Row(Modifier.fillMaxWidth().background(Color.Black.copy(alpha = 0.6f)), verticalAlignment = Alignment.CenterVertically) {
                    CloseIconButton(onClose, tint = Color.White)
                    Text(name, color = Color.White, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                    TextButton(onClick = { scope.launch {
                        actions.prepareForExternal(path, fileName)?.let { actions.share(it, "application/pdf", fileName) }
                    } }) { Text("Share", color = Color.White) }
                    TextButton(onClick = { scope.launch { actions.saveToDownloads(path, "application/pdf", fileName) } }) { Text("Save", color = Color.White) }
                    TextButton(onClick = { scope.launch {
                        actions.prepareForExternal(path, fileName)?.let { actions.openWith(it, "application/pdf") }
                    } }) { Text("Open with", color = Color.White) }
                }
                note?.let { Text(it, color = Color.White, modifier = Modifier.padding(8.dp)) }
                LazyColumn(
                    Modifier.fillMaxSize()
                        .pointerInput(path) {
                            // Two fingers zoom the pages; one finger scrolls the list.
                            awaitEachGesture {
                                awaitFirstDown(requireUnconsumed = false)
                                do {
                                    val event = awaitPointerEvent()
                                    if (event.changes.count { it.pressed } > 1) {
                                        zoom = (zoom * event.calculateZoom()).coerceIn(1f, 4f)
                                        event.changes.forEach { it.consume() }
                                    }
                                } while (event.changes.any { it.pressed })
                            }
                        }
                        .graphicsLayer { scaleX = zoom; scaleY = zoom; transformOrigin = androidx.compose.ui.graphics.TransformOrigin(0.5f, 0f) },
                ) {
                    items(pages) { i ->
                        val bmp by produceState<ImageBitmap?>(null, path, i) { value = renderPdfPage(path, i, 1400) }
                        Box(Modifier.fillMaxWidth().padding(8.dp), contentAlignment = Alignment.Center) {
                            val b = bmp
                            if (b != null) Image(b, contentDescription = "Page ${i + 1}", contentScale = ContentScale.FillWidth, modifier = Modifier.fillMaxWidth())
                            else Box(Modifier.fillMaxWidth().aspectRatio(0.71f).background(Color.White))
                        }
                    }
                }
            }
        }
    }
}
