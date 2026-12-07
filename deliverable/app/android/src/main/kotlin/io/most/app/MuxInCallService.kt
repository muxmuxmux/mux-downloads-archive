package io.most.app

import android.Manifest
import android.app.KeyguardManager
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.media.AudioAttributes
import android.media.RingtoneManager
import android.os.PowerManager
import android.telecom.Call
import android.telecom.CallAudioState
import android.telecom.InCallService
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.app.Person
import androidx.core.content.ContextCompat
import io.most.shared.CallPhase
import io.most.shared.callTitle
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.launch

/**
 * mux's in-call service while it is the phone app (phone.md "In-call screen"). Telecom binds it for
 * every cellular call; it keeps the call's notification and opens the in-call screen. It never acts
 * on a call by itself. Emergency calls go to the phone's built-in dialer, which Telecom always uses
 * for them.
 */
class MuxInCallService : InCallService() {
    private var scope: CoroutineScope? = null

    override fun onCallAdded(call: Call) {
        super.onCallAdded(call)
        CellularCalls.service = this
        CellularCalls.onCallAdded(this, call)
        ensureWatching()
        val locked = !getSystemService(PowerManager::class.java).isInteractive ||
            getSystemService(KeyguardManager::class.java).isKeyguardLocked
        val incoming = call.details.callDirection == Call.Details.DIRECTION_INCOMING
        // An outgoing call, or any call on an unlocked phone without full-screen alerts, opens the
        // screen directly; a ringing call on a locked phone opens through its full-screen intent.
        if (!incoming || (!locked && !CallNotifications.canFullScreen(this))) {
            runCatching { startActivity(InCallActivity.intent(this)) }
                .onFailure { Log.w(TAG, "In-call screen did not open: ${it.javaClass.simpleName}") }
        }
    }

    override fun onCallRemoved(call: Call) {
        super.onCallRemoved(call)
        CellularCalls.onCallRemoved(call)
        if (CellularCalls.current().isEmpty()) CallNotifications.cancel(this)
    }

    @Deprecated("Android 14 reports call endpoints too; both keep the screen in step")
    override fun onCallAudioStateChanged(audioState: CallAudioState?) {
        @Suppress("DEPRECATION") super.onCallAudioStateChanged(audioState)
        CellularCalls.onAudioStateChanged()
    }

    @androidx.annotation.RequiresApi(34)
    override fun onCallEndpointChanged(callEndpoint: android.telecom.CallEndpoint) {
        super.onCallEndpointChanged(callEndpoint)
        CellularCalls.onEndpointChanged(callEndpoint)
    }

    @androidx.annotation.RequiresApi(34)
    override fun onAvailableCallEndpointsChanged(availableEndpoints: MutableList<android.telecom.CallEndpoint>) {
        super.onAvailableCallEndpointsChanged(availableEndpoints)
        CellularCalls.onAvailableEndpointsChanged(availableEndpoints.toList())
    }

    private fun ensureWatching() {
        if (scope != null) return
        val s = CoroutineScope(SupervisorJob() + Dispatchers.Main)
        scope = s
        s.launch { CellularCalls.ui.collectLatest { CallNotifications.update(this@MuxInCallService, it) } }
    }

    override fun onDestroy() {
        scope?.cancel()
        scope = null
        CallNotifications.cancel(this)
        if (CellularCalls.service === this) CellularCalls.service = null
        super.onDestroy()
    }

    companion object { private const val TAG = "most" }
}

/** The notification of a cellular call: ringing (CallStyle incoming) or ongoing. */
object CallNotifications {
    const val CHANNEL_INCOMING = "cellular_incoming"
    const val CHANNEL_ONGOING = "cellular_ongoing"
    private const val ID = 499_999
    const val ACTION = "io.most.app.CELLULAR_CALL_ACTION"
    const val EXTRA_WHAT = "what"
    const val EXTRA_CALL = "call"

