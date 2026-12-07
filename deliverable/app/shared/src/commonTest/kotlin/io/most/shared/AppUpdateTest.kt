package io.most.shared

import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** apps.md "Direct Android updates" and android-release.md "Update feed", with fictional digests. */
class AppUpdateTest {
    private val certA = "a".repeat(64)
    private val certB = "b".repeat(64)
    private val certOld = "0".repeat(64)
    private val apkSha = "1234abcd".repeat(8)
    private val otherSha = "9".repeat(64)

    /** The shape of the public release-manifest.json, with made-up values and an extra unknown field. */
    private val fixture = """
        {
          "androidPackage": "io.most.app",
          "androidSigningCertSha256": "$certA",
          "androidVariant": "release",
          "androidVersionCode": 2030010100,
          "assets": {
            "mux-android-arm64.apk": "$apkSha",
            "mux-source.zip": "${"c".repeat(64)}"
          },
          "futureField": {"anything": [1, 2]},
          "version": "9.8.7"
        }
    """.trimIndent()

    private val installed = InstalledApp("io.most.app", 2030010000, certA)
    private fun manifest() = assertNotNull(AppUpdatePolicy.parse(fixture))
    private fun offer() = (AppUpdatePolicy.evaluate(manifest(), installed) as FeedVerdict.Available).offer
    private fun apk(
        pkg: String = "io.most.app", code: Long = 2030010100, debuggable: Boolean = false,
        signers: List<String> = listOf(certA), lineage: List<String> = listOf(certA),
    ) = ApkArchive(pkg, code, debuggable, signers, lineage)

    @Test fun parsesTheFixture() {
        val m = manifest()
        assertEquals("9.8.7", m.version)
        assertEquals(2030010100, m.androidVersionCode)
        assertEquals("io.most.app", m.androidPackage)
        assertEquals("release", m.androidVariant)
        assertEquals(certA, m.androidSigningCertSha256)
        assertEquals(apkSha, m.assets[AppUpdatePolicy.APK_ASSET])
        assertNull(AppUpdatePolicy.parse("""{"version": "1.0.0"}"""))
        assertNull(AppUpdatePolicy.parse("not json"))
    }

    @Test fun offerPointsAtTheManifestsTag() {
        val o = offer()
        assertEquals("https://github.com/muxmuxmux/mux/releases/download/v9.8.7/mux-android-arm64.apk", o.apkUrl)
        assertEquals("https://api.github.com/repos/muxmuxmux/mux/releases/tags/v9.8.7", o.notesUrl)
        assertEquals(apkSha, o.apkSha256)
        assertEquals("Fixed a thing", AppUpdatePolicy.parseNotes("""{"tag_name": "v9.8.7", "body": " Fixed a thing\n"}"""))
        assertNull(AppUpdatePolicy.parseNotes("""{"body": ""}"""))
    }

    @Test fun olderOrEqualVersionCodeIsNoUpdate() {
        val m = manifest()
        assertEquals(FeedVerdict.UpToDate, AppUpdatePolicy.evaluate(m, installed.copy(versionCode = m.androidVersionCode)))
        assertEquals(FeedVerdict.UpToDate, AppUpdatePolicy.evaluate(m, installed.copy(versionCode = m.androidVersionCode + 5)))
        assertTrue(AppUpdatePolicy.evaluate(m, installed.copy(versionCode = m.androidVersionCode - 1)) is FeedVerdict.Available)
    }

    @Test fun manifestForAnotherPackageVariantOrCertIsRejected() {
        val m = manifest()
        assertTrue(AppUpdatePolicy.evaluate(m.copy(androidPackage = "app.getmux"), installed) is FeedVerdict.Rejected)
        assertTrue(AppUpdatePolicy.evaluate(m.copy(androidVariant = "debug"), installed) is FeedVerdict.Rejected)
        assertTrue(AppUpdatePolicy.evaluate(m.copy(androidSigningCertSha256 = certB), installed) is FeedVerdict.Rejected)
        assertTrue(AppUpdatePolicy.evaluate(m, installed.copy(signingCertSha256 = null)) is FeedVerdict.Rejected)
        assertTrue(AppUpdatePolicy.evaluate(m.copy(assets = emptyMap()), installed) is FeedVerdict.Rejected)
        // An upper-case or colon-separated certificate is the same certificate.
        val colons = certA.uppercase().chunked(2).joinToString(":")
        assertTrue(AppUpdatePolicy.evaluate(m.copy(androidSigningCertSha256 = colons), installed) is FeedVerdict.Available)
    }

