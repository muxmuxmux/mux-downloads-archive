package io.most.app

import android.Manifest
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.media.AudioAttributes
import android.media.RingtoneManager
import android.net.Uri
import android.os.Build
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.app.Person
import androidx.core.content.ContextCompat
import io.most.shared.NoticeCategory
import io.most.shared.declaresPermission
import io.most.shared.networkLabel
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.longOrNull

/**
 * Incoming calls (apps.md, "Android incoming calls"). most never carries call audio: it rings like a
 * phone app, full screen, and Answer hands the call off to the network's own app, or opens the chat
 * when that app is not installed. Decline only stops most's ring.
 */
object Calls {
    const val CHANNEL_RING = "calls"
    const val CHANNEL_SILENT = "calls_silent"
    const val ACTION_DISMISS = "io.most.app.CALL_DISMISS"
    private const val RING_MS = 60_000L
    private const val TAG = "most"

    /** The network's own app, by package, first installed one wins. */
    private val nativeApps = mapOf(
        "whatsapp" to listOf("com.whatsapp", "com.whatsapp.w4b"),
        "telegram" to listOf("org.telegram.messenger", "org.telegram.messenger.web"),
        "messenger" to listOf("com.facebook.orca"),
        "signal" to listOf("org.thoughtcrime.securesms"),
        "discord" to listOf("com.discord"),
    )

