package io.most.shared

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive

/**
 * The public release's `release-manifest.json` (android-release.md "Update feed"). Unknown fields are
 * ignored; a missing stable field fails parsing.
 */
@Serializable
data class ReleaseManifest(
    val version: String,
    val androidVersionCode: Long,
    val androidPackage: String,
    val androidVariant: String,
    val androidSigningCertSha256: String,
    val assets: Map<String, String> = emptyMap(),
)

/** The installed app as the updater sees it; [signingCertSha256] is null with several signers. */
data class InstalledApp(val packageName: String, val versionCode: Long, val signingCertSha256: String?)

/**
 * A downloaded APK as `PackageManager.getPackageArchiveInfo` reads it: [signers] are its current
 * signing certificates' SHA-256s, [lineage] its signing certificate history (oldest first, current
 * last; empty with several signers).
 */
data class ApkArchive(
    val packageName: String,
    val versionCode: Long,
    val debuggable: Boolean,
    val signers: List<String>,
    val lineage: List<String>,
)

/** An update the feed offers to this installation. */
data class UpdateOffer(val version: String, val versionCode: Long, val apkSha256: String, val apkUrl: String, val notesUrl: String, val pageUrl: String)

/** `PackageInstaller.STATUS_PENDING_USER_ACTION`, `STATUS_SUCCESS`, or any failure. */
enum class InstallerStatus { PendingUserAction, Success, Failure }

/** What the updater does with an installer report ([AppUpdatePolicy.installerReply]). */
enum class InstallerAction { ShowConfirmation, WaitForTap, Installed, Failed }

/** The installer session's options (apps.md "Direct Android updates"). */
data class InstallSession(val userAction: UserAction, val requestUpdateOwnership: Boolean) {
    /** Default leaves Android's confirmation on; NotRequired is `USER_ACTION_NOT_REQUIRED`. */
    enum class UserAction { Default, NotRequired }
}

/**
 * What the phone and mux are doing when an automatic install is considered. [sendsInFlight] is null
 * when Core could not say; [jobs] names running imports, exports and backups by kind.
 */
data class InstallConditions(
    val sdkInt: Int,
    val nowMs: Long,
    val callActive: Boolean = false,
    val sendsInFlight: Int? = 0,
    val recording: Boolean = false,
    val jobs: List<String> = emptyList(),
    val foreground: Boolean = false,
    val lastInputMs: Long? = null,
    val screenOn: Boolean = false,
)

/** What the manifest means for this installation. */
sealed interface FeedVerdict {
    data object UpToDate : FeedVerdict
    data class Rejected(val reason: String) : FeedVerdict
    data class Available(val offer: UpdateOffer) : FeedVerdict
}

/** The checks of apps.md "Direct Android updates", free of Android so they are tested directly. */
object AppUpdatePolicy {
    const val REPO = "muxmuxmux/mux"
    const val FEED_URL = "https://github.com/$REPO/releases/latest/download/release-manifest.json"
    const val APK_ASSET = "mux-android-arm64.apk"
    const val CHECK_INTERVAL_MS = 6 * 60 * 60_000L

    private val json = Json { ignoreUnknownKeys = true; isLenient = false }
    private val hex64 = Regex("[0-9a-f]{64}")
    private val semver = Regex("[0-9]+\\.[0-9]+\\.[0-9]+")

    /** The manifest, or null when the text is not one. */
    fun parse(text: String): ReleaseManifest? = runCatching { json.decodeFromString<ReleaseManifest>(text) }.getOrNull()

    /** The GitHub release's body (its notes) from the releases API, or null. */
    fun parseNotes(text: String): String? = runCatching {
        json.parseToJsonElement(text).jsonObject["body"]?.jsonPrimitive?.content
    }.getOrNull()?.trim()?.takeIf { it.isNotEmpty() }

    /** Only the direct edition's non-debuggable builds update themselves. */
    fun enabled(direct: Boolean, debuggable: Boolean): Boolean = direct && !debuggable