    @Test fun verifiedApkPasses() {
        assertNull(AppUpdatePolicy.verifyApk(manifest(), offer(), installed, apkSha, apk()))
    }

    @Test fun digestMismatchIsRejected() {
        assertNotNull(AppUpdatePolicy.verifyApk(manifest(), offer(), installed, otherSha, apk()))
    }

    @Test fun certMismatchIsRejected() {
        val m = manifest(); val o = offer()
        assertNotNull(AppUpdatePolicy.verifyApk(m, o, installed, apkSha, apk(signers = listOf(certB), lineage = listOf(certB))))
        assertNotNull(AppUpdatePolicy.verifyApk(m, o, installed, apkSha, apk(signers = listOf(certA, certB), lineage = emptyList())))
        assertNotNull(AppUpdatePolicy.verifyApk(m, o, installed, apkSha, null))
    }

    @Test fun rotatedKeyWithTheInstalledCertInItsLineagePasses() {
        // The release rotated from the installed key: the manifest names the new key, and the APK's
        // lineage proves the installed one.
        val m = manifest().copy(androidSigningCertSha256 = certB)
        val rotated = InstalledApp("io.most.app", 2030010000, certB)
        val o = (AppUpdatePolicy.evaluate(m, rotated) as FeedVerdict.Available).offer
        assertNull(AppUpdatePolicy.verifyApk(m, o, rotated, apkSha, apk(signers = listOf(certB), lineage = listOf(certOld, certB))))
        // An install still on the old key whose APK lineage lacks it is refused.
        val stale = InstalledApp("io.most.app", 2030010000, certOld)
        assertNotNull(AppUpdatePolicy.verifyApk(m, o, stale, apkSha, apk(signers = listOf(certB), lineage = listOf(certB))))
    }

    @Test fun packageVersionAndDebuggableApksAreRejected() {
        val m = manifest(); val o = offer()
        assertNotNull(AppUpdatePolicy.verifyApk(m, o, installed, apkSha, apk(pkg = "com.example.other")))
        assertNotNull(AppUpdatePolicy.verifyApk(m, o, installed, apkSha, apk(code = 2030010099)))
        assertNotNull(AppUpdatePolicy.verifyApk(m, o, installed, apkSha, apk(debuggable = true)))
    }

    @Test fun debuggableOrNonDirectIsDisabled() {
        assertTrue(AppUpdatePolicy.enabled(direct = true, debuggable = false))
        assertFalse(AppUpdatePolicy.enabled(direct = true, debuggable = true))
        assertFalse(AppUpdatePolicy.enabled(direct = false, debuggable = false))
        assertFalse(AppUpdatePolicy.enabled(direct = false, debuggable = true))
    }

    @Test fun sixHourThrottle() {
        val h = 60 * 60_000L
        val t0 = 1_000_000_000L
        assertTrue(AppUpdatePolicy.autoCheckDue(t0, null, autoCheck = true))
        assertFalse(AppUpdatePolicy.autoCheckDue(t0 + 5 * h, t0, autoCheck = true))
        assertFalse(AppUpdatePolicy.autoCheckDue(t0 + 6 * h - 1, t0, autoCheck = true))
        assertTrue(AppUpdatePolicy.autoCheckDue(t0 + 6 * h, t0, autoCheck = true))
        assertTrue(AppUpdatePolicy.autoCheckDue(t0 - h, t0, autoCheck = true), "a clock set back checks again")
        assertFalse(AppUpdatePolicy.autoCheckDue(t0 + 7 * h, t0, autoCheck = false))
    }

    @Test fun meteredNetworkDoesNotAutoDownload() {
        assertFalse(AppUpdatePolicy.autoDownload(metered = true))
        assertTrue(AppUpdatePolicy.autoDownload(metered = false))
    }

    // The updater end to end over fakes.

