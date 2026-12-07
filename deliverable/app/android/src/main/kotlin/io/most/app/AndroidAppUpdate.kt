package io.most.app

import android.Manifest
import android.app.Activity
import android.app.Application
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.ApplicationInfo
import android.content.pm.PackageInstaller
import android.content.pm.PackageManager
import android.content.pm.Signature
import android.media.AudioManager
import android.net.ConnectivityManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.PowerManager
import android.provider.Settings
import android.telecom.TelecomManager
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import io.most.shared.ApkArchive
import io.most.shared.AppBusy
import io.most.shared.AppUpdateFiles
import io.most.shared.AppUpdateHost
import io.most.shared.AppUpdateNetwork
import io.most.shared.AppUpdatePolicy
import io.most.shared.AppUpdatePrefs
import io.most.shared.AppUpdater
import io.most.shared.AppUpdates
import io.most.shared.GPhotosStatus
import io.most.shared.InstallConditions
import io.most.shared.InstallSession
import io.most.shared.InstallerAction
import io.most.shared.InstallerStatus
import io.most.shared.InstalledApp
import io.most.shared.MostJson
import io.most.shared.isRunning
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.int
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive

/**
 * The direct edition's updater on Android (apps.md "Direct Android updates"). The checks themselves
 * are io.most.shared.AppUpdatePolicy; this file is only the Android side of its small interfaces.
 */
object AndroidAppUpdate {
    private const val TAG = "most"
    const val CHANNEL = "app_updates"
    private const val NOTIFICATION_ID = 0x7570 // "up"
    /** The installer callback's extra: true for an automatic (no-prompt) install. */
    const val EXTRA_AUTOMATIC = "io.most.app.UPDATE_AUTOMATIC"
    private const val AUDIO_STATES_IDLE = AudioManager.MODE_NORMAL

    @Volatile private var appContext: Context? = null

    /**
     * Whether a mux screen is up and when the user last touched or typed in mux. A resume or pause
     * counts as input, so a screen with no input tracking of its own still waits [AppUpdatePolicy.IDLE_MS].
     */
    object Input {
        @Volatile private var resumed = 0
        @Volatile var lastMs: Long? = null
            private set
        val foreground: Boolean get() = resumed > 0

        fun touched() { lastMs = System.currentTimeMillis() }

        internal val callbacks = object : Application.ActivityLifecycleCallbacks {
            override fun onActivityResumed(activity: Activity) { resumed++; touched() }
            override fun onActivityPaused(activity: Activity) { resumed = (resumed - 1).coerceAtLeast(0); touched() }
            override fun onActivityCreated(activity: Activity, savedInstanceState: Bundle?) {}
            override fun onActivityStarted(activity: Activity) {}
            override fun onActivityStopped(activity: Activity) {}
            override fun onActivitySaveInstanceState(activity: Activity, outState: Bundle) {}
            override fun onActivityDestroyed(activity: Activity) {}
        }
    }

    /** Registers the updater in the direct edition only; Play and F-Droid get none and show nothing. */
    fun install(context: Context) {
        if (!BuildConfig.DIRECT_EDITION) return
        val app = context.applicationContext
        appContext = app
        (app as? Application)?.registerActivityLifecycleCallbacks(Input.callbacks)
        createChannel(app)
        val updater = AppUpdater(Host(app), Network(app), Files(app), Prefs(app))
        AppUpdates.updater.value = updater
        CoroutineScope(Dispatchers.IO).launch {
            try { updater.restore() } catch (e: Exception) { Log.w(TAG, "Update state could not be restored: ${e.javaClass.simpleName}") }
        }
    }

    /**
     * The foreground service's shared periodic tick; the updater throttles itself to every 6 hours.
     * A download runs beside the tick, so it never holds up the other periodic syncs.
     */
    fun periodic(scope: CoroutineScope) {
        val updater = AppUpdates.updater.value ?: return
        val context = appContext ?: return
        scope.launch(Dispatchers.IO) {
            try { updater.periodic() } catch (e: kotlinx.coroutines.CancellationException) { throw e } catch (e: Exception) {
                Log.w(TAG, "Update check failed: ${e.javaClass.simpleName}")
            }
            try { updater.autoInstall { conditions(context) } } catch (e: kotlinx.coroutines.CancellationException) { throw e } catch (e: Exception) {
                Log.w(TAG, "Automatic update failed: ${e.javaClass.simpleName}")
            }
            updater.state.value.waiting?.let { Log.i(TAG, "Automatic update waits: $it") }
        }
    }

