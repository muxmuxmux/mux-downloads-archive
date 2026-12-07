package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class RemoteImagesScopeTest {
    @Test
    fun loadOnceCoversOnlyTheEmailsShownAtTheTapEvenWithoutASender() {
        val scope = RemoteImagesScope("conv:test-load-once")
        scope.setBlocked(1, true)
        scope.setBlocked(2, true, senderId = 7)
        assertEquals(setOf(1L, 2L), scope.blockedItems)
        assertEquals(null, scope.permanentSenderId)
        assertFalse(scope.loadsOnce(1))

        scope.loadOnceHere(scope.blockedItems.toList())
        scope.setBlocked(3, true)
        assertTrue(scope.loadsOnce(1))
        assertTrue(scope.loadsOnce(2))
        assertFalse(scope.loadsOnce(3))
        assertTrue(RemoteImagesScope("conv:test-load-once").loadsOnce(1))
        assertFalse(RemoteImagesScope("conv:other").loadsOnce(1))
    }

    @Test
    fun permanentApprovalRequiresOneVerifiedSenderForEveryBlockedEmail() {
        val scope = RemoteImagesScope("conv:test-senders")
        scope.setBlocked(1, true, senderId = 7)
        scope.setBlocked(2, true, senderId = 7)
        assertEquals(7L, scope.permanentSenderId)

        scope.setBlocked(3, true, senderId = 8)
        assertEquals(null, scope.permanentSenderId)
        scope.setBlocked(3, true)
        assertEquals(null, scope.permanentSenderId)
        scope.setBlocked(3, false)
        assertEquals(7L, scope.permanentSenderId)
    }

    @Test
    fun approvingClearsTheBlockedSetAndRefetches() {
        val s = RemoteImagesScope("person:test-2")
        s.setBlocked(5, true)
        s.setBlocked(6, false)
        assertEquals(setOf(5L), s.blockedItems)
        val before = s.version
        s.approved()
        assertTrue(s.blockedItems.isEmpty())
        assertEquals(before + 1, s.version)
    }
}