    /** An automatic check runs when switched on and at most every [CHECK_INTERVAL_MS]. */
    fun autoCheckDue(nowMs: Long, lastCheckMs: Long?, autoCheck: Boolean): Boolean =
        autoCheck && (lastCheckMs == null || nowMs < lastCheckMs || nowMs - lastCheckMs >= CHECK_INTERVAL_MS)

    /** A found update downloads by itself only off metered networks; on mobile data the user decides. */
    fun autoDownload(metered: Boolean): Boolean = !metered

    /** Android 12 (API 31) is the first release that lets an installer skip the user's confirmation. */
    const val SILENT_MIN_SDK = 31

    /** How long mux must go without input while it is on screen before it restarts itself. */
    const val IDLE_MS = 5 * 60_000L

    fun silentSupported(sdkInt: Int): Boolean = sdkInt >= SILENT_MIN_SDK

    /**
     * The installer session for an install: an automatic one on Android 12+ asks Android to skip the
     * confirmation; a tapped one keeps Android's default, which asks. Update ownership is never
     * requested: Android applies it only to a first install, and mux only ever updates itself.
     */
    fun installSession(sdkInt: Int, automatic: Boolean): InstallSession = InstallSession(
        userAction = if (automatic && silentSupported(sdkInt)) InstallSession.UserAction.NotRequired else InstallSession.UserAction.Default,
        requestUpdateOwnership = false,
    )

    /**
     * What to do with the installer's report (`PackageInstaller.EXTRA_STATUS`). Android asking for the
     * user during an automatic install never opens a screen: the card waits for the Install tap.
     */
    fun installerReply(status: InstallerStatus, automatic: Boolean): InstallerAction = when (status) {
        InstallerStatus.PendingUserAction -> if (automatic) InstallerAction.WaitForTap else InstallerAction.ShowConfirmation
        InstallerStatus.Success -> InstallerAction.Installed
        InstallerStatus.Failure -> InstallerAction.Failed
    }

    /**
     * Why an automatic install must wait, or null when restarting mux now is safe. Anything mux cannot
     * read counts as busy, so an unknown state never interrupts a send.
     */
    fun deferReason(c: InstallConditions): String? = when {
        !silentSupported(c.sdkInt) -> "This Android version asks before every update"
        c.callActive -> "A call is active"
        c.sendsInFlight == null -> "Sends could not be checked"
        c.sendsInFlight > 0 -> "A message is still sending"
        c.recording -> "A voice note or Talk is in progress"
        c.jobs.isNotEmpty() -> c.jobs.joinToString(", ").replaceFirstChar { it.uppercase() } + " in progress"
        c.screenOn && c.foreground && (c.lastInputMs == null || c.nowMs - c.lastInputMs < IDLE_MS) -> "mux is in use"
        else -> null
    }

    private fun norm(hex: String) = hex.trim().lowercase().replace(":", "")

    fun evaluate(m: ReleaseManifest, installed: InstalledApp): FeedVerdict {
        if (m.androidPackage != installed.packageName) return FeedVerdict.Rejected("The release is for another app (${m.androidPackage})")
        if (m.androidVariant != "release") return FeedVerdict.Rejected("The release is not a release build")
        if (!m.version.matches(semver)) return FeedVerdict.Rejected("The release has an unreadable version")
        val cert = norm(m.androidSigningCertSha256)
        val mine = installed.signingCertSha256?.let(::norm)
        if (!cert.matches(hex64) || mine == null || cert != mine) {
            return FeedVerdict.Rejected("The release is signed with a different key than this app")
        }
        if (m.androidVersionCode <= installed.versionCode) return FeedVerdict.UpToDate
        val sha = m.assets[APK_ASSET]?.let(::norm)
        if (sha == null || !sha.matches(hex64)) return FeedVerdict.Rejected("The release lists no checksum for the Android app")
        val tag = "v${m.version}"
        return FeedVerdict.Available(UpdateOffer(
            version = m.version,
            versionCode = m.androidVersionCode,
            apkSha256 = sha,
            apkUrl = "https://github.com/$REPO/releases/download/$tag/$APK_ASSET",
            notesUrl = "https://api.github.com/repos/$REPO/releases/tags/$tag",
            pageUrl = "https://github.com/$REPO/releases/tag/$tag",
        ))
    }