    /**
     * What the phone and mux are doing now (apps.md "Direct Android updates"). Only states and counts
     * are read: no call party, message or file name.
     */
    internal fun conditions(context: Context): InstallConditions {
        val audio = context.getSystemService(AudioManager::class.java)
        val kinds = AppBusy.kinds()
        val recordingNow = runCatching { audio?.activeRecordingConfigurations?.isNotEmpty() == true }.getOrDefault(true)
        return InstallConditions(
            sdkInt = Build.VERSION.SDK_INT,
            nowMs = System.currentTimeMillis(),
            callActive = callActive(context, audio),
            sendsInFlight = runCatching {
                AndroidCore.callBlocking("outbound.in_flight", JsonObject(emptyMap())).jsonObject["sends"]?.jsonPrimitive?.int
            }.getOrNull(),
            recording = recordingNow || kinds.any { it in RECORDING_KINDS },
            jobs = kinds.filterNot { it in RECORDING_KINDS } + listOfNotNull(photosImport()),
            foreground = Input.foreground,
            lastInputMs = Input.lastMs,
            screenOn = context.getSystemService(PowerManager::class.java)?.isInteractive ?: true,
        )
    }

    private val RECORDING_KINDS = setOf("voice note", "Talk")

    /** Any call on the phone: mux's in-call screen, another app's call audio, or Telecom's own state. */
    private fun callActive(context: Context, audio: AudioManager?): Boolean {
        val ui = CellularCalls.ui.value
        if (ui.primary != null || ui.secondary != null) return true
        if (audio == null || audio.mode != AUDIO_STATES_IDLE) return true
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.READ_PHONE_STATE) == PackageManager.PERMISSION_GRANTED) {
            return runCatching { context.getSystemService(TelecomManager::class.java)?.isInCall }.getOrNull() ?: true
        }
        return false
    }

    /** "Google Photos import" while Core reads export parts; an unreadable status counts as running. */
    private fun photosImport(): String? = runCatching {
        val s = MostJson.decodeFromJsonElement(GPhotosStatus.serializer(), AndroidCore.callBlocking("gphotos.status", JsonObject(emptyMap())))
        s.parts.any { it.isRunning() }
    }.getOrDefault(true).let { if (it) "Google Photos import" else null }

    private fun createChannel(context: Context) {
        context.getSystemService(NotificationManager::class.java)?.createNotificationChannel(
            NotificationChannel(CHANNEL, "App updates", NotificationManager.IMPORTANCE_LOW).apply {
                description = "Says when mux installed an update by itself"
                setSound(null, null)
                enableVibration(false)
                setShowBadge(false)
            })
    }

    private fun sha256(bytes: ByteArray): String =
        MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }

    private fun certs(signatures: Array<Signature>?): List<String> = signatures.orEmpty().map { sha256(it.toByteArray()) }

    private fun apkFile(context: Context) = File(context.cacheDir, "updates/mux-update.apk")

    private class Host(private val context: Context) : AppUpdateHost {
        override val direct = BuildConfig.DIRECT_EDITION
        override val debuggable = context.applicationInfo.flags and ApplicationInfo.FLAG_DEBUGGABLE != 0
        override val sdkInt = Build.VERSION.SDK_INT

        override fun installed(): InstalledApp {
            val info = context.packageManager.getPackageInfo(context.packageName, PackageManager.GET_SIGNING_CERTIFICATES)
            val signing = info.signingInfo
            val cert = if (signing == null || signing.hasMultipleSigners()) null else certs(signing.apkContentsSigners).singleOrNull()
            return InstalledApp(context.packageName, info.longVersionCode, cert)
        }

        override fun now() = System.currentTimeMillis()

        override fun mayInstallPackages() = context.packageManager.canRequestPackageInstalls()

        override fun notifyUpdated(version: String, pageUrl: String) {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
                ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
            ) return
            val open = PendingIntent.getActivity(context, NOTIFICATION_ID,
                Intent(Intent.ACTION_VIEW, Uri.parse(pageUrl)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)
            val n = NotificationCompat.Builder(context, CHANNEL)
                .setSmallIcon(R.drawable.ic_notification)
                .setContentTitle("mux updated to v$version")
                .setContentText("Tap for the release notes")
                .setPriority(NotificationCompat.PRIORITY_LOW)
                .setSilent(true)
                .setAutoCancel(true)
                .setContentIntent(open)
                .build()
            context.getSystemService(NotificationManager::class.java)?.notify(NOTIFICATION_ID, n)
        }

        override suspend fun install(automatic: Boolean): Boolean = withContext(Dispatchers.IO) {
            val pm = context.packageManager
            if (!pm.canRequestPackageInstalls()) {
                // An automatic install never opens a screen; the card asks for the permission on a tap.
                if (automatic) {
                    AppUpdates.updater.value?.onConfirmationRequired()
                    return@withContext false
                }
                // Android's "Install unknown apps" for mux; the user comes back and taps Install again.
                AppUpdates.updater.value?.needsInstallPermission()
                context.startActivity(Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:${context.packageName}"))
                    .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                return@withContext false
            }
            val file = apkFile(context)
            val installer = pm.packageInstaller
            val spec = AppUpdatePolicy.installSession(Build.VERSION.SDK_INT, automatic)
            val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL).apply {
                setAppPackageName(context.packageName)
                setSize(file.length())
                if (spec.userAction == InstallSession.UserAction.NotRequired && Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                    setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_NOT_REQUIRED)
                }
                if (spec.requestUpdateOwnership && Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
                    setRequestUpdateOwnership(true)
                }
            }
            val id = installer.createSession(params)
            try {
                installer.openSession(id).use { session ->
                    session.openWrite("mux.apk", 0, file.length()).use { out ->
                        file.inputStream().use { it.copyTo(out) }
                        session.fsync(out)
                    }
                    val callback = PendingIntent.getBroadcast(
                        context, id, Intent(context, AppUpdateInstallReceiver::class.java).putExtra(EXTRA_AUTOMATIC, automatic),
                        PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_MUTABLE,
                    )
                    session.commit(callback.intentSender)
                }
                true
            } catch (e: Exception) {
                runCatching { installer.abandonSession(id) }
                Log.w(TAG, "Update install could not start: ${e.javaClass.simpleName}")
                false
            }
        }
    }

    private class Network(private val context: Context) : AppUpdateNetwork {
        private fun open(url: String): HttpURLConnection = (URL(url).openConnection() as HttpURLConnection).apply {
            connectTimeout = 20_000
            readTimeout = 60_000
            instanceFollowRedirects = true
            setRequestProperty("User-Agent", "mux-android-updater")
        }

        override suspend fun fetchText(url: String): String = withContext(Dispatchers.IO) {
            val c = open(url)
            try {
                if (c.responseCode !in 200..299) error("HTTP ${c.responseCode}")
                c.inputStream.use { it.readBytes().decodeToString() }
            } finally { c.disconnect() }
        }

        override suspend fun download(url: String) = withContext(Dispatchers.IO) {
            val target = apkFile(context)
            target.parentFile?.mkdirs()
            val part = File(target.path + ".part")
            val c = open(url)
            try {
                if (c.responseCode !in 200..299) error("HTTP ${c.responseCode}")
                c.inputStream.use { input -> part.outputStream().use { input.copyTo(it) } }
            } catch (e: Exception) {
                part.delete()
                throw e
            } finally { c.disconnect() }
            target.delete()
            if (!part.renameTo(target)) { part.delete(); error("The download could not be saved") }
        }

        override fun metered(): Boolean =
            context.getSystemService(ConnectivityManager::class.java)?.isActiveNetworkMetered ?: true
    }

    private class Files(private val context: Context) : AppUpdateFiles {
        override fun exists() = apkFile(context).isFile

        override fun sha256(): String {
            val md = MessageDigest.getInstance("SHA-256")
            apkFile(context).inputStream().use { input ->
                val buf = ByteArray(1 shl 16)
                while (true) { val n = input.read(buf); if (n < 0) break; md.update(buf, 0, n) }
            }
            return md.digest().joinToString("") { "%02x".format(it) }
        }

        override fun inspect(): ApkArchive? {
            val info = context.packageManager.getPackageArchiveInfo(apkFile(context).path, PackageManager.GET_SIGNING_CERTIFICATES)
                ?: return null
            val signing = info.signingInfo ?: return null
            val multiple = signing.hasMultipleSigners()
            return ApkArchive(
                packageName = info.packageName,
                versionCode = info.longVersionCode,
                debuggable = (info.applicationInfo?.flags ?: 0) and ApplicationInfo.FLAG_DEBUGGABLE != 0,
                signers = certs(signing.apkContentsSigners),
                lineage = if (multiple) emptyList() else certs(signing.signingCertificateHistory),
            )
        }

        override fun delete() {
            val f = apkFile(context)
            f.delete()
            File(f.path + ".part").delete()
        }
    }

    private class Prefs(context: Context) : AppUpdatePrefs {
        private val p = context.getSharedPreferences("app_update", Context.MODE_PRIVATE)
        override var autoCheck: Boolean
            get() = p.getBoolean("auto_check", true)
            set(v) { p.edit().putBoolean("auto_check", v).apply() }
        override var lastCheckMs: Long?
            get() = p.getLong("last_check", -1L).takeIf { it >= 0 }
            set(v) { p.edit().apply { if (v == null) remove("last_check") else putLong("last_check", v) }.apply() }
        override var lastManifest: String?
            get() = p.getString("last_manifest", null)
            set(v) { p.edit().putString("last_manifest", v).apply() }
        override var dismissedCode: Long?
            get() = p.getLong("dismissed_code", -1L).takeIf { it >= 0 }
            set(v) { p.edit().apply { if (v == null) remove("dismissed_code") else putLong("dismissed_code", v) }.apply() }
        override var autoInstall: Boolean
            get() = p.getBoolean("auto_install", true)
            set(v) { p.edit().putBoolean("auto_install", v).apply() }
        // Written with commit(): an automatic install can end this process right after.
        override var autoInstalling: String?
            get() = p.getString("auto_installing", null)
            set(v) { p.edit().apply { if (v == null) remove("auto_installing") else putString("auto_installing", v) }.commit() }
        override var confirmCode: Long?
            get() = p.getLong("confirm_code", -1L).takeIf { it >= 0 }
            set(v) { p.edit().apply { if (v == null) remove("confirm_code") else putLong("confirm_code", v) }.apply() }
    }
}

