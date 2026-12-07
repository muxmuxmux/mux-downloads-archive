package io.most.app

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.util.Log
import androidx.compose.ui.graphics.toArgb
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import io.most.shared.GPhotosStatus
import io.most.shared.ImportNotice
import io.most.shared.ImportNoticeKind
import io.most.shared.MostJson
import io.most.shared.SettingsSection
import io.most.shared.importNotice
import io.most.shared.mostColorScheme
import kotlinx.serialization.json.JsonObject
import java.util.concurrent.Executors

/**
 * The Google Photos import notification (google-photos.md "The import notification"): one
 * notification, ongoing while parts are read, on its own silent channel, updated at most once a
 * second as the core reports progress. Its waiting, sign-in and error states and the final
 * "Imported · …" are dismissible and posted once each. Only counts and states are shown; never a
 * URL or a file name.
 */
object ImportNotification {
    const val CHANNEL = "gphotos_import"
    private const val ID = 0x6770 // "gp"
    private const val ACTION_STOP = "io.most.app.GPHOTOS_STOP"
    private const val MIN_INTERVAL_MS = 1000L

    private val worker = Executors.newSingleThreadScheduledExecutor()
    private val lock = Any()
    private var scheduled = false
    private var lastRun = 0L
    /** The export whose running notification is up ("" for folder parts), null when none is. */
    private var lastExport: String? = null
    private var posted: ImportNoticeKind? = null
    private var postedKey = ""

    /** The part the Takeout browser waits on a password for, and the parts it knows; set by the browser. */
    @Volatile var password: Pair<Int, Int>? = null

    fun createChannel(context: Context) {
        val nm = context.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CHANNEL, "Google Photos import", NotificationManager.IMPORTANCE_LOW).apply {
            description = "Progress while a Google Photos export is downloaded and read"
            setSound(null, null)
            enableVibration(false)
            setShowBadge(false)
        })
    }

    /** The core said Google Photos changed: refresh, at most once a second. */
    fun onChanged(context: Context) {
        val c = context.applicationContext
        synchronized(lock) {
            if (scheduled) return
            scheduled = true
            val wait = (lastRun + MIN_INTERVAL_MS - System.currentTimeMillis()).coerceAtLeast(0)
            worker.schedule({ refresh(c) }, wait, java.util.concurrent.TimeUnit.MILLISECONDS)
        }
    }

    private fun refresh(c: Context) {
        synchronized(lock) { scheduled = false; lastRun = System.currentTimeMillis() }
        val status = runCatching {
            MostJson.decodeFromJsonElement(GPhotosStatus.serializer(), AndroidCore.callBlocking("gphotos.status", JsonObject(emptyMap())))
        }.getOrElse {
            Log.w("most", "Google Photos import notification: status failed: ${it.javaClass.simpleName}")
            return
        }
        val pw = password
        val n = synchronized(lock) { importNotice(status, pw?.first ?: -1, pw?.second ?: 0, lastExport) }
        val nm = c.getSystemService(NotificationManager::class.java)
        synchronized(lock) {
            if (n == null) {
                // A finished or failed import's notification stays until dismissed; the others go.
                if (posted != null && posted != ImportNoticeKind.Done && posted != ImportNoticeKind.Failed) nm.cancel(ID)
                if (posted != ImportNoticeKind.Done && posted != ImportNoticeKind.Failed) posted = null
                lastExport = null
                return
            }
            val key = "${n.kind}|${n.exportId}|${if (n.ongoing) "" else n.text}"
            // A dismissible state is posted once; the running progress updates in place.
            if (!n.ongoing && key == postedKey) return
            if (ContextCompat.checkSelfPermission(c, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return
            createChannel(c)
            try {
                nm.notify(ID, build(c, n, status))
            } catch (e: SecurityException) {
                return
            }
            posted = n.kind
            postedKey = key
            lastExport = when (n.kind) {
                ImportNoticeKind.Running, ImportNoticeKind.WaitingWifi, ImportNoticeKind.WaitingBattery, ImportNoticeKind.Password -> n.exportId
                else -> null
            }
        }
    }

    private fun build(c: Context, n: ImportNotice, s: GPhotosStatus): Notification {
        val flags = PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        val tap = if (n.opensBrowser) {
            val links = s.exports.firstOrNull { it.id == n.exportId }?.links.orEmpty()
            Intent(c, TakeoutBrowserActivity::class.java)
                .putStringArrayListExtra(TakeoutBrowserActivity.EXTRA_LINKS, ArrayList(links))
                .putExtra(TakeoutBrowserActivity.EXTRA_EXPORT, n.exportId)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_REORDER_TO_FRONT)
        } else if (n.conversationId != 0L) {
            Notifications.conversationIntent(c, n.conversationId, "Google Photos export")
        } else {
            Intent(c, MainActivity::class.java)
                .setAction(Intent.ACTION_VIEW)
                .setData(android.net.Uri.parse("most://settings/" + SettingsSection.GooglePhotos.key))
                .putExtra(Notifications.EXTRA_SCREEN, "settings:" + SettingsSection.GooglePhotos.key)
                .putExtra(Notifications.EXTRA_TAP, java.util.UUID.randomUUID().toString())
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
        }
        val open = PendingIntent.getActivity(c, ID, tap, flags)
        val b = NotificationCompat.Builder(c, CHANNEL)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(n.title)
            .setContentText(n.text)
            .setContentIntent(open)
            .setOngoing(n.ongoing)
            .setAutoCancel(!n.ongoing)
            .setOnlyAlertOnce(true)
            .setSilent(true)
            .setShowWhen(false)
            .setColor(mostColorScheme(false).primary.toArgb())
            .setCategory(if (n.ongoing) NotificationCompat.CATEGORY_PROGRESS else NotificationCompat.CATEGORY_STATUS)
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setPublicVersion(NotificationCompat.Builder(c, CHANNEL).setSmallIcon(R.drawable.ic_notification)
                .setContentTitle(n.title).build())
        if (n.showProgress) {
            val f = n.fraction
            b.setProgress(1000, ((f ?: 0f) * 1000).toInt(), f == null)
        }
        if (n.stop) {
            val stop = PendingIntent.getBroadcast(c, ID + 1, Intent(c, ImportStopReceiver::class.java).setAction(ACTION_STOP), flags)
            b.addAction(0, "Stop", stop)
        }
        return b.build()
    }

    /** Stop: every part stops and the stored sign-in is deleted (google-photos.md "Stop, and the app stopping"). */
    fun stopAll(context: Context) {
        val c = context.applicationContext
        synchronized(lock) { lastExport = null }
        worker.execute {
            runCatching {
                AndroidCore.ensureStarted(c)
                AndroidCore.callBlocking("gphotos.cancel", JsonObject(emptyMap()))
            }.onFailure { Log.w("most", "Stopping the Google Photos import failed: ${it.javaClass.simpleName}") }
            synchronized(lock) {
                c.getSystemService(NotificationManager::class.java).cancel(ID)
                posted = null
                postedKey = ""
                lastExport = null
            }
        }
    }
}

/** The notification's Stop. */
class ImportStopReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        ImportNotification.stopAll(context)
    }
}