    /**
     * Whether the downloaded file may be offered for install: null when it may, else the reason.
     * The installed app's current certificate must be the APK's signer or in its lineage, so Android
     * accepts it as an update, and the APK must be signed by the manifest's certificate.
     */
    fun verifyApk(
        m: ReleaseManifest,
        offer: UpdateOffer,
        installed: InstalledApp,
        fileSha256: String,
        apk: ApkArchive?,
    ): String? {
        if (norm(fileSha256) != offer.apkSha256) return "The download did not match the release"
        if (apk == null) return "The download is not a readable Android app"
        if (apk.packageName != installed.packageName) return "The download is for another app"
        if (apk.versionCode != offer.versionCode) return "The download is not the version the release lists"
        if (apk.debuggable) return "The download is a development build"
        val signers = apk.signers.map(::norm)
        if (signers.size != 1) return "The download is not signed with this app's key"
        val mine = installed.signingCertSha256?.let(::norm) ?: return "The download is not signed with this app's key"
        if (signers[0] != norm(m.androidSigningCertSha256)) return "The download is not signed with the release's key"
        if (signers[0] != mine && mine !in apk.lineage.map(::norm)) return "The download is not signed with this app's key"
        return null
    }
}

/** Where the updater is: a card and Settings → About read this. */
data class AppUpdateState(
    /** False on a debuggable build: About says updates are off. */
    val enabled: Boolean = false,
    val autoCheck: Boolean = true,
    val lastCheckMs: Long? = null,
    val status: Status = Status.Idle,
    val offer: UpdateOffer? = null,
    val notes: String? = null,
    val metered: Boolean = false,
    val error: String? = null,
    val dismissed: Boolean = false,
    /** Settings → About's "Install updates automatically". */
    val autoInstall: Boolean = true,
    /** Android 12+: automatic installs are possible at all. */
    val silentSupported: Boolean = false,
    /** Why the ready update has not installed by itself yet; null when nothing waits. */
    val waiting: String? = null,
    /** Android asked to confirm this version's automatic install; it waits for the Install tap. */
    val confirm: Boolean = false,
    /**
     * Android lets mux install apps ("Install unknown apps"). Until the user allows it, which the
     * first update after a browser install asks for, no update can install by itself.
     */
    val installAllowed: Boolean = true,
) {
    enum class Status { Idle, Checking, UpToDate, Available, Downloading, Ready, Installing, Failed }

    /** The hub and About show the card while an update is known and not dismissed. */
    val showCard: Boolean get() = enabled && offer != null && !dismissed &&
        status in setOf(Status.Available, Status.Downloading, Status.Ready, Status.Installing, Status.Failed)
}

/** The local settings the updater keeps (a direct build's preferences). */
interface AppUpdatePrefs {
    var autoCheck: Boolean
    var lastCheckMs: Long?
    /** The last manifest read, so a known update survives a restart. */
    var lastManifest: String?
    /** The version code whose card the user dismissed. */
    var dismissedCode: Long?
    /** Settings → About's "Install updates automatically"; on by default. */
    var autoInstall: Boolean
    /** The automatic install handed to Android: "versionCode|version|startedMs", until it is confirmed. */
    var autoInstalling: String?
    /** The version code Android asked the user to confirm; no automatic retry for it. */
    var confirmCode: Long?
}

/** The network: the feed and the download. */
interface AppUpdateNetwork {
    suspend fun fetchText(url: String): String
    /** Downloads [url] to the updater's file, replacing it. */
    suspend fun download(url: String)
    fun metered(): Boolean
}

/** The downloaded APK in the app's cache, and what Android reads from it. */
interface AppUpdateFiles {
    fun exists(): Boolean
    fun sha256(): String
    fun inspect(): ApkArchive?
    fun delete()
}

