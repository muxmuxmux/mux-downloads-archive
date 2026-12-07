package io.most.app

import java.io.ByteArrayOutputStream
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.assertThrows
import org.junit.Test

class DataArchiveTest {
    @Test
    fun selectionIntersectsNetworkAndCategoryExceptForLocalRecords() {
        val selection = DataArchive.Selection(setOf("history", "contacts"), setOf("telegram"))
        assertTrue(selection.includes(DataArchive.Coverage("history", "telegram", 2)))
        assertTrue(selection.includes(DataArchive.Coverage("contacts", "local", 1)))
        assertFalse(selection.includes(DataArchive.Coverage("history", "signal", 1)))
        assertFalse(selection.includes(DataArchive.Coverage("photos", "local", 1)))
        val localOnly = selection.copy(networks = emptySet())
        assertTrue(localOnly.includes(DataArchive.Coverage("history", "local", 1)))
        assertFalse(localOnly.includes(DataArchive.Coverage("history", "telegram", 1)))
    }

    @Test
    fun distinguishesArchiveEnvelopesButRejectsUnrecognizedFiles() {
        assertEquals(DataArchive.Protection.Plain,
            DataArchive.protection("MOST-PORTABLE-PLAIN/1\nfixture".byteInputStream()))
        assertEquals(DataArchive.Protection.Encrypted,
            DataArchive.protection("age-encryption.org/v1\nfixture".byteInputStream()))
        assertNull(DataArchive.protection("unrecognized fixture".byteInputStream()))
        assertNull(DataArchive.protection("age-encryption.org".byteInputStream()))
    }

    @Test
    fun snapshotsTheExactEnvelopeAndRejectsUnrecognizedInputBeforeWriting() {
        val source = "age-encryption.org/v1\nsynthetic archive bytes".encodeToByteArray()
        val snapshot = ByteArrayOutputStream()
        assertEquals(DataArchive.Protection.Encrypted, DataArchive.stageInput(source.inputStream(), snapshot))
        assertArrayEquals(source, snapshot.toByteArray())

        snapshot.reset()
        assertThrows(IllegalStateException::class.java) {
            DataArchive.stageInput("not an archive".byteInputStream(), snapshot)
        }
        assertEquals(0, snapshot.size())
    }

    @Test
    fun stagesPlaintextRestoreFromEitherFilenameSuffix() {
        val expected = "MOST-PORTABLE-PLAIN/1\nsynthetic archive bytes".encodeToByteArray()
        val folder = java.nio.file.Files.createTempDirectory("mux-restore-test").toFile()
        try {
            for (suffix in listOf("most", "mux")) {
                val file = folder.resolve("backup.$suffix").apply { writeBytes(expected) }
                val snapshot = ByteArrayOutputStream()
                val protection = file.inputStream().use { DataArchive.stageInput(it, snapshot) }
                assertEquals(DataArchive.Protection.Plain, protection)
                assertArrayEquals(expected, snapshot.toByteArray())
            }
        } finally {
            folder.deleteRecursively()
        }
    }

    @Test
    fun reopenedBytesMustMatchTheVerifiedDraftExactly() {
        val expected = DataArchive.Fingerprint(3, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad")
        assertTrue(DataArchive.matches("abc".byteInputStream(), expected))
        assertFalse(DataArchive.matches("abd".byteInputStream(), expected))
        assertFalse(DataArchive.matches("ab".byteInputStream(), expected))
        assertFalse(DataArchive.matches("abcd".byteInputStream(), expected))
    }
}
