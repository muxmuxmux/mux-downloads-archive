package io.most.app

import android.Manifest
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import io.most.shared.localsendOfferEndedOf
import io.most.shared.localsendOfferOf
import io.most.shared.localsendStateOf
import kotlinx.serialization.json.JsonObject

/**
 * LocalSend's Android side (localsend.md): the core runs the protocol, this holds the Wi-Fi
 * multicast lock while LocalSend runs and posts a quiet link to each incoming offer's chat. Shares
 * from other apps reach it through the Share to chooser (ShareTargets).
 */
object LocalSendAndroid {
    private const val CHANNEL = "localsend"
    private const val OFFER_ID = 700_001
    /**
     * A localsend.state event: receiving multicast needs the lock, held only while LocalSend runs.
     * The lock is shared with the other local-network sources (MulticastLocks).
     */
    fun onState(context: Context, evt: JsonObject) {
        val st = localsendStateOf(evt) ?: return
        LocalNetwork.setLocalSendRunning(context, st.running, st.link)
    }

    /** Reads LocalSend's state once, for a state event sent before the service listened. */
    fun sync(context: Context) {
        runCatching {
            val st = AndroidCore.callBlocking("localsend.status", kotlinx.serialization.json.buildJsonObject {})
            onState(context, kotlinx.serialization.json.buildJsonObject {
                put("type", kotlinx.serialization.json.JsonPrimitive("localsend.state")); put("state", st)
            })
        }
    }

    /** An incoming offer notification opens the exact chat, where the user can review it. */
    fun onOffer(context: Context, evt: JsonObject) {
        val offer = localsendOfferOf(evt) ?: return
        if (offer.conversation_id <= 0 || offer.id.isBlank()) return
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return
        val nm = context.getSystemService(NotificationManager::class.java)
        if (nm.getNotificationChannel(CHANNEL) == null) {
            nm.createNotificationChannel(NotificationChannel(CHANNEL, "LocalSend", NotificationManager.IMPORTANCE_LOW))
        }
        val open = PendingIntent.getActivity(context, OFFER_ID,
            Notifications.conversationIntent(context, offer.conversation_id, offer.device.alias),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val n = NotificationCompat.Builder(context, CHANNEL)
            .setSmallIcon(R.drawable.ic_net_localsend)
            .setContentTitle("LocalSend offer")
            .setContentText("Open the chat to review the transfer.")
            .setCategory(NotificationCompat.CATEGORY_MESSAGE)
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setSilent(true)
            .setAutoCancel(true)
            .setContentIntent(open)
            .build()
        try {
            NotificationManagerCompat.from(context).notify(offer.id, OFFER_ID, n)
        } catch (e: SecurityException) {
        }
    }

    /** Removes the notification when its offer was answered or ended. */
    fun onOfferEnded(context: Context, evt: JsonObject) {
        val offerId = localsendOfferEndedOf(evt) ?: return
        runCatching { NotificationManagerCompat.from(context).cancel(offerId, OFFER_ID) }
    }
}