/** The installed app and its installer. */
interface AppUpdateHost {
    val direct: Boolean
    val debuggable: Boolean
    /** `Build.VERSION.SDK_INT`. */
    val sdkInt: Int
    fun installed(): InstalledApp
    fun now(): Long
    /**
     * Hands the verified file to Android's installer with [AppUpdatePolicy.installSession]; false when
     * it could not start. A tapped install lets Android ask the user; an [automatic] one asks it not to.
     */
    suspend fun install(automatic: Boolean): Boolean
    /** Whether Android lets mux install apps (`PackageManager.canRequestPackageInstalls`). */
    fun mayInstallPackages(): Boolean
    /** Posts the quiet "mux updated to vX.Y.Z" notification that opens [pageUrl]. */
    fun notifyUpdated(version: String, pageUrl: String)
}

/**
 * The updater (apps.md "Direct Android updates"). It checks, downloads, verifies and hands over to the
 * installer; every Android call is behind [host], [network], [files] and [prefs].
 */
class AppUpdater(
    private val host: AppUpdateHost,
    private val network: AppUpdateNetwork,
    private val files: AppUpdateFiles,
    private val prefs: AppUpdatePrefs,
) {
    private val enabled = AppUpdatePolicy.enabled(host.direct, host.debuggable)
    private val _state = MutableStateFlow(AppUpdateState(enabled = enabled, autoCheck = prefs.autoCheck, lastCheckMs = prefs.lastCheckMs,
        autoInstall = prefs.autoInstall, silentSupported = AppUpdatePolicy.silentSupported(host.sdkInt)))
    val state: StateFlow<AppUpdateState> = _state.asStateFlow()
    private val mutex = Mutex()
    private var manifest: ReleaseManifest? = null
    private var restored = false

    /** Restores a known update after a restart, and drops a file the installed version made stale. */
    suspend fun restore() {
        if (!enabled) { files.delete(); return }
        mutex.withLock { restoreLocked() }
    }

    /** Once per process, whichever of [restore] and [autoInstall] runs first. */
    private suspend fun restoreLocked() {
        if (restored) return
        restored = true
        announceAutomaticInstall()
        if (manifest != null) return
        val m = prefs.lastManifest?.let(AppUpdatePolicy::parse)
        if (m == null) { files.delete(); return }
        apply(m, notes = null, autoDownload = false)
    }

    /** The periodic tick: checks when automatic checks are on and due. */
    suspend fun periodic() {
        if (!enabled || !AppUpdatePolicy.autoCheckDue(host.now(), prefs.lastCheckMs, prefs.autoCheck)) return
        check()
    }

    /** Check for updates now (the About row's tap, or a due periodic check). */
    suspend fun check() {
        if (!enabled) return
        mutex.withLock {
            _state.update { it.copy(status = AppUpdateState.Status.Checking, error = null) }
            val m = try {
                AppUpdatePolicy.parse(network.fetchText(AppUpdatePolicy.FEED_URL))
            } catch (e: Exception) {
                e.rethrowCancellation()
                fail("Could not reach the release feed")
                return
            }
            val now = host.now()
            prefs.lastCheckMs = now
            _state.update { it.copy(lastCheckMs = now) }
            if (m == null) { fail("The release feed could not be read"); return }
            prefs.lastManifest = AppUpdateJson.encode(m)
            val notes = (AppUpdatePolicy.evaluate(m, host.installed()) as? FeedVerdict.Available)?.let { a ->
                try { AppUpdatePolicy.parseNotes(network.fetchText(a.offer.notesUrl)) } catch (e: Exception) { e.rethrowCancellation(); null }
            }
            apply(m, notes, autoDownload = true)
        }
    }

    /** The card's Download tap, on any network. */
    suspend fun download() {
        if (!enabled) return
        mutex.withLock {
            val m = manifest ?: return
            val offer = (AppUpdatePolicy.evaluate(m, host.installed()) as? FeedVerdict.Available)?.offer ?: return
            fetchAndVerify(m, offer)
        }
    }

    /** The card's Install tap: re-verifies the file, then hands it to Android's installer. */
    suspend fun install() {
        if (!enabled) return
        mutex.withLock {
            val m = manifest ?: return
            val offer = (AppUpdatePolicy.evaluate(m, host.installed()) as? FeedVerdict.Available)?.offer ?: return
            if (!files.exists() || !verify(m, offer)) return
            _state.update { it.copy(status = AppUpdateState.Status.Installing, error = null) }
            val started = try { host.install(automatic = false) } catch (e: Exception) { e.rethrowCancellation(); false }
            if (!started) {
                _state.update { it.copy(status = AppUpdateState.Status.Ready) }
            }
        }
    }

    /**
     * The periodic tick's automatic install (Android 12+, "Install updates automatically" on): a
     * verified, not dismissed update installs without a prompt once [conditions] say restarting mux is
     * safe; otherwise it waits for a later tick. A version Android asked to confirm waits for the tap.
     */
    suspend fun autoInstall(conditions: suspend () -> InstallConditions) {
        if (!enabled || !prefs.autoInstall || !AppUpdatePolicy.silentSupported(host.sdkInt)) return
        mutex.withLock {
            // The first tick after a restart can come before restore(): restore here first.
            restoreLocked()
            val st = _state.value
            if (st.status != AppUpdateState.Status.Ready || st.dismissed) return
            // Without the install permission Android always asks: the card says what the first update needs.
            if (!refreshInstallAllowed()) return
            val m = manifest ?: return
            val offer = (AppUpdatePolicy.evaluate(m, host.installed()) as? FeedVerdict.Available)?.offer ?: return
            if (prefs.confirmCode == offer.versionCode) return
            val reason = try { AppUpdatePolicy.deferReason(conditions()) } catch (e: Exception) {
                e.rethrowCancellation()
                "The phone's state could not be read"
            }
            if (reason != null) { _state.update { it.copy(waiting = reason) }; return }
            if (!files.exists() || !verify(m, offer)) return
            prefs.autoInstalling = "${offer.versionCode}|${offer.version}|${host.now()}"
            _state.update { it.copy(status = AppUpdateState.Status.Installing, waiting = null, error = null) }
            val started = try { host.install(automatic = true) } catch (e: Exception) { e.rethrowCancellation(); false }
            if (!started) {
                prefs.autoInstalling = null
                _state.update { it.copy(status = AppUpdateState.Status.Ready) }
            }
        }
    }

    /**
     * Android wants the user to confirm an automatic install after all: the card stays, with Install,
     * and this version is not tried automatically again. The file is kept for the tap.
     */
    fun onConfirmationRequired() {
        refreshInstallAllowed()
        prefs.autoInstalling = null
        _state.value.offer?.versionCode?.let { prefs.confirmCode = it }
        _state.update {
            it.copy(status = AppUpdateState.Status.Ready, confirm = true, waiting = null, dismissed = false,
                error = null)
        }
    }

    /** Android's installer finished: success replaces the app; anything else deletes the file. */
    fun onInstallResult(success: Boolean, message: String?) {
        files.delete()
        if (success) return
        prefs.autoInstalling = null
        _state.update {
            it.copy(status = AppUpdateState.Status.Failed,
                error = message?.takeIf { m -> m.isNotBlank() }?.let { m -> "The update was not installed: $m" }
                    ?: "The update was not installed")
        }
    }

    private fun refreshInstallAllowed(): Boolean {
        val allowed = runCatching { host.mayInstallPackages() }.getOrDefault(true)
        _state.update { it.copy(installAllowed = allowed) }
        return allowed
    }

    /** The installer is waiting for the user to allow mux to install apps. */
    fun needsInstallPermission() {
        _state.update { it.copy(status = AppUpdateState.Status.Ready, error = "Allow mux to install apps, then tap Install again") }
    }

    fun dismiss() {
        val code = _state.value.offer?.versionCode ?: return
        prefs.dismissedCode = code
        _state.update { it.copy(dismissed = true) }
    }

    fun setAutoCheck(on: Boolean) {
        prefs.autoCheck = on
        _state.update { it.copy(autoCheck = on) }
    }

    fun setAutoInstall(on: Boolean) {
        prefs.autoInstall = on
        _state.update { it.copy(autoInstall = on, waiting = null) }
    }

    /**
     * After a restart: an automatic install that brought this version (or a later one) is announced
     * once. A marker for a version that is not installed is dropped after an hour, when the install
     * can no longer be pending.
     */
    private fun announceAutomaticInstall() {
        val marker = prefs.autoInstalling ?: return
        val parts = marker.split("|")
        val code = parts.getOrNull(0)?.toLongOrNull()
        val version = parts.getOrNull(1)
        val started = parts.getOrNull(2)?.toLongOrNull() ?: 0L
        if (code == null || version == null) { prefs.autoInstalling = null; return }
        if (host.installed().versionCode >= code) {
            prefs.autoInstalling = null
            runCatching { host.notifyUpdated(version, "https://github.com/${AppUpdatePolicy.REPO}/releases/tag/v$version") }
        } else if (host.now() - started > 60 * 60_000L || host.now() < started) {
            prefs.autoInstalling = null
        }
    }

    private suspend fun apply(m: ReleaseManifest, notes: String?, autoDownload: Boolean) {
        manifest = m
        val metered = network.metered()
        when (val v = AppUpdatePolicy.evaluate(m, host.installed())) {
            FeedVerdict.UpToDate -> {
                files.delete()
                _state.update { it.copy(status = AppUpdateState.Status.UpToDate, offer = null, notes = null, error = null, metered = metered) }
            }
            is FeedVerdict.Rejected -> {
                files.delete()
                _state.update { it.copy(status = AppUpdateState.Status.Failed, offer = null, notes = null, error = v.reason, metered = metered) }
            }
            is FeedVerdict.Available -> {
                val offer = v.offer
                refreshInstallAllowed()
                _state.update {
                    it.copy(offer = offer, notes = notes ?: it.notes.takeIf { _ -> it.offer?.versionCode == offer.versionCode },
                        metered = metered, error = null, dismissed = prefs.dismissedCode == offer.versionCode,
                        confirm = prefs.confirmCode == offer.versionCode,
                        waiting = it.waiting.takeIf { _ -> it.offer?.versionCode == offer.versionCode },
                        status = AppUpdateState.Status.Available)
                }
                when {
                    files.exists() -> verify(m, offer)
                    autoDownload && AppUpdatePolicy.autoDownload(metered) -> fetchAndVerify(m, offer)
                }
            }
        }
    }

    private suspend fun fetchAndVerify(m: ReleaseManifest, offer: UpdateOffer) {
        _state.update { it.copy(status = AppUpdateState.Status.Downloading, error = null) }
        try {
            network.download(offer.apkUrl)
        } catch (e: Exception) {
            e.rethrowCancellation()
            files.delete()
            fail("The download did not finish")
            return
        }
        verify(m, offer)
    }

    /** Ready when the file passes every check; otherwise deleted, with the reason shown. */
    private fun verify(m: ReleaseManifest, offer: UpdateOffer): Boolean {
        val problem = try {
            AppUpdatePolicy.verifyApk(m, offer, host.installed(), files.sha256(), files.inspect())
        } catch (e: Exception) {
            e.rethrowCancellation()
            "The download could not be checked"
        }
        if (problem != null) {
            files.delete()
            fail("$problem; it was deleted")
            return false
        }
        _state.update { it.copy(status = AppUpdateState.Status.Ready, error = null) }
        return true
    }

    private fun fail(reason: String) {
        _state.update { it.copy(status = AppUpdateState.Status.Failed, error = reason) }
    }
}

internal object AppUpdateJson {
    private val json = Json { encodeDefaults = true }
    fun encode(m: ReleaseManifest): String = json.encodeToString(ReleaseManifest.serializer(), m)
}

/** The running updater, set by the direct Android edition only; null elsewhere, which shows nothing. */
object AppUpdates {
    val updater = MutableStateFlow<AppUpdater?>(null)
}
