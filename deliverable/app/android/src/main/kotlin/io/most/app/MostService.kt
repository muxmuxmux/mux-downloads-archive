package io.most.app

import android.app.Notification
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import io.most.shared.AccountExportFolders
import io.most.shared.Api
import io.most.shared.NetworkLogos
import io.most.shared.request
import io.most.shared.type
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

/**
 * The foreground service that runs the Go core and holds every network socket (apps.md).
 * Type specialUse, never dataSync.
 */
class MostService : Service() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    private var collecting = false
    private var watcher: DeviceWatcher? = null
    private val calendarNoticeLock = Mutex()
    private val handledCalendarNotices = LinkedHashSet<String>()
    private val multiSendFailureRefresh = Channel<Unit>(Channel.CONFLATED)

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        // The MCP notification's Stop, and Background access turned on or off (mcp-server.md).
        when (intent?.action) {
            McpAndroid.ACTION_STOP -> scope.launch(Dispatchers.IO) {
                McpAndroid.stop(this@MostService)
                refreshOngoing()
            }
            McpAndroid.ACTION_REFRESH -> scope.launch(Dispatchers.IO) {
                McpAndroid.reportBackground(McpAndroid.backgroundWanted(this@MostService))
                refreshOngoing()
            }
        }
        // Every start names its type: specialUse, plus connectedDevice while Bitchat runs in Always
        // mode (bitchat.md "Permissions"). Before Android 14 there is no specialUse constant, so the
        // manifest's declared types are named instead of passing none.
        val base = if (Build.VERSION.SDK_INT >= 34) ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE
        else ServiceInfo.FOREGROUND_SERVICE_TYPE_MANIFEST
        val bitchat = if (Build.VERSION.SDK_INT >= 34) BitchatRadio.foregroundType(this) else 0
        try {
            ServiceCompat.startForeground(this, Notifications.ONGOING_ID, ongoing(), base or bitchat)
        } catch (e: SecurityException) {
            Log.w("most", "connectedDevice refused; running as specialUse only", e)
            ServiceCompat.startForeground(this, Notifications.ONGOING_ID, ongoing(), base)
        }
        if (!AndroidCore.hasStore(this)) {
            stopSelf(startId)
            return START_NOT_STICKY
        }
        try {
            AndroidCore.ensureStarted(this)
        } catch (e: Exception) {
            Log.e("most", "Core did not start", e)
        }
        if (watcher == null) {
            watcher = DeviceWatcher(this, scope).also { it.start() }
        }
        if (intent?.action == null) {
            val wanted = McpAndroid.backgroundWanted(this)
            val resume = McpAndroid.resumeOnServiceStart(this)
            if (wanted) scope.launch(Dispatchers.IO) {
                McpAndroid.reportBackground(resume)
                if (!resume) refreshOngoing()
            }
        }
        // The phone calendar syncs while the service runs, not only while the app is open.
        PhoneCalendar.start(this)
        BitchatRadio.init(this)
        LocalNetwork.init(this)
        KdeConnectLock.init(this)
        if (!collecting) {
            collecting = true
            scope.launch(Dispatchers.IO) {
                for (refresh in multiSendFailureRefresh) {
                    try {
                        MultiSendFailureNotifications.refresh(this@MostService)
                    } catch (cancelled: kotlinx.coroutines.CancellationException) {
                        throw cancelled
                    } catch (_: Exception) {
                        Log.w("most", "Could not refresh multi-send failure notices")
                    }
                }
            }
            multiSendFailureRefresh.trySend(Unit)
            scope.launch(Dispatchers.IO) {
                // Clear notifications posted by older versions for the private story feed.
                runCatching { AndroidCore.request<List<Long>>("story.feed_ids") }.getOrNull()
                    ?.forEach { Notifications.dismiss(this@MostService, it) }
            }
            scope.launch(start = CoroutineStart.UNDISPATCHED) {
                AndroidCore.events.collect { evt ->
                    when (evt.type()) {
                        "item.added" -> if (!Calls.onCallItem(this@MostService, evt)) Notifications.onItemAdded(this@MostService, evt)
                        "call.stopped" -> (evt["conversation_id"] as? kotlinx.serialization.json.JsonPrimitive)?.content?.toLongOrNull()
                            ?.let { Calls.stop(this@MostService, it) }
                        "conversation.changed" -> Notifications.onConversationChanged(this@MostService, evt)
                        "muxai.rule_group" -> Notifications.onRuleGroup(this@MostService, evt)
                        "blast.changed" -> Notifications.onBlastChanged(this@MostService, evt)
                        "broadcasts.changed", "person.multi_send_failures.changed", "people.changed" ->
                            multiSendFailureRefresh.trySend(Unit)
                        "account.changed" -> {
                            Notifications.onAccountsChanged()
                            LocalNetwork.refresh()
                            multiSendFailureRefresh.trySend(Unit)
                            val account = evt["account"] as? kotlinx.serialization.json.JsonObject
                            if ((account?.get("network") as? kotlinx.serialization.json.JsonPrimitive)?.content == "gmessages") {
                                PhoneSms.refresh(this@MostService)
                            }
                        }
                        "core.ready", "account.removed" -> {
                            LocalNetwork.refresh()
                            PhoneSms.refresh(this@MostService)
                            multiSendFailureRefresh.trySend(Unit)
                            if (evt.type() == "core.ready") {
                                // A resumed import shows its notification again after a restart.
                                ImportNotification.onChanged(this@MostService)
                                launch(Dispatchers.IO) { LiveUpdates.refresh(this@MostService) }
                                launch(Dispatchers.IO) { NetworkLogos.load(Api(AndroidCore)) }
                            }
                        }
                        // The network icon setting, changed in Settings here or on start: notification
                        // badges follow it (apps.md "Android notifications", Avatars).
                        "prefs.changed" -> {
                            val key = (evt["key"] as? kotlinx.serialization.json.JsonPrimitive)?.content
                            val convId = (evt["conversation_id"] as? kotlinx.serialization.json.JsonPrimitive)?.content?.toLongOrNull() ?: 0L
                            if (key == NetworkLogos.PREF && convId == 0L) {
                                NetworkLogos.colour = NetworkLogos.colourFromPref((evt["value"] as? kotlinx.serialization.json.JsonPrimitive)?.content)
                            }
                        }
                        // Live Updates follow Tracking's changes and its live ticks (tracking.md "How it updates").
                        "tracking.live" -> launch(Dispatchers.IO) { LiveUpdates.refresh(this@MostService) }
                        "notifications.categories.changed" -> NotificationCategoryPolicy.update(evt)?.let { next ->
                            Notifications.onCategorySettings(this@MostService, next)
                            multiSendFailureRefresh.trySend(Unit)
                            launch(Dispatchers.IO) { LiveUpdates.refresh(this@MostService) }
                        }
                        "reminder.fired" -> Notifications.onReminder(this@MostService, evt)
                        "event.reminder" -> handleCalendarNotice(evt)
                        "graph.notify" -> Notifications.onGraphBirthday(this@MostService, evt)
                        "request.new" -> Notifications.onRequest(this@MostService, evt)
                        "timers.next" -> Alarms.onNextEvent(this@MostService, evt)
                        // The app's visibility with the nearby grace (battery.md "Nearby features after
                        // leaving the app"): Bitchat's radio and the multicast lock follow it.
                        "nearby.visible" -> {
                            val visible = (evt["visible"] as? kotlinx.serialization.json.JsonPrimitive)?.content == "true"
                            BitchatRadio.setAppVisible(this@MostService, visible)
                            LocalNetwork.setAppVisible(this@MostService, visible)
                        }
                        "profiles.summary" -> Notifications.onProfileSummary(this@MostService, evt)
                        "profiles.changed" -> {
                            multiSendFailureRefresh.trySend(Unit)
                            launch(Dispatchers.IO) { Notifications.onProfilesChanged(this@MostService) }
                        }
                        "bitchat.tx" -> BitchatRadio.onTx(evt)
                        "bitchat.state" -> BitchatRadio.onState(this@MostService, evt)
                        // The Google Photos import's progress notification (google-photos.md "The import notification").
                        "gphotos.changed" -> ImportNotification.onChanged(this@MostService)
                        "localsend.state" -> LocalSendAndroid.onState(this@MostService, evt)
                        "localsend.offer" -> LocalSendAndroid.onOffer(this@MostService, evt)
                        "localsend.offer_ended", "localsend.offer_answered" -> LocalSendAndroid.onOfferEnded(this@MostService, evt)
                        "kdeconnect.state" -> KdeConnectLock.onState(this@MostService, evt)
                    }
                }
            }
            // Notifications posted before the app is ever opened (after a boot) follow the network
            // icon setting too (apps.md "Android notifications", Avatars).
            scope.launch(Dispatchers.IO) { NetworkLogos.load(Api(AndroidCore)) }
            scope.launch {
                NotificationCategoryPolicy.current()?.let { Notifications.onCategorySettings(this@MostService, it) }
                Alarms.refresh(this@MostService)
                replayCalendarNotices()
            }
            scope.launch(Dispatchers.IO) { LiveUpdates.refresh(this@MostService) }
            scope.launch(Dispatchers.IO) { LocalSendAndroid.sync(this@MostService) }
            // Google Photos' watched folder and Quick Share arrivals watch for changes themselves
            // (google-photos.md, nearby-share.md).
            GooglePhotos.start(this)
            Arrivals.start(this)
            // The periodic syncs share one 15-minute tick, so they wake the process together: texts,
            // the export folders, Google Photos' folder and Quick Share arrivals every tick, the call
            // history at start and every six hours (phone.md), and the direct edition's update check at
            // start and at most every six hours (apps.md "Direct Android updates").
            scope.launch {
                var tick = 0L
                while (true) {
                    // One sync failing never stops the others.
                    suspend fun step(name: String, run: suspend () -> Unit) {
                        try {
                            run()
                        } catch (e: kotlinx.coroutines.CancellationException) {
                            throw e
                        } catch (e: Exception) {
                            Log.w("most", "Periodic $name failed: ${e.javaClass.simpleName}")
                        }
                    }
                    if (tick % CALL_HISTORY_TICKS == 0L) step("call history") { CallHistory.periodic(this@MostService) }
                    step("texts") { PhoneSms.refresh(this@MostService) }
                    AndroidAppUpdate.periodic(scope)
                    step("export folders") { AccountExportFolders.scan(this@MostService, AndroidCore) }
                    step("LinkedIn exports") { LinkedInDeferredExports.scan(this@MostService) }
                    step("Meta exports") { MetaMonthlyExports.scan(this@MostService, allowMonthlyRequest = tick > 0) }
                    if (tick > 0) {
                        step("Google Photos") { GooglePhotos.periodic(this@MostService) }
                        step("arrivals") { Arrivals.periodic(this@MostService) }
                    }
                    kotlinx.coroutines.delay(PERIODIC_TICK_MS)
                    tick++
                }
            }
        }
        return START_STICKY
    }

    private suspend fun replayCalendarNotices() {
        try {
            val result = AndroidCore.call("calendar.pending_reminders") as? JsonArray ?: return
            for (notice in result.filterIsInstance<JsonObject>()) handleCalendarNotice(notice)
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Exception) {
            Log.w("most", "Calendar alerts could not be recovered", e)
        }
    }

    private suspend fun handleCalendarNotice(event: JsonObject) = calendarNoticeLock.withLock {
        val key = (event["notice_key"] as? JsonPrimitive)?.content
        if (key == null || key !in handledCalendarNotices) {
            if (PhoneCalendar.granted(this)) Notifications.onEventReminder(this, event)
            if (key != null) {
                handledCalendarNotices.add(key)
                if (handledCalendarNotices.size > 256) handledCalendarNotices.remove(handledCalendarNotices.first())
            }
        }
        if (key != null) {
            try {
                AndroidCore.call("calendar.reminder_ack", buildJsonObject { put("key", key) })
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Exception) {
                Log.w("most", "Calendar alert could not be acknowledged", e)
            }
        }
    }

    private fun ongoing(): Notification {
        val open = PendingIntent.getActivity(
            this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val b = NotificationCompat.Builder(this, Notifications.CHANNEL_SERVICE)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle("mux is connected")
            .setContentText("Keeping your chat networks connected on this device")
            .setOngoing(true)
            .setContentIntent(open)
            .setPriority(NotificationCompat.PRIORITY_MIN)
            .setForegroundServiceBehavior(NotificationCompat.FOREGROUND_SERVICE_IMMEDIATE)
        if (McpAndroid.backgroundWanted(this)) {
            // Background access (mcp-server.md "Availability"): the server stays reachable, with Stop.
            val stop = PendingIntent.getService(this, 1, Intent(this, MostService::class.java).setAction(McpAndroid.ACTION_STOP),
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
            b.setContentText("MCP server is available to your clients")
                .setPriority(NotificationCompat.PRIORITY_LOW)
                .addAction(0, "Stop MCP server", stop)
        }
        return b.build()
    }

    private fun refreshOngoing() {
        runCatching {
            androidx.core.app.NotificationManagerCompat.from(this).notify(Notifications.ONGOING_ID, ongoing())
        }
    }

    override fun onDestroy() {
        // The OS or the user stopped the service: Background access ends with it.
        if (McpAndroid.backgroundWanted(this)) Thread { McpAndroid.reportBackground(false) }.start()
        LocalNetwork.setLocalSendRunning(this, false)
        watcher?.stop()
        PhoneSms.stop(this)
        watcher = null
        multiSendFailureRefresh.close()
        scope.cancel()
        super.onDestroy()
    }

    companion object {
        /** The periodic syncs' shared tick, and the call history's every six hours of it. */
        private const val PERIODIC_TICK_MS = 15 * 60_000L
        private const val CALL_HISTORY_TICKS = CallHistory.PERIOD_MS / PERIODIC_TICK_MS

        fun start(context: Context) {
            ContextCompat.startForegroundService(context, Intent(context, MostService::class.java))
        }
    }
}