    private class Fakes(
        override var direct: Boolean = true,
        override var debuggable: Boolean = false,
        var installedApp: InstalledApp,
        var feed: String,
        var metered: Boolean = false,
        var downloaded: Pair<String, ApkArchive>?,
        override var sdkInt: Int = 34,
    ) : AppUpdateHost, AppUpdateNetwork, AppUpdateFiles, AppUpdatePrefs {
        var clock = 1_000_000_000L
        var file: Pair<String, ApkArchive>? = null
        val fetched = mutableListOf<String>()
        var downloads = 0
        var installs = 0
        val sessions = mutableListOf<InstallSession>()
        /** What the fake installer reports after a commit, as Android's callback would. */
        var installerReports = InstallerStatus.Success
        /** The report waiting to be delivered, with whether its install was automatic. */
        var pendingReport: Pair<InstallerStatus, Boolean>? = null
        val notified = mutableListOf<Pair<String, String>>()
        override fun installed() = installedApp
        override fun now() = clock
        override suspend fun install(automatic: Boolean): Boolean {
            installs++
            sessions += AppUpdatePolicy.installSession(sdkInt, automatic)
            pendingReport = installerReports to automatic
            return true
        }
        override fun notifyUpdated(version: String, pageUrl: String) { notified += version to pageUrl }
        var mayInstall = true
        override fun mayInstallPackages() = mayInstall

        /** Delivers the installer's report the way AppUpdateInstallReceiver does; the action taken. */
        fun deliver(u: AppUpdater): InstallerAction? {
            val (status, automatic) = pendingReport ?: return null
            pendingReport = null
            val action = AppUpdatePolicy.installerReply(status, automatic)
            when (action) {
                InstallerAction.WaitForTap -> u.onConfirmationRequired()
                InstallerAction.Installed -> u.onInstallResult(true, null)
                InstallerAction.Failed -> u.onInstallResult(false, null)
                InstallerAction.ShowConfirmation -> {}
            }
            return action
        }
        override suspend fun fetchText(url: String): String {
            fetched += url
            return if (url == AppUpdatePolicy.FEED_URL) feed else """{"body": "Notes for Alice"}"""
        }
        override suspend fun download(url: String) { downloads++; file = downloaded }
        override fun metered() = metered
        override fun exists() = file != null
        override fun sha256() = file!!.first
        override fun inspect() = file!!.second
        override fun delete() { file = null }
        override var autoCheck = true
        override var lastCheckMs: Long? = null
        override var lastManifest: String? = null
        override var dismissedCode: Long? = null
        override var autoInstall = true
        override var autoInstalling: String? = null
        override var confirmCode: Long? = null
    }

    private fun fakes() = Fakes(installedApp = installed, feed = fixture, downloaded = apkSha to apk())
    private fun updater(f: Fakes) = AppUpdater(f, f, f, f)

    @Test fun unmeteredCheckDownloadsVerifiesAndWaitsForTheTap() = runTest {
        val f = fakes()
        val u = updater(f)
        u.periodic()
        assertEquals(AppUpdateState.Status.Ready, u.state.value.status)
        assertEquals("Notes for Alice", u.state.value.notes)
        assertTrue(u.state.value.showCard)
        assertEquals(0, f.installs, "a check alone never installs")
        u.install()
        assertEquals(1, f.installs)
        assertEquals(InstallSession.UserAction.Default, f.sessions.single().userAction, "a tapped install lets Android ask")
        u.onInstallResult(success = false, message = "cancelled")
        assertFalse(f.exists(), "the file is deleted after a failed install")
    }

    @Test fun meteredCheckAsksBeforeDownloading() = runTest {
        val f = fakes().apply { metered = true }
        val u = updater(f)
        u.periodic()
        assertEquals(AppUpdateState.Status.Available, u.state.value.status)
        assertTrue(u.state.value.metered)
        assertEquals(0, f.downloads)
        u.download()
        assertEquals(1, f.downloads)
        assertEquals(AppUpdateState.Status.Ready, u.state.value.status)
    }

    @Test fun badDownloadIsDeletedAndNeverInstallable() = runTest {
        val f = fakes().apply { downloaded = otherSha to apk() }
        val u = updater(f)
        u.check()
        assertEquals(AppUpdateState.Status.Failed, u.state.value.status)
        assertFalse(f.exists())
        u.install()
        assertEquals(0, f.installs)

        val g = fakes().apply { downloaded = apkSha to apk(signers = listOf(certB), lineage = listOf(certB)) }
        val v = updater(g)
        v.check()
        assertEquals(AppUpdateState.Status.Failed, v.state.value.status)
        assertFalse(g.exists())
    }

