package io.most.app

import android.app.Activity
import android.app.KeyguardManager
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.os.PersistableBundle
import android.widget.Toast
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import io.most.shared.NoticeCategory
import androidx.core.graphics.drawable.IconCompat
import kotlinx.serialization.json.JsonPrimitive
import io.most.shared.OneTimeCode
import io.most.shared.OneTimeCodeState
import io.most.shared.expiresInText
import io.most.shared.oneTimeCodeOf
import kotlinx.serialization.json.JsonObject

/**
 * One-time codes on Android (views.md "One-time codes", apps.md "Android notifications"): a code
 * gets its own heads-up notification on the "One-time codes" channel with **Copy 123 456** and
 * **Not a code**, in place of the message's usual notification. Not a code opens the correction
 * dialog. Copy goes through [CopyCodeActivity], which copies without
 * opening `most` and collapses the shade. Nothing is marked read and no receipt is sent. The code is
 * never logged.
 */
object CodeNotifications {
    const val CHANNEL = "codes"
    const val EXTRA_CODE = "io.most.app.CODE"
    const val EXTRA_LABEL = "io.most.app.CODE_LABEL"
    const val EXTRA_ITEM = "io.most.app.CODE_ITEM"
    const val EXTRA_NOTIFICATION = "io.most.app.CODE_NOTIFICATION"

    fun createChannel(context: Context) {
        val nm = context.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CHANNEL, "One-time codes", NotificationManager.IMPORTANCE_HIGH).apply {
            description = "Verification codes from texts, emails and chats, with a Copy button"
            enableVibration(true)
            // The full code shows only while the phone is unlocked (apps.md "Lock screen").
            lockscreenVisibility = android.app.Notification.VISIBILITY_PRIVATE
        })
    }

    fun notificationId(itemId: Long) = 700_000 + (itemId and 0xfffff).toInt()

    private fun correctionIntent(context: Context, itemId: Long): Intent =
        Intent(context, MainActivity::class.java)
            .setAction(Intent.ACTION_VIEW)
            .setData(android.net.Uri.parse("most://code/$itemId?not"))
            .putExtra(Notifications.EXTRA_SCREEN, "otp_not")
            .putExtra(EXTRA_ITEM, itemId)
            .putExtra(Notifications.EXTRA_TAP, java.util.UUID.randomUUID().toString())
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)

    /**
     * Handles an item.added event that carries a code. Returns true when the code was shown, so the
     * message's own notification is not posted as well.
     */
    fun onItemAdded(context: Context, evt: JsonObject, silent: Boolean, category: NoticeCategory?, nativeAllowed: Boolean): Boolean {
        val code = oneTimeCodeOf(evt) ?: return false
        if (code.expired(System.currentTimeMillis())) return false
        val copied = code.autoCopy && !locked(context) && copySensitive(context, code.code, code.issuer.ifBlank { "One-time code" })
        val withCopied = if (copied) code else code.copy(autoCopy = false)
        OneTimeCodeState.offer(withCopied)
        // While `most` is open, the banner shows the code; no notification on top of it.
        if (Notifications.appResumed || !nativeAllowed) return true
        post(context, withCopied, silent, category, senderIcon(context, evt, code.network))
        return true
    }

    private fun locked(context: Context) = context.getSystemService(KeyguardManager::class.java)?.isKeyguardLocked ?: true

    /**
     * The code's sender as the app shows them (apps.md "Android notifications", Avatars): their
     * picture or sender logo, else the letter avatar, with the network badge.
     */
    private fun senderIcon(context: Context, evt: JsonObject, network: String): IconCompat? = runCatching {
        val item = evt["item"] as? JsonObject
        val conv = evt["conversation"] as? JsonObject
        fun str(o: JsonObject?, key: String) = (o?.get(key) as? JsonPrimitive)?.content.orEmpty()
        val who = io.most.shared.notificationAvatar(str(evt, "sender_avatar"), str(item, "sender_name"),
            str(conv, "kind"), str(conv, "avatar"), str(conv, "title"))
        Notifications.avatarIcon(context, who.uri, network, who.letterName)
    }.getOrNull()

    private fun post(context: Context, code: OneTimeCode, silent: Boolean, category: NoticeCategory?, icon: IconCompat? = null) {
        val id = notificationId(code.itemId)
        val label = code.issuer.ifBlank { "One-time code" }
        val now = System.currentTimeMillis()
        val open = Notifications.conversationIntent(context, code.conversationId, code.title)
        val copy = Intent(context, CopyCodeActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_NO_HISTORY or Intent.FLAG_ACTIVITY_EXCLUDE_FROM_RECENTS)
            .putExtra(EXTRA_CODE, code.code)
            .putExtra(EXTRA_LABEL, label)
            .putExtra(EXTRA_ITEM, code.itemId)
            .putExtra(EXTRA_NOTIFICATION, id)
        val copyPending = PendingIntent.getActivity(context, id, copy, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        // The lock screen names only the service (apps.md "Lock screen").
        val public = NotificationCompat.Builder(context, CHANNEL)
            .setSmallIcon(NotificationIcons.smallIcon(code.network))
            .setContentTitle("Verification code")
            .setContentText(code.issuer.ifBlank { io.most.shared.networkLabel(code.network) })
            .build()
        val status = if (code.autoCopy) "Copied" else expiresInText(code.expiresAt, now)
        val builder = NotificationCompat.Builder(context, CHANNEL)
            .noticeCategory(category)
            .setSmallIcon(NotificationIcons.smallIcon(code.network))
            .setContentTitle(code.display)
            .setContentText(code.source)
            .apply { icon?.let { setLargeIcon(it.toIcon(context)) } }
            .setSubText(status.ifBlank { null })
            .setCategory(NotificationCompat.CATEGORY_MESSAGE)
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setPublicVersion(public)
            .setAutoCancel(true)
            .setSilent(silent)
            .setOnlyAlertOnce(true)
            .setContentIntent(PendingIntent.getActivity(context, id + 1, open, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT))
            .addAction(0, "Copy ${code.display}", copyPending)
            .addAction(0, "Not a code", PendingIntent.getActivity(context, id + 3, correctionIntent(context, code.itemId),
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT))
        val left = code.expiresAt - now
        if (left > 0) builder.setTimeoutAfter(left)
        try {
            if (NotificationCategoryPolicy.allows(category)) NotificationManagerCompat.from(context).notify(id, builder.build())
        } catch (e: SecurityException) {
        }
    }

    /** Copies a code, marked sensitive; false when the clipboard refused. */
    fun copySensitive(context: Context, code: String, label: String): Boolean = try {
        val cm = context.getSystemService(ClipboardManager::class.java)
        val clip = ClipData.newPlainText(label, code)
        clip.description.extras = PersistableBundle().apply {
            if (Build.VERSION.SDK_INT >= 33) putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true)
            else putBoolean("android.content.extra.IS_SENSITIVE", true)
        }
        cm.setPrimaryClip(clip)
        true
    } catch (e: Exception) {
        false
    }

    fun cancel(context: Context, notificationId: Int) {
        NotificationManagerCompat.from(context).cancel(notificationId)
    }
}

