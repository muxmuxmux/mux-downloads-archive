package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

class PhotoLibraryAccessTest {
    @Test
    fun actionTargetsMediaWithoutFullAccess() {
        assertEquals("Allow photos and videos", mediaAccessAction(PhotoLibraryAccess()))
        assertEquals("Allow photos and videos", mediaAccessAction(PhotoLibraryAccess(MediaScope.Selected, MediaScope.Selected)))
        assertEquals("Allow video access", mediaAccessAction(PhotoLibraryAccess(MediaScope.Full, MediaScope.Unavailable)))
        assertEquals("Allow video access", mediaAccessAction(PhotoLibraryAccess(MediaScope.Full, MediaScope.Selected)))
        assertEquals("Allow photo access", mediaAccessAction(PhotoLibraryAccess(MediaScope.Selected, MediaScope.Full)))
        assertEquals("Manage photo and video access", mediaAccessAction(PhotoLibraryAccess(MediaScope.Full, MediaScope.Full)))
    }

    @Test
    fun selectedScopeIsDisplayedSeparatelyFromFullAccess() {
        assertEquals("No access", MediaScope.Unavailable.label())
        assertEquals("Selected items", MediaScope.Selected.label())
        assertEquals("Full access", MediaScope.Full.label())
    }
}
