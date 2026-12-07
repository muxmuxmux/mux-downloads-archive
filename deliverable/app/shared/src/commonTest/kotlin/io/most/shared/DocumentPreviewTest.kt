package io.most.shared

import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** File previews by type (views.md "Attachments and emoji") and what the media viewer opens. */
class DocumentPreviewTest {
    @Test
    fun classifiesFiles() {
        val cases = mapOf(
            ("application/pdf" to "report.pdf") to FileKind.Pdf,
            ("application/octet-stream" to "Scan.PDF") to FileKind.Pdf,
            ("application/vnd.openxmlformats-officedocument.wordprocessingml.document" to "cv") to FileKind.Word,
            ("application/octet-stream" to "budget.xlsx") to FileKind.Excel,
            ("application/vnd.openxmlformats-officedocument.presentationml.presentation" to "deck") to FileKind.PowerPoint,
            ("application/json" to "data") to FileKind.Code,
            ("text/plain" to "notes.md") to FileKind.Text,
            ("text/csv" to "list.csv") to FileKind.Code,
            ("text/plain" to "server.log") to FileKind.Text,
            ("text/vcard" to "Nadja.vcf") to FileKind.VCard,
            ("text/calendar" to "event.ics") to FileKind.Calendar,
            ("audio/mpeg" to "song.mp3") to FileKind.Audio,
            ("video/mp4" to "clip.mp4") to FileKind.Video,
            ("application/zip" to "archive.zip") to FileKind.Other,
        )
        for ((input, want) in cases) assertEquals(want, fileKind(input.first, input.second), "$input")
    }

    @Test
    fun sizesAndExcerpts() {
        assertEquals("1.2 MB", humanSize(1_234_567))
        assertEquals("340 KB", humanSize(340_123))
        assertEquals("", humanSize(0))
        assertEquals("a\nb", excerpt("a\r\nb\r\nc", lines = 2))
        assertTrue(excerpt("x".repeat(1000)).length <= 400)
    }

    @Test
    fun whatOpensInTheViewer() {
        val photo = Item(id = 1, blobRef = "b", payload = buildJsonObject { put("msgtype", "m.image") })
        val gif = Item(id = 2, blobRef = "g", payload = buildJsonObject {
            put("msgtype", "m.video"); put("info", buildJsonObject { put("fi.mau.gif", JsonPrimitive(true)) })
        })
        val video = Item(id = 3, blobRef = "v", payload = buildJsonObject { put("msgtype", "m.video") })
        val sticker = Item(id = 4, blobRef = "s", eventType = "m.sticker")
        assertTrue(photo.opensInViewer() && gif.opensInViewer() && sticker.opensInViewer())
        assertFalse(video.opensInViewer())
        assertFalse(photo.copy(redacted = true).opensInViewer())
        assertTrue(gif.toViewerMedia().isVideo && gif.toViewerMedia().animated)
    }
}
