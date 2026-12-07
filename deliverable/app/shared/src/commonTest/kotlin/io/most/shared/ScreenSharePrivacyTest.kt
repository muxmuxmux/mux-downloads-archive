package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** Hide mux from screen sharing (safety.md "Screen sharing", views.md "Sections"). */
class ScreenSharePrivacyTest {
    private class FakePlatform(override val kind: ScreenShareKind, val stored: MutableMap<String, Boolean> = mutableMapOf()) :
        ScreenSharePlatform {
        val applied = mutableListOf<ScreenShareSettings>()
        override fun read(key: String, default: Boolean) = stored[key] ?: default
        override fun write(key: String, value: Boolean) { stored[key] = value }
        override fun apply(settings: ScreenShareSettings) { applied += settings }
    }

    @Test
    fun hidingIsOnAndScreenshotBlockingOffByDefault() {
        val platform = FakePlatform(ScreenShareKind.AndroidContentSensitivity)
        ScreenSharePrivacy.install(platform)
        assertEquals(ScreenShareSettings(hide = true, blockScreenshots = false), ScreenSharePrivacy.settings)
        assertEquals(listOf(ScreenShareSettings(true, false)), platform.applied)
    }

    @Test
    fun changesAreStoredAndAppliedAtOnce() {
        val stored = mutableMapOf<String, Boolean>()
        val platform = FakePlatform(ScreenShareKind.AndroidSecureFlag, stored)
        ScreenSharePrivacy.install(platform)
        ScreenSharePrivacy.setBlockScreenshots(true)
        ScreenSharePrivacy.setHide(false)
        assertEquals(mapOf(ScreenSharePrivacy.KEY_BLOCK_SCREENSHOTS to true, ScreenSharePrivacy.KEY_HIDE to false), stored)
        assertEquals(ScreenShareSettings(hide = false, blockScreenshots = true), platform.applied.last())

        // A new start reads the stored switches back.
        val again = FakePlatform(ScreenShareKind.AndroidSecureFlag, stored)
        ScreenSharePrivacy.install(again)
        assertEquals(ScreenShareSettings(hide = false, blockScreenshots = true), ScreenSharePrivacy.settings)
        assertEquals(listOf(ScreenShareSettings(false, true)), again.applied)
    }

    @Test
    fun android15AndLaterUseContentSensitivityNeverFlagSecure() {
        for (sdk in listOf(35, 36)) {
            for (block in listOf(false, true)) {
                assertEquals(
                    AndroidScreenProtection(contentSensitive = true, flagSecure = false, hideRecents = true),
                    androidScreenProtection(sdk, ScreenShareSettings(hide = true, blockScreenshots = block)),
                )
            }
        }
        assertEquals(ScreenShareKind.AndroidContentSensitivity, screenShareKind(35))
    }

    @Test
    fun belowAndroid15FlagSecureOnlyWithAlsoBlockScreenshots() {
        for (sdk in 29..34) {
            val plain = androidScreenProtection(sdk, ScreenShareSettings(hide = true, blockScreenshots = false))
            val blocking = androidScreenProtection(sdk, ScreenShareSettings(hide = true, blockScreenshots = true))
            assertFalse(plain.contentSensitive)
            assertFalse(plain.flagSecure)
            assertFalse(blocking.contentSensitive)
            assertTrue(blocking.flagSecure)
            assertEquals(ScreenShareKind.AndroidSecureFlag, screenShareKind(sdk))
        }
    }

    @Test
    fun recentsScreenshotIsDisabledFromAndroid13WhileHiding() {
        assertFalse(androidScreenProtection(32, ScreenShareSettings(hide = true)).hideRecents)
        assertTrue(androidScreenProtection(33, ScreenShareSettings(hide = true)).hideRecents)
        assertTrue(androidScreenProtection(34, ScreenShareSettings(hide = true)).hideRecents)
        assertTrue(androidScreenProtection(36, ScreenShareSettings(hide = true)).hideRecents)
    }

    @Test
    fun turningHidingOffClearsEveryMechanism() {
        val off = AndroidScreenProtection(contentSensitive = false, flagSecure = false, hideRecents = false)
        for (sdk in listOf(29, 33, 34, 35, 36)) {
            assertEquals(off, androidScreenProtection(sdk, ScreenShareSettings(hide = false, blockScreenshots = true)))
        }
        assertFalse(macWindowsHidden(ScreenShareSettings(hide = false)))
        assertTrue(macWindowsHidden(ScreenShareSettings()))
    }

    @Test
    fun alsoBlockScreenshotsShowsOnlyBelowAndroid15() {
        assertTrue(showsBlockScreenshots(ScreenShareKind.AndroidSecureFlag))
        assertFalse(showsBlockScreenshots(ScreenShareKind.AndroidContentSensitivity))
        assertFalse(showsBlockScreenshots(ScreenShareKind.Mac))
        assertTrue("On the Mac this also hides mux from your own screenshots" in screenShareHideNote(ScreenShareKind.Mac))
        assertTrue("screenshots still work" in screenShareHideNote(ScreenShareKind.AndroidContentSensitivity))
    }
}