    @Test fun throttledPeriodicSkipsAndManualCheckAlwaysRuns() = runTest {
        val f = fakes().apply { installedApp = installed.copy(versionCode = 2030010100) }
        val u = updater(f)
        u.periodic()
        assertEquals(AppUpdateState.Status.UpToDate, u.state.value.status)
        assertEquals(1, f.fetched.size)
        f.clock += 60 * 60_000L
        u.periodic()
        assertEquals(1, f.fetched.size)
        u.check()
        assertEquals(2, f.fetched.size)
        f.autoCheck = false
        f.clock += 7 * 60 * 60_000L
        u.periodic()
        assertEquals(2, f.fetched.size)
    }

    @Test fun disabledUpdaterNeverTouchesTheNetwork() = runTest {
        for (f in listOf(fakes().apply { debuggable = true }, fakes().apply { direct = false })) {
            val u = updater(f)
            u.restore(); u.periodic(); u.check(); u.download(); u.install(); u.autoInstall { idle() }
            assertTrue(f.fetched.isEmpty())
            assertEquals(0, f.downloads)
            assertEquals(0, f.installs)
            assertFalse(u.state.value.enabled)
            assertFalse(u.state.value.showCard)
        }
    }

    @Test fun restartRestoresAKnownUpdateAndDropsAStaleFile() = runTest {
        val f = fakes()
        updater(f).check()
        assertTrue(f.exists())
        val again = updater(f)
        again.restore()
        assertEquals(AppUpdateState.Status.Ready, again.state.value.status)
        // The update was installed: the next start finds the code current and deletes the file.
        f.installedApp = installed.copy(versionCode = 2030010100)
        updater(f).restore()
        assertFalse(f.exists())
    }

    @Test fun notNowHidesTheCardForThatVersion() = runTest {
        val f = fakes().apply { metered = true }
        val u = updater(f)
        u.check()
        assertTrue(u.state.value.showCard)
        u.dismiss()
        assertFalse(u.state.value.showCard)
        updater(f).also { it.check() }.let { assertFalse(it.state.value.showCard) }
    }

    // Automatic installs (apps.md "Direct Android updates").

    private val t = 2_000_000_000L
    /** A phone with the screen off and nothing running: safe to restart mux. */
    private fun idle(sdk: Int = 34) = InstallConditions(sdkInt = sdk, nowMs = t)

    @Test fun deferGateWaitsForEverythingARestartWouldInterrupt() {
        assertNull(AppUpdatePolicy.deferReason(idle()))
        assertNull(AppUpdatePolicy.deferReason(idle(sdk = 31)))
        assertNotNull(AppUpdatePolicy.deferReason(idle(sdk = 30)), "Android 11 always asks")
        val busy = listOf(
            idle().copy(callActive = true),
            idle().copy(sendsInFlight = 1),
            idle().copy(sendsInFlight = null),
            idle().copy(recording = true),
            idle().copy(jobs = listOf("Google Photos import")),
            idle().copy(jobs = listOf("backup", "account export")),
        )
        for (c in busy) assertNotNull(AppUpdatePolicy.deferReason(c), "must wait: $c")
        assertEquals("A message is still sending", AppUpdatePolicy.deferReason(idle().copy(sendsInFlight = 2)))
        assertEquals("Backup, account export in progress", AppUpdatePolicy.deferReason(idle().copy(jobs = listOf("backup", "account export"))))
    }

    @Test fun deferGatePrefersScreenOffOrIdle() {
        val inUse = idle().copy(screenOn = true, foreground = true, lastInputMs = t - 30_000)
        assertEquals("mux is in use", AppUpdatePolicy.deferReason(inUse))
        assertEquals("mux is in use", AppUpdatePolicy.deferReason(inUse.copy(lastInputMs = null)))
        assertNotNull(AppUpdatePolicy.deferReason(inUse.copy(lastInputMs = t - AppUpdatePolicy.IDLE_MS + 1)))
        assertNull(AppUpdatePolicy.deferReason(inUse.copy(lastInputMs = t - AppUpdatePolicy.IDLE_MS)), "on screen but idle")
        assertNull(AppUpdatePolicy.deferReason(inUse.copy(screenOn = false)), "screen off")
        assertNull(AppUpdatePolicy.deferReason(inUse.copy(foreground = false)), "another app is in front")
        // The screen being off never overrides a call, a send or running work.
        assertNotNull(AppUpdatePolicy.deferReason(inUse.copy(screenOn = false, callActive = true)))
        assertNotNull(AppUpdatePolicy.deferReason(inUse.copy(screenOn = false, sendsInFlight = 1)))
    }

