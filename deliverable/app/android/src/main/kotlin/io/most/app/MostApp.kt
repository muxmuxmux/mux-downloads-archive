package io.most.app

import android.app.Application
import io.most.shared.migrateLegacyGalleryFolders
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch

class MostApp : Application() {
    override fun onCreate() {
        super.onCreate()
        // Crashes are kept for the next start (diagnostics.md).
        AppDiagnostics.install(this)
        // Hide mux from screen sharing (safety.md "Screen sharing"), before the first activity.
        ScreenShareGuard.install(this)
        CoroutineScope(Dispatchers.IO).launch { migrateLegacyGalleryFolders(this@MostApp) }
        // The last hub list, read now so the hub draws it in its first frame (views.md "Opening the app").
        val snapshotFile = filesDir.resolve("hub-snapshot.json")
        io.most.shared.HubSnapshot.storage = object : io.most.shared.HubSnapshot.Storage {
            override fun read(): String? = snapshotFile.takeIf { it.exists() }?.readText()
            override fun write(text: String) {
                val tmp = filesDir.resolve("hub-snapshot.json.tmp")
                tmp.writeText(text)
                tmp.renameTo(snapshotFile)
            }
        }
        io.most.shared.HubSnapshot.preload()
        // The last pin strip per profile, likewise (views.md "Opening the app").
        val stripFile = filesDir.resolve("strip-snapshot.json")
        io.most.shared.StripSnapshot.storage = object : io.most.shared.HubSnapshot.Storage {
            override fun read(): String? = stripFile.takeIf { it.exists() }?.readText()
            override fun write(text: String) {
                val tmp = filesDir.resolve("strip-snapshot.json.tmp")
                tmp.writeText(text)
                tmp.renameTo(stripFile)
            }
        }
        io.most.shared.StripSnapshot.preload()
        // Start-up timing for the log: rows only, never their content.
        io.most.shared.HubTiming.report = { rows, fromSnapshot ->
            val ms = android.os.SystemClock.elapsedRealtime() - android.os.Process.getStartElapsedRealtime()
            android.util.Log.i("most", "Hub first rows: $rows rows ${if (fromSnapshot) "from the snapshot" else "from the core"}, ${ms} ms after process start")
            AppDiagnostics.hubShown(ms, fromSnapshot)
        }
        // The direct edition's own updates (apps.md "Direct Android updates"); nothing in Play or F-Droid.
        AndroidAppUpdate.install(this)
        Notifications.createChannels(this)
        Calls.createChannels(this)
        CallNotifications.createChannels(this)
        CodeNotifications.createChannel(this)
        // The in-app banner's Copy marks the clip sensitive too (views.md "One-time codes").
        io.most.shared.OneTimeCodeClipboard.copy = { code, label -> CodeNotifications.copySensitive(this, code, label) }
        io.most.shared.OneTimeCodeNotices.withdraw = { itemId -> CodeNotifications.cancel(this, CodeNotifications.notificationId(itemId)) }
        // On-device transcription (apps.md "On-device language tools").
        io.most.shared.LanguageTools.speech = io.most.shared.AndroidSpeechEngine(this)
        io.most.shared.installAndroidTranslation(this)
        // Friends' voices (talk-mode.md "Friends' voices"); none in the F-Droid edition.
        io.most.shared.installAndroidVoiceClone(this)
        // Talk mode's own voices, downloaded only on the user's tap (talk-mode.md "mux voices").
        io.most.shared.installMuxVoices(this)
    }

    // The speech model is freed under memory pressure, unless Talk mode or the voice panel keeps it
    // (talk-mode.md "Loading speech"); critical pressure always frees it.
    @Suppress("DEPRECATION")
    override fun onTrimMemory(level: Int) {
        super.onTrimMemory(level)
        val critical = level == TRIM_MEMORY_RUNNING_CRITICAL || level >= TRIM_MEMORY_COMPLETE
        if (critical || level >= TRIM_MEMORY_BACKGROUND || level == TRIM_MEMORY_RUNNING_LOW) {
            io.most.shared.LanguageTools.speech.trim(critical)
        }
    }

    override fun onLowMemory() {
        super.onLowMemory()
        io.most.shared.LanguageTools.speech.trim(critical = true)
    }
}
