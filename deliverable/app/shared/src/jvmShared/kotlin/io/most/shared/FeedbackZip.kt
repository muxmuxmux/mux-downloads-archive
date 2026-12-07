package io.most.shared

import java.io.ByteArrayOutputStream
import java.util.zip.ZipEntry
import java.util.zip.ZipOutputStream

actual fun zipFeedbackFiles(files: List<FeedbackFile>): ByteArray {
    val out = ByteArrayOutputStream()
    ZipOutputStream(out).use { zip ->
        for (file in files) {
            zip.putNextEntry(ZipEntry("mux-feedback/" + file.name))
            zip.write(file.content())
            zip.closeEntry()
        }
    }
    return out.toByteArray()
}
