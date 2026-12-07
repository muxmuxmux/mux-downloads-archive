package io.most.shared

import kotlinx.coroutines.test.runTest
import kotlin.test.*

class ArchiveKeyDialogStateTest {
    @Test fun copyAndRotationRequireExplicitActionsAndCloseClearsTheKey() = runTest {
        val dialog = ArchiveKeyDialogState()
        val copied = mutableListOf<String>()
        assertNull(dialog.key)
        dialog.reveal { "fake-old" }
        dialog.copy { copied += it; true }
        assertEquals(listOf("fake-old"), copied)
        dialog.requestRotation()
        dialog.cancelRotation()
        dialog.rotate { error("No rotation after cancel") }
        assertEquals("fake-old", dialog.key)
        dialog.requestRotation()
        dialog.rotate { "fake-new" }
        assertEquals("fake-new", dialog.key)
        dialog.copy { copied += it; true }
        assertEquals(listOf("fake-old", "fake-new"), copied)
        dialog.close()
        assertFalse(dialog.open)
        assertNull(dialog.key)
    }
}