/** Android's installer reports back: it asks the user, or the install finished or failed. */
class AppUpdateInstallReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val updater = AppUpdates.updater.value
        val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)
        val automatic = intent.getBooleanExtra(AndroidAppUpdate.EXTRA_AUTOMATIC, false)
        val reply = when (status) {
            PackageInstaller.STATUS_PENDING_USER_ACTION -> InstallerStatus.PendingUserAction
            PackageInstaller.STATUS_SUCCESS -> InstallerStatus.Success
            else -> InstallerStatus.Failure
        }
        when (AppUpdatePolicy.installerReply(reply, automatic)) {
            InstallerAction.ShowConfirmation -> {
                @Suppress("DEPRECATION")
                val confirm = intent.getParcelableExtra<Intent>(Intent.EXTRA_INTENT) ?: return
                context.startActivity(confirm.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            }
            InstallerAction.WaitForTap -> {
                // Android wants a confirmation after all: no screen pops up; the card offers Install.
                val session = intent.getIntExtra(PackageInstaller.EXTRA_SESSION_ID, -1)
                if (session >= 0) runCatching { context.packageManager.packageInstaller.abandonSession(session) }
                updater?.onConfirmationRequired()
            }
            InstallerAction.Installed -> updater?.onInstallResult(true, null)
            InstallerAction.Failed -> {
                val message = if (status == PackageInstaller.STATUS_FAILURE_ABORTED) "cancelled"
                    else intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE)
                updater?.onInstallResult(false, message)
                    ?: File(context.cacheDir, "updates/mux-update.apk").delete()
            }
        }
    }
}