    @Test fun sessionParamsAskAndroidToSkipTheConfirmationOnlyWhenAutomatic() {
        val auto = AppUpdatePolicy.installSession(sdkInt = 34, automatic = true)
        assertEquals(InstallSession.UserAction.NotRequired, auto.userAction)
        assertFalse(auto.requestUpdateOwnership, "ownership applies only to first installs; mux only updates itself")
        assertEquals(InstallSession.UserAction.NotRequired, AppUpdatePolicy.installSession(31, automatic = true).userAction)
        assertEquals(InstallSession.UserAction.Default, AppUpdatePolicy.installSession(30, automatic = true).userAction)
        assertEquals(InstallSession.UserAction.Default, AppUpdatePolicy.installSession(36, automatic = false).userAction)
        assertFalse(AppUpdatePolicy.installSession(36, automatic = false).requestUpdateOwnership)
    }

    @Test fun installerReplyNeverPopsAScreenForAnAutomaticInstall() {
        assertEquals(InstallerAction.WaitForTap, AppUpdatePolicy.installerReply(InstallerStatus.PendingUserAction, automatic = true))
        assertEquals(InstallerAction.ShowConfirmation, AppUpdatePolicy.installerReply(InstallerStatus.PendingUserAction, automatic = false))
        assertEquals(InstallerAction.Installed, AppUpdatePolicy.installerReply(InstallerStatus.Success, automatic = true))
        assertEquals(InstallerAction.Failed, AppUpdatePolicy.installerReply(InstallerStatus.Failure, automatic = true))
    }

    @Test fun readyUpdateInstallsSilentlyOnlyWhenIdle() = runTest {
        val f = fakes()
        val u = updater(f)
        u.periodic()
        assertEquals(AppUpdateState.Status.Ready, u.state.value.status)
        u.autoInstall { idle().copy(sendsInFlight = 1) }
        assertEquals(0, f.installs, "a send in flight holds the install")
        assertEquals("A message is still sending", u.state.value.waiting)
        assertEquals("Installs by itself when mux is idle. Waiting: a message is still sending.", autoInstallNote(u.state.value))
        u.autoInstall { error("Core is not answering") }
        assertEquals(0, f.installs, "an unreadable state waits")
        u.autoInstall { idle() }
        assertEquals(1, f.installs)
        assertEquals(InstallSession.UserAction.NotRequired, f.sessions.single().userAction)
        assertEquals(AppUpdateState.Status.Installing, u.state.value.status)
        assertNull(u.state.value.waiting)
        assertEquals("2030010100|9.8.7|${f.clock}", f.autoInstalling)
        // Android replaces the app and starts it again on the new version: one quiet notification.
        f.installedApp = installed.copy(versionCode = 2030010100)
        updater(f).restore()
        assertEquals(listOf("9.8.7" to "https://github.com/muxmuxmux/mux/releases/tag/v9.8.7"), f.notified)
        assertNull(f.autoInstalling)
        updater(f).restore()
        assertEquals(1, f.notified.size, "announced once")
    }

    @Test fun pendingUserActionFallsBackToTheCardAndTap() = runTest {
        val f = fakes().apply { installerReports = InstallerStatus.PendingUserAction }
        val u = updater(f)
        u.periodic()
        u.autoInstall { idle() }
        assertEquals(1, f.installs)
        assertEquals(InstallerAction.WaitForTap, f.deliver(u))
        assertEquals(AppUpdateState.Status.Ready, u.state.value.status)
        assertTrue(u.state.value.confirm)
        assertTrue(u.state.value.showCard)
        assertTrue(f.exists(), "the verified file stays for the tap")
        assertNull(f.autoInstalling)
        assertEquals("Android asked to confirm this update. Tap Install.", autoInstallNote(u.state.value))
        // Later ticks do not try this version again; the tap installs it with Android's confirmation.
        u.autoInstall { idle() }
        assertEquals(1, f.installs)
        u.install()
        assertEquals(2, f.installs)
        assertEquals(InstallSession.UserAction.Default, f.sessions.last().userAction)
        assertEquals(InstallerAction.ShowConfirmation, f.deliver(u))
        // The choice survives a restart.
        val again = updater(f).also { it.restore() }
        assertTrue(again.state.value.confirm)
        again.autoInstall { idle() }
        assertEquals(2, f.installs)
    }

