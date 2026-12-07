package io.most.app

import android.app.KeyguardManager
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Bundle
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import io.most.shared.EmailNetworks
import io.most.shared.NoticeCategory
import io.most.shared.networkLabel
import io.most.shared.request
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
internal data class MultiSendFailure(
    val id: Long,
    val personId: Long,
    val profileId: String,
    val recipientId: Long,
    val network: String,
    val attempt: Long,
) {
    val retry get() = MultiSendRetry(id, personId, profileId, recipientId, attempt)
    val category get() = if (network in EmailNetworks) NoticeCategory.Email else NoticeCategory.Chat
}

internal data class MultiSendRetry(
    val id: Long,
    val personId: Long,
    val profileId: String,
    val recipientId: Long,
    val attempt: Long,
) {
    fun valid() = id > 0 && personId > 0 && profileId.isNotBlank() && recipientId > 0 && attempt > 0

    fun matches(failures: List<MultiSendFailure>): Boolean =
        valid() && failures.singleOrNull { it.recipientId == recipientId }?.retry == this

    fun params() = buildJsonObject {
        put("id", id)
        put("person_id", personId)
        put("profile_id", profileId)
        put("recipient_id", recipientId)
        put("attempt", attempt)
    }

    fun intent(context: Context) = Intent(context, MultiSendRetryReceiver::class.java)
        .setAction(ACTION)
        .setData(Uri.parse("most://multi-send-retry/$recipientId/$attempt"))
        .putExtra("dispatch", id)
        .putExtra("person", personId)
        .putExtra("profile", profileId)
        .putExtra("recipient", recipientId)
        .putExtra("attempt", attempt)

    companion object {
        private const val ACTION = "io.most.app.MULTI_SEND_RETRY"

        fun read(intent: Intent?): MultiSendRetry? {
            if (intent?.action != ACTION) return null
            return MultiSendRetry(
                intent.getLongExtra("dispatch", 0), intent.getLongExtra("person", 0),
                intent.getStringExtra("profile").orEmpty(), intent.getLongExtra("recipient", 0),
                intent.getLongExtra("attempt", 0),
            ).takeIf { it.valid() }
        }
    }
}

internal data class FailureNoticeChanges(val cancel: Set<Long>, val post: List<MultiSendFailure>)

internal fun planFailureNotices(
    failures: List<MultiSendFailure>,
    seen: Map<Long, Long>,
    posted: Map<Long, Long>,
): FailureNoticeChanges {
    val available = failures.groupBy { it.recipientId }.mapNotNull { (_, attempts) ->
        attempts.singleOrNull()?.takeIf { it.retry.valid() }
    }
    return FailureNoticeChanges(
        posted.keys - available.map { it.recipientId }.toSet(),
        available.filter { it.attempt > maxOf(seen[it.recipientId] ?: 0, posted[it.recipientId] ?: 0) },
    )
}

internal fun multiSendDeviceUnlocked(context: Context): Boolean =
    context.getSystemService(KeyguardManager::class.java)?.isDeviceLocked == false

internal object MultiSendFailureNotifications {
    private const val CHANNEL = "multi_send_failures"
    private const val NOTIFICATION_ID = 1
    private const val TAG_PREFIX = "most.multi-send."
    private const val EXTRA_ATTEMPT = "io.most.app.MULTI_SEND_ATTEMPT"
    private const val HISTORY_LIMIT = 512
    private val lock = Mutex()

    private suspend fun failures(): List<MultiSendFailure>? = try {
        AndroidCore.request("person.multi_send_failures")
    } catch (cancelled: CancellationException) {
        throw cancelled
    } catch (_: Exception) {
        null
    }

    suspend fun refresh(context: Context) = lock.withLock {
        val manager = context.getSystemService(NotificationManager::class.java) ?: return@withLock
        val settings = NotificationCategoryPolicy.current() ?: return@withLock
        val projected = if (NotificationManagerCompat.from(context).areNotificationsEnabled()) {
            failures()?.filter { settings.allows(it.category, it.attempt) } ?: return@withLock
        } else emptyList()
        val prefs = context.getSharedPreferences("multi_send_failure_notices", Context.MODE_PRIVATE)
        val seen = prefs.all.mapNotNull { (key, value) ->
            val recipient = key.toLongOrNull() ?: return@mapNotNull null
            (value as? Long)?.let { recipient to it }
        }.toMap().toMutableMap()
        val posted = manager.activeNotifications.mapNotNull {
            val id = it.tag?.takeIf { tag -> tag.startsWith(TAG_PREFIX) }
                ?.removePrefix(TAG_PREFIX)?.toLongOrNull() ?: return@mapNotNull null
            id to it.notification.extras.getLong(EXTRA_ATTEMPT)
        }.toMap()
        val changes = planFailureNotices(projected, seen, posted)
        changes.cancel.forEach { manager.cancel(tag(it), NOTIFICATION_ID) }
        if (changes.post.isEmpty()) return@withLock
        manager.createNotificationChannel(NotificationChannel(CHANNEL, "Send failures", NotificationManager.IMPORTANCE_DEFAULT))
        for (failure in changes.post) {
            try {
                manager.notify(tag(failure.recipientId), NOTIFICATION_ID, notification(context, failure))
                seen[failure.recipientId] = failure.attempt
            } catch (_: SecurityException) {
                // The posting permission may change between the snapshot and notify.
            }
        }
        val editor = prefs.edit().clear()
        for ((id, attempt) in seen.entries.sortedByDescending { it.value }.take(HISTORY_LIMIT)) {
            editor.putLong(id.toString(), attempt)
        }
        editor.apply()
    }

    /** Called only by a job created from the notification's explicit Retry action. */
    suspend fun retry(context: Context, target: MultiSendRetry) {
        if (!multiSendDeviceUnlocked(context) || !AndroidCore.hasStore(context)) return
        AndroidCore.ensureStarted(context)
        val current = failures() ?: return
        currentCoroutineContext().ensureActive()
        if (target.matches(current) && multiSendDeviceUnlocked(context)) {
            try {
                AndroidCore.call("person.multi_send_retry", target.params())
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (_: Exception) {
                // A concurrent change can invalidate this attempt. Reconcile its notice below.
            }
        }
        refresh(context)
    }

    private fun tag(recipientId: Long) = "$TAG_PREFIX$recipientId"

    private fun notification(context: Context, failure: MultiSendFailure): android.app.Notification {
        val open = Notifications.personConversationIntent(context, failure.personId, failure.profileId, failure.recipientId)
        val flags = PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        val retry = PendingIntent.getBroadcast(context, 0, failure.retry.intent(context), flags)
        val public = NotificationCompat.Builder(context, CHANNEL)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle("A send failed")
            .build()
        return NotificationCompat.Builder(context, CHANNEL)
            .noticeCategory(failure.category)
            .addExtras(Bundle().apply { putLong(EXTRA_ATTEMPT, failure.attempt) })
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle("Multi-send failed")
            .setContentText(networkLabel(failure.network))
            .setWhen(failure.attempt)
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setPublicVersion(public)
            .setContentIntent(PendingIntent.getActivity(context, 0, open, flags))
            .setAutoCancel(true)
            .setAllowSystemGeneratedContextualActions(false)
            .addAction(NotificationCompat.Action.Builder(0, "Retry", retry)
                .setShowsUserInterface(false)
                .setAuthenticationRequired(true)
                .build())
            .build()
    }
}