    fun createChannels(context: Context) {
        val nm = context.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CHANNEL_RING, "Calls", NotificationManager.IMPORTANCE_HIGH).apply {
            description = "Rings full screen when someone calls you on a chat network"
            setSound(
                RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE),
                AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_NOTIFICATION_RINGTONE)
                    .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION).build(),
            )
            enableVibration(true)
        })
        nm.createNotificationChannel(NotificationChannel(CHANNEL_SILENT, "Calls delivered silently", NotificationManager.IMPORTANCE_HIGH).apply {
            description = "Calls outside a profile's schedule: shown, not heard"
            setSound(null, null)
        })
    }

    fun notificationId(conversationId: Long) = (500_000 + conversationId).toInt()

    /** Handles a call item; returns true when it was a ringing call (no message notification then). */
    fun onCallItem(context: Context, evt: JsonObject): Boolean {
        val call = evt["call"] as? JsonObject ?: return false
        val item = evt["item"] as? JsonObject ?: return false
        val conv = evt["conversation"] as? JsonObject ?: return false
        val convId = conv.long("id") ?: return false
        val state = call.str("state")
        if (state != "ringing") {
            // Missed, ended or declined: the ring is over. A missed call still notifies as a message.
            stop(context, convId)
            return false
        }
        val fromMe = (item["from_me"] as? JsonPrimitive)?.booleanOrNull == true
        val ts = item.long("ts") ?: 0
        // The core folds the incoming-call switches into notify (chat-networks.md "Incoming calls").
        if (fromMe || evt["notify"] != JsonPrimitive(true) || System.currentTimeMillis() - ts > RING_MS ||
            !NotificationCategoryPolicy.allows(NoticeCategory.Chat, ts)) return true
        // Outside a profile's schedule a call is delivered silently: seen, not heard (chat-networks.md
        // "Profiles and notifications"). The profile names itself before the network.
        ring(context, convId, conv, call, silent = evt.str("delivery") == "silent", profile = evt.str("profile_name"))
        return true
    }

    /**
     * Stops a conversation's ring: the call was answered elsewhere or is over (core-api.md
     * "call.stopped"). Withdraws the notification and closes the full-screen view.
     */
    fun stop(context: Context, convId: Long) {
        NotificationManagerCompat.from(context).cancel(notificationId(convId))
        context.sendBroadcast(Intent(ACTION_STOPPED).setPackage(context.packageName).putExtra(Notifications.EXTRA_CONVERSATION, convId))
    }

    const val ACTION_STOPPED = "io.most.app.CALL_STOPPED"

        /** What the alert says the call is: "WhatsApp video call", "Telegram voice call". */
    fun callWhat(network: String, video: Boolean) = "${networkLabel(network)} ${if (video) "video call" else "voice call"}"

    private fun ring(context: Context, convId: Long, conv: JsonObject, call: JsonObject, silent: Boolean = false, profile: String = "") {
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return
        val network = conv.str("network")
        val isGroup = conv.str("kind") != "dm"
        val name = call.str("caller_name").ifBlank { conv.str("title") }.ifBlank { "Unknown caller" }
        val video = call.str("type") == "video"
        val what = callWhat(network, video)
        val account = call.str("account_label")
        val phone = call.str("phone")
        // A tel: URI lets Do Not Disturb's "calls from starred contacts" match the caller.
        val person = Person.Builder().setName(name).setImportant(true)
            .apply { if (phone.isNotBlank()) setUri("tel:$phone") }
            .setIcon(Notifications.avatarIcon(context, call.str("caller_avatar"), network, name)).build()
        val openChat = PendingIntent.getActivity(
            context, notificationId(convId),
            Notifications.conversationIntent(context, convId, conv.str("title")),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val dismiss = PendingIntent.getBroadcast(
            context, notificationId(convId),
            Intent(context, CallDismissReceiver::class.java).setAction(ACTION_DISMISS).putExtra(Notifications.EXTRA_CONVERSATION, convId),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        // Answer opens the network's app at the caller's chat, else the chat in most.
        val handoff = nativeIntent(context, network, isGroup, call)
        val answer = if (handoff != null) PendingIntent.getActivity(context, notificationId(convId) + 1,
            Intent(context, CallAnswerActivity::class.java).putExtra(Notifications.EXTRA_CONVERSATION, convId)
                .putExtra(CallAnswerActivity.EXTRA_TARGET, handoff).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT) else openChat
        val answerLabel = if (handoff != null) "Answer in ${networkLabel(network)}" else "Open chat"
        val text = if (handoff != null) "$what. Answer opens ${networkLabel(network)}."
            else "$what. ${networkLabel(network)} is not on this phone; answer it on another device."
        val nm = NotificationManagerCompat.from(context)
        val builder = NotificationCompat.Builder(context, if (silent) CHANNEL_SILENT else CHANNEL_RING)
            .setContentTitle(name)
            .setContentText(text)
            .setContentIntent(answer)
        if (!silent && canUseFullScreenIntent(context)) {
            val screen = PendingIntent.getActivity(
                context, notificationId(convId) + 2,
                Intent(context, IncomingCallActivity::class.java)
                    .putExtra(Notifications.EXTRA_CONVERSATION, convId)
                    .putExtra(Notifications.EXTRA_TITLE, conv.str("title"))
                    .putExtra(IncomingCallActivity.EXTRA_CALLER, name)
                    .putExtra(IncomingCallActivity.EXTRA_WHAT, listOf(what, account).filter { it.isNotBlank() }.joinToString(" · "))
                    .putExtra(IncomingCallActivity.EXTRA_ANSWER_LABEL, answerLabel)
                    .putExtra(IncomingCallActivity.EXTRA_HANDOFF, handoff)
                    .putExtra(IncomingCallActivity.EXTRA_NETWORK, network)
                    .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_NO_USER_ACTION),
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
            )
            // CallStyle needs a full-screen intent: Decline stops most's ring, Answer hands off.
            builder.setFullScreenIntent(screen, true)
                .setStyle(NotificationCompat.CallStyle.forIncomingCall(person, dismiss, answer).setIsVideo(video))
        } else {
            builder.addAction(0, answerLabel, answer).addAction(0, "Dismiss", dismiss)
        }
        builder.setSmallIcon(NotificationIcons.smallIcon(network))
            .noticeCategory(NoticeCategory.Chat)
            .setCategory(NotificationCompat.CATEGORY_CALL)
            .setPriority(NotificationCompat.PRIORITY_MAX)
            .addPerson(person)
            .setAutoCancel(true)
            .setTimeoutAfter(RING_MS)
            .setSubText(listOf(profile, networkLabel(network), account).filter { it.isNotBlank() }.joinToString(" · "))
        try {
            if (NotificationCategoryPolicy.allows(NoticeCategory.Chat)) nm.notify(notificationId(convId), builder.build())
        } catch (e: Exception) {
            // IllegalArgumentException if this Android rejects the CallStyle; fall back to plain.
            Log.w(TAG, "Call notification failed: ${e.javaClass.simpleName}")
            runCatching {
                if (NotificationCategoryPolicy.allows(NoticeCategory.Chat)) {
                    nm.notify(notificationId(convId), builder.setStyle(null).setFullScreenIntent(null, false)
                        .addAction(0, answerLabel, answer).addAction(0, "Dismiss", dismiss).build())
                }
            }
        }
    }

    fun canUseFullScreenIntent(context: Context): Boolean =
        context.declaresPermission(Manifest.permission.USE_FULL_SCREEN_INTENT) &&
            (Build.VERSION.SDK_INT < 34 || context.getSystemService(NotificationManager::class.java).canUseFullScreenIntent())

    /** The intent that opens the caller's chat in the network's own app, or null if it is not installed. */
    private fun nativeIntent(context: Context, network: String, isGroup: Boolean, call: JsonObject): Intent? {
        val pm = context.packageManager
        val pkg = nativeApps[network].orEmpty().firstOrNull { installed(pm, it) } ?: return null
        val uri = if (isGroup) null else when (network) {
            "whatsapp" -> call.str("phone").filter(Char::isDigit).takeIf { it.isNotEmpty() }?.let { "https://wa.me/$it" }
            "telegram" -> call.str("network_user_id").takeIf { it.isNotEmpty() }?.let { "tg://openmessage?user_id=$it" }
            "messenger" -> call.str("network_user_id").takeIf { it.isNotEmpty() }?.let { "fb-messenger://user/$it" }
            else -> null
        }
        val deep = uri?.let { Intent(Intent.ACTION_VIEW, Uri.parse(it)).setPackage(pkg) }
            ?.takeIf { it.resolveActivity(pm) != null }
        return (deep ?: pm.getLaunchIntentForPackage(pkg))?.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
    }

    private fun installed(pm: PackageManager, pkg: String) =
        runCatching { pm.getPackageInfo(pkg, 0) }.isSuccess

    private fun JsonObject.str(key: String) = (this[key] as? JsonPrimitive)?.content.orEmpty()
    private fun JsonObject.long(key: String) = (this[key] as? JsonPrimitive)?.longOrNull
}

/**
 * Answer on an incoming-call notification: stops most's ring and opens the network's app, which
 * rings and answers the call itself. Nothing is sent to the network.
 */
class CallAnswerActivity : android.app.Activity() {
    override fun onCreate(savedInstanceState: android.os.Bundle?) {
        super.onCreate(savedInstanceState)
        val id = intent.getLongExtra(Notifications.EXTRA_CONVERSATION, 0)
        if (id != 0L) NotificationManagerCompat.from(this).cancel(Calls.notificationId(id))
        @Suppress("DEPRECATION")
        val target = intent.getParcelableExtra<Intent>(EXTRA_TARGET)
        if (target != null) runCatching { startActivity(target) }.onFailure { Log.w("most", "Call handoff failed: ${it.javaClass.simpleName}") }
        finish()
    }

    companion object {
        const val EXTRA_TARGET = "io.most.app.CALL_TARGET"
    }
}

/** Dismiss on an incoming-call notification: stops most's ring only; the call itself goes on. */
class CallDismissReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val id = intent.getLongExtra(Notifications.EXTRA_CONVERSATION, 0)
        if (id != 0L) NotificationManagerCompat.from(context).cancel(Calls.notificationId(id))
    }
}
