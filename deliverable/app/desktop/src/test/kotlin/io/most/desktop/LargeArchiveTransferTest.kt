package io.most.desktop

import io.most.shared.ArchiveDestinationSpace
import io.most.shared.ArchiveFingerprint
import io.most.shared.ArchiveTransferFiles
import io.most.shared.CoreError
import io.most.shared.verifySavedArchive
import java.io.InputStream
import java.nio.file.Files
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertTrue
import kotlinx.coroutines.runBlocking

class LargeArchiveTransferTest {
    @Test fun streamingReadbackCountsPastSignedIntWithoutCreatingAnArtifact() = runBlocking {
        val bytes = Int.MAX_VALUE.toLong() + 65_537
        fun zeros() = object : InputStream() {
            private var remaining = bytes
            override fun read(): Int = error("Archive copier should use bulk reads")
            override fun read(buffer: ByteArray, offset: Int, length: Int): Int {
                if (remaining == 0L) return -1
                val chunk = minOf(length.toLong(), remaining).toInt()
                remaining -= chunk
                return chunk
            }
        }
        val receipt = zeros().use { ArchiveTransferFiles.copy(it) }
        assertEquals(bytes, receipt.bytes)
        verifySavedArchive(zeros(), receipt)
        assertEquals(bytes, ArchiveFingerprint(receipt.sha256, bytes).bytes)
    }

    @Test fun providerReadbackRejectsEmptyAndLongerStreams() = runBlocking {
        val draft = "draft".byteInputStream().use { ArchiveTransferFiles.copy(it) }
        for (content in listOf("", "draft!", "draff")) {
            val error = assertFailsWith<CoreError> { verifySavedArchive(content.byteInputStream(), draft) }
            assertEquals("archive_integrity", error.code)
        }
    }

    @Test fun macInsufficientSpaceLeavesExistingFilesAndCreatesNoPlaceholder() = runBlocking {
        val root = Files.createTempDirectory("archive-space-test-")
        val draft = Files.createTempFile("archive-space-draft-", ".mux")
        try {
            val old = root.resolve("previous.mux").toFile().apply { writeText("prior archive") }
            val proof = ArchiveFingerprint("0".repeat(64), Long.MAX_VALUE)
            val failure = assertFailsWith<ArchiveDestinationSpace> {
                MacArchiveScheduleFolder(root).publish("new.mux", draft.toFile(), proof) { error("No readback") }
            }
            assertEquals(Long.MAX_VALUE, failure.required)
            assertTrue(failure.available < failure.required)
            assertEquals(listOf(old.name), root.toFile().list()!!.toList())
            assertEquals("prior archive", old.readText())
        } finally {
            draft.toFile().delete()
            root.toFile().deleteRecursively()
        }
    }
}
