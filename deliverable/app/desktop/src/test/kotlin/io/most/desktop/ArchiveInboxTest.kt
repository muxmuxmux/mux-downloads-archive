package io.most.desktop

import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.buildJsonObject
import java.nio.file.Files
import java.nio.file.Path
import java.nio.file.attribute.FileTime
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class ArchiveInboxTest {
    @Test
    fun existingImportFolderCarriesForwardUnlessExplicitlyChangedOrDisconnected() {
        assertEquals(Path.of("/test/previous"), archiveImportFolder(null, "/test/previous"))
        assertEquals(Path.of("/test/selected"), archiveImportFolder("/test/selected", "/test/previous"))
        assertNull(archiveImportFolder("", "/test/previous"))
        assertNull(archiveImportFolder(null, null))
    }

    @Test
    fun emptyAndPendingFilesDoNotHideTheNewestUsableBackup() = runBlocking {
        val files = listOf(file("empty.age", 0), file("unfinished.age.part", 100, pending = true),
            file("incomplete.age", 3), file("complete.age", 100), file("older.age", 100))
        val checked = mutableListOf<String>()
        val result = verifyNewestArchive(files) { candidate ->
            checked += candidate.path.fileName.toString()
            if (candidate.bytes < 10) ArchiveInboxCheck.Skip(ArchiveInboxSkip.Incomplete)
            else ArchiveInboxCheck.Ready(buildJsonObject {}, encrypted = true)
        }
        assertEquals(listOf("incomplete.age", "complete.age"), checked)
        assertEquals(listOf(ArchiveInboxSkip.Empty, ArchiveInboxSkip.Pending, ArchiveInboxSkip.Incomplete), result.skipped)
        assertEquals(Path.of("complete.age"), result.latest?.file?.path)
    }

    @Test
    fun checkingIsBoundedAndDoesNotTreatMissingCredentialsAsVerified() = runBlocking {
        var attempts = 0
        val result = verifyNewestArchive(List(12) { file("$it.age", 100) }) {
            attempts++
            ArchiveInboxCheck.Skip(ArchiveInboxSkip.NeedsCode)
        }
        assertNull(result.latest)
        assertEquals(3, attempts)
        assertEquals(9, result.skipped.count { it == ArchiveInboxSkip.Limit })
    }

    @Test
    fun discoveryOnlyReadsMetadataForScopedRegularArchiveFiles() {
        val folder = Files.createTempDirectory("mux-inbox-test")
        try {
            val complete = Files.writeString(folder.resolve("complete.age"), "test")
            val partial = Files.createFile(folder.resolve("partial.age.part"))
            Files.setLastModifiedTime(complete, FileTime.fromMillis(1_000))
            Files.setLastModifiedTime(partial, FileTime.fromMillis(2_000))
            Files.writeString(folder.resolve("mux-settings-v1-test.json"), "{}")
            Files.createSymbolicLink(folder.resolve("link.age"), complete)
            val files = archiveInboxFiles(folder)
            assertEquals(listOf(partial, complete), files.map { it.path })
            assertEquals(listOf(true, false), files.map { it.pending })
            assertEquals(listOf(0L, 4L), files.map { it.bytes })
        } finally {
            folder.toFile().deleteRecursively()
        }
    }

    @Test
    fun discoversAndPassesBothPlaintextSuffixesToVerification() = runBlocking {
        val folder = Files.createTempDirectory("mux-inbox-plaintext-test")
        try {
            for (suffix in listOf("most", "mux")) {
                val archive = Files.writeString(folder.resolve("backup.$suffix"), "fixture")
                val result = verifyNewestArchive(archiveInboxFiles(folder)) { candidate ->
                    assertEquals(archive, candidate.path)
                    ArchiveInboxCheck.Ready(buildJsonObject {}, encrypted = false)
                }
                assertEquals(archive, result.latest?.file?.path)
                Files.delete(archive)
            }
        } finally {
            folder.toFile().deleteRecursively()
        }
    }

    private fun file(name: String, bytes: Long, pending: Boolean = false) =
        ArchiveInboxFile(Path.of(name), bytes, FileTime.fromMillis(0), null, pending)
}
