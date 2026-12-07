package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

// The Setup wizard's steps and the Google Photos page's states (google-photos.md "Setup", "Settings").
class GooglePhotosWizardTest {
    private val day = 24L * 3600_000

    @Test
    fun wizardSteps() {
        assertEquals(WizardStep.Permissions, wizardNext(WizardStep.Intro))
        // After the permissions the Takeout browser opens: sign-in, the automatic setup and Done are its panel.
        assertNull(wizardNext(WizardStep.Permissions))
        assertEquals(4, WizardIntro.size)
        assertTrue(WizardIntro.any { it.contains("monthly export") })
        assertTrue(SetupDoneText.endsWith("The first export can take hours to days."))
    }

    @Test
    fun permissionsInOrderWithWhatSkippingLimits() {
        val none = wizardPermissions(location = false, notifications = false)
        assertEquals(listOf("Photo locations", "Notifications"), none.map { it.title })
        assertTrue(none.none { it.granted })
        assertTrue(none.all { it.skipped.startsWith("Without it") })
        assertEquals(listOf(false, true), wizardPermissions(location = false, notifications = true).map { it.granted })
    }

    @Test
    fun pageBeforeAndAfterSetup() {
        assertFalse(gphotosSetUp(GPhotosStatus()))
        val endsTs = 1_800_000_000_000L
        val signedIn = GPhotosStatus(session = GPhotosSession(account = "alice@example.com", endsTs = endsTs))
        assertTrue(gphotosSetUp(signedIn))
        assertTrue(gphotosSetUp(GPhotosStatus(stats = GPhotosStats(photos = 3))))
        // The next export: a month after Setup, then a month after the newest export email.
        assertEquals(endsTs - 365 * day + 30 * day, nextExportExpected(signedIn))
        val withEmail = signedIn.copy(exports = listOf(GPhotosExport(id = "fake-archive", ts = endsTs - 100 * day)))
        assertEquals(endsTs - 70 * day, nextExportExpected(withEmail))
        // Signed out: nothing arrives by itself.
        assertNull(nextExportExpected(withEmail.copy(session = null)))
    }

    @Test
    fun accountState() {
        val export = GPhotosExport(id = "fake-archive", links = listOf("https://takeout.google.com/manage/archive/fake-archive"))
        val s = GPhotosStatus(exports = listOf(export), auto = mapOf("fake-archive" to "sign_in"),
            session = GPhotosSession(account = "alice@example.com", endsTs = 1_800_000_000_000L))
        assertEquals("fake-archive", signInExport(s)?.id)
        assertNull(signInExport(s.copy(auto = mapOf("fake-archive" to "started"))))
        assertNull(signInExport(s.copy(auto = mapOf("fake-archive" to "browser"))))
        assertNull(signInExport(s.copy(exports = listOf(export.copy(expired = true)))))
        assertTrue(sessionLine(s.session!!).startsWith("Sign-in saved until "))
        val bar = exportBar(export, emptyList(), GPhotosStats(), "sign_in")
        assertTrue(bar.signIn)
        assertEquals("Needs attention", bar.chip)
    }
}