    @Test fun switchOffOldAndroidOrDismissedKeepTheTap() = runTest {
        for ((name, f) in listOf(
            "switch off" to fakes().apply { autoInstall = false },
            "Android 11" to fakes().apply { sdkInt = 30 },
        )) {
            val u = updater(f)
            u.periodic()
            u.autoInstall { idle(f.sdkInt) }
            assertEquals(0, f.installs, name)
            assertEquals(AppUpdateState.Status.Ready, u.state.value.status, name)
            assertNull(autoInstallNote(u.state.value), name)
        }
        assertFalse(updater(fakes().apply { sdkInt = 30 }).state.value.silentSupported, "no switch below Android 12")
        val f = fakes()
        val u = updater(f)
        u.periodic()
        u.dismiss()
        u.autoInstall { idle() }
        assertEquals(0, f.installs, "Not now holds that version")
        u.setAutoInstall(false)
        assertFalse(f.autoInstall)
        assertFalse(u.state.value.autoInstall)
    }

    @Test fun failedAutomaticInstallClearsItsMarker() = runTest {
        val f = fakes().apply { installerReports = InstallerStatus.Failure }
        val u = updater(f)
        u.periodic()
        u.autoInstall { idle() }
        assertEquals(InstallerAction.Failed, f.deliver(u))
        assertNull(f.autoInstalling)
        assertEquals(AppUpdateState.Status.Failed, u.state.value.status)
        updater(f).restore()
        assertTrue(f.notified.isEmpty())
    }

    @Test fun firstTickAfterARestartInstallsWithoutWaitingForRestore() = runTest {
        val f = fakes()
        updater(f).check()
        assertTrue(f.exists())
        val fresh = updater(f)
        fresh.autoInstall { idle() }
        assertEquals(1, f.installs, "the known, verified update installs on the first tick")
        fresh.restore()
        assertEquals(AppUpdateState.Status.Installing, fresh.state.value.status, "a late restore() changes nothing")
    }

    @Test fun permissionErrorReplacesTheConfirmLine() {
        val ready = AppUpdateState(enabled = true, status = AppUpdateState.Status.Ready, confirm = true, silentSupported = true)
        assertEquals("Android asked to confirm this update. Tap Install.", autoInstallNote(ready))
        assertNull(autoInstallNote(ready.copy(error = "Allow mux to install apps, then tap Install again")))
    }

    @Test fun firstUpdateWithoutInstallPermissionShowsOneInstruction() = runTest {
        val f = fakes().apply { mayInstall = false }
        val u = updater(f)
        u.periodic()
        assertEquals(AppUpdateState.Status.Ready, u.state.value.status)
        assertEquals(FIRST_UPDATE_NOTE, autoInstallNote(u.state.value))
        u.autoInstall { idle() }
        assertEquals(0, f.installs, "no automatic attempt can succeed without the permission")
        assertEquals(FIRST_UPDATE_NOTE, autoInstallNote(u.state.value))
        // The tap sends the user to Android's setting; the card then says only what to do next.
        u.needsInstallPermission()
        assertEquals("Allow mux to install apps, then tap Install again", u.state.value.error)
        assertNull(autoInstallNote(u.state.value))
        // Allowed and confirmed once; mux is now the installer and later updates go by themselves.
        f.mayInstall = true
        u.install()
        assertEquals(1, f.installs)
        assertEquals(InstallSession.UserAction.Default, f.sessions.single().userAction)
    }

    @Test fun confirmLineOnlyWhenThePermissionIsThere() {
        val ready = AppUpdateState(enabled = true, status = AppUpdateState.Status.Ready, confirm = true, silentSupported = true)
        assertEquals("Android asked to confirm this update. Tap Install.", autoInstallNote(ready))
        assertEquals(FIRST_UPDATE_NOTE, autoInstallNote(ready.copy(installAllowed = false)))
        assertNull(autoInstallNote(ready.copy(installAllowed = false, autoInstall = false, confirm = false)), "switch off: the plain card")
    }
}