/**
 * The notification's Copy: a translucent activity with no UI that copies the code, withdraws the
 * notification and finishes. Starting an activity collapses the shade, so the user is back in the
 * app they were signing in to; from the lock screen Android asks to unlock first.
 */
class CopyCodeActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val code = intent.getStringExtra(CodeNotifications.EXTRA_CODE).orEmpty()
        // A Live Update's Copy (a tracking number or booking code) names no item and keeps its notification.
        val item = intent.getLongExtra(CodeNotifications.EXTRA_ITEM, 0)
        if (code.isNotEmpty()) {
            val ok = CodeNotifications.copySensitive(this, code, intent.getStringExtra(CodeNotifications.EXTRA_LABEL).orEmpty())
            // Android 13 and later confirm a copy themselves; earlier versions get a toast.
            if (ok && Build.VERSION.SDK_INT < 33) Toast.makeText(this, if (item != 0L) "Code copied" else "Copied", Toast.LENGTH_SHORT).show()
            if (!ok) Toast.makeText(this, "Could not copy", Toast.LENGTH_SHORT).show()
            if (item != 0L) OneTimeCodeState.handled(item)
        }
        val notification = intent.getIntExtra(CodeNotifications.EXTRA_NOTIFICATION, 0)
        if (notification != 0) CodeNotifications.cancel(this, notification)
        finish()
        @Suppress("DEPRECATION")
        overridePendingTransition(0, 0)
    }
}