    fun createChannels(context: Context) {
        val nm = context.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CHANNEL_INCOMING, "Incoming phone calls", NotificationManager.IMPORTANCE_HIGH).apply {
            description = "Rings for cellular calls while mux is your phone app"
            setSound(
                RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE),
                AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_NOTIFICATION_RINGTONE)
                    .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION).build(),
            )
            enableVibration(true)
        })
        nm.createNotificationChannel(NotificationChannel(CHANNEL_ONGOING, "Ongoing phone calls", NotificationManager.IMPORTANCE_DEFAULT).apply {
            description = "The call in progress, with Mute, Speaker and End"
            setSound(null, null)
        })
    }

    fun canFullScreen(context: Context): Boolean = Calls.canUseFullScreenIntent(context)

    fun cancel(context: Context) = NotificationManagerCompat.from(context).cancel(ID)

    fun update(context: Context, ui: io.most.shared.InCallUi) {
        val primary = ui.primary
        if (primary == null || primary.phase == CallPhase.Ended) { cancel(context); return }
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return
        createChannels(context)
        val ringing = io.most.shared.onlyRinging(ui)
        val title = callTitle(primary)
        val person = Person.Builder().setName(title).setImportant(true).apply {
            if (primary.number.isNotBlank()) setUri("tel:${primary.number}")
        }.build()
        val open = PendingIntent.getActivity(context, ID, InCallActivity.intent(context),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        fun action(what: String, code: Int) = PendingIntent.getBroadcast(context, ID + code,
            Intent(context, CallActionReceiver::class.java).setAction(ACTION).putExtra(EXTRA_WHAT, what).putExtra(EXTRA_CALL, primary.id),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val b = if (ringing != null) {
            NotificationCompat.Builder(context, CHANNEL_INCOMING)
                .setContentTitle(title)
                .setContentText("Incoming call")
                .setFullScreenIntent(open, true)
                // Answer opens the in-call screen, which answers: Android blocks activity starts
                // from a notification's broadcast.
                .setStyle(NotificationCompat.CallStyle.forIncomingCall(person, action("decline", 1),
                    PendingIntent.getActivity(context, ID + 2, InCallActivity.intent(context).putExtra(InCallActivity.EXTRA_ANSWER, primary.id),
                        PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)))
                .setOngoing(true)
        } else {
            NotificationCompat.Builder(context, CHANNEL_ONGOING)
                .setContentTitle(title)
                .setContentText(io.most.shared.callStatus(primary, System.currentTimeMillis()))
                .setUsesChronometer(primary.connectedAt != null)
                .setWhen(primary.connectedAt ?: System.currentTimeMillis())
                .setStyle(NotificationCompat.CallStyle.forOngoingCall(person, action("end", 3)))
                .addAction(0, if (ui.muted) "Unmute" else "Mute", action(if (ui.muted) "unmute" else "mute", 4))
                .addAction(0, if (ui.audio.speakerOn) "Speaker off" else "Speaker", action("speaker", 5))
                .setOngoing(true)
        }
        b.setSmallIcon(NotificationIcons.smallIcon(io.most.shared.PhoneNetwork))
            .setCategory(NotificationCompat.CATEGORY_CALL)
            .setPriority(NotificationCompat.PRIORITY_MAX)
            .setContentIntent(open)
            .addPerson(person)
        try {
            NotificationManagerCompat.from(context).notify(ID, b.build())
        } catch (e: Exception) {
            Log.w("most", "Call notification failed: ${e.javaClass.simpleName}")
            runCatching { NotificationManagerCompat.from(context).notify(ID, b.setStyle(null).build()) }
        }
    }
}

/** A button on the call's notification: the user's tap, acted on the call it names. */
class CallActionReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != CallNotifications.ACTION) return
        val id = intent.getStringExtra(CallNotifications.EXTRA_CALL).orEmpty()
        when (intent.getStringExtra(CallNotifications.EXTRA_WHAT)) {
            "decline" -> CellularCalls.decline(id)
            "end" -> CellularCalls.end(id)
            "mute" -> CellularCalls.mute(true)
            "unmute" -> CellularCalls.mute(false)
            "speaker" -> CellularCalls.toggleSpeaker()
        }
    }
}
