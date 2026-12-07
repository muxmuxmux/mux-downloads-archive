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
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.graphics.drawable.Icon
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import io.most.shared.LiveActive
import io.most.shared.LiveClock
import io.most.shared.LIVE_PROMOTION_SDK
import io.most.shared.liveLogLine
import io.most.shared.liveColor
import io.most.shared.liveShowingFrom
import io.most.shared.LiveSpec
import io.most.shared.LiveTracker
import io.most.shared.MostJson
import io.most.shared.NoticeCategory
import io.most.shared.TrackingLive
import io.most.shared.liveUpdates
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import java.time.LocalDate
import java.time.ZoneId

/**
 * Android Live Updates (tracking.md "Android Live Updates"): one ongoing notification per delivery
 * on its day, flight around its departure and scheduled ride, posted again under the same ID at
 * every tracking.live event. Android 16 and later promote it (ProgressStyle, the status-bar chip,
 * the Now Bar on One UI); earlier versions show an ordinary ongoing notification. Only counts are
 * logged, never titles, numbers or codes.
 */
object LiveUpdates {
    const val CHANNEL = "live_updates"
    private const val ACTION_DISMISSED = "io.most.app.LIVE_DISMISSED"
    private const val EXTRA_ENDS = "io.most.app.LIVE_ENDS"
    private const val MARK_DELIVERED = "Mark delivered"

    /** The extras key behind Notification.EXTRA_REQUEST_PROMOTED_ONGOING and setRequestPromotedOngoing (API 36.1). */
    private const val EXTRA_REQUEST_PROMOTED_ONGOING = "android.requestPromotedOngoing"

    private val lock = Any()
    /** Conversations whose ongoing Live Update is up now. */
    private val showing = HashSet<Long>()
    /** Conversations whose end state was posted, so it is not posted again. */
    private val finals = HashSet<Long>()
    private var lastLog = ""
    private var restored = false
    /** The chat a Live Update stands for, kept in its extras so the shade can be read back. */
    private const val EXTRA_CONV = "io.most.app.LIVE_CONVERSATION"

    fun notificationId(conversationId: Long) = 600_000 + (conversationId and 0xfffff).toInt()

    fun createChannel(context: Context) {
        val nm = context.getSystemService(NotificationManager::class.java)
        // Default importance, silent: a minimum-importance channel cannot be promoted.
        nm.createNotificationChannel(NotificationChannel(CHANNEL, "Live updates", NotificationManager.IMPORTANCE_DEFAULT).apply {
            description = "A delivery on its day, a flight around its departure and a scheduled ride"
            setSound(null, null)
            enableVibration(false)
            setShowBadge(false)
            lockscreenVisibility = Notification.VISIBILITY_PRIVATE
        })
    }

    private fun canPost(context: Context) =
        ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED

    /** Reads tracking.live and posts, updates or withdraws each Live Update. Call off the main thread. */
    fun refresh(context: Context) = synchronized(lock) {
        val live = runCatching {
            MostJson.decodeFromJsonElement(TrackingLive.serializer(), AndroidCore.callBlocking("tracking.live", JsonObject(emptyMap())))
        }.getOrElse {
            Log.w("most", "Live updates: tracking.live failed", it)
            return@synchronized
        }
        val nm = context.getSystemService(NotificationManager::class.java)
        val categories = NotificationCategoryPolicy.current() ?: return@synchronized
        if (!canPost(context)) return@synchronized
        createChannel(context)
        // After a restart, what is still in the shade counts as showing (liveShowingFrom).
        if (!restored) {
            restored = true
            showing += liveShowingFrom(runCatching { nm.activeNotifications.toList() }.getOrDefault(emptyList()).map {
                LiveActive(it.notification.channelId.orEmpty(), (it.notification.flags and Notification.FLAG_ONGOING_EVENT) != 0,
                    it.notification.extras.getLong(EXTRA_CONV, 0))
            }, CHANNEL)
        }
        val now = System.currentTimeMillis()
        val zone = ZoneId.systemDefault()
        val today = LocalDate.now(zone)
        val clock = LiveClock(now, today.toString(), today.plusDays(1).atStartOfDay(zone).toInstant().toEpochMilli(),
            today.atStartOfDay(zone).toInstant().toEpochMilli())
        val dismissed = dismissedUntil(context, now)
        val entryCategories = live.entries.associate { it.conversationId to NoticeCategory.tracking(it.kind) }
        for (active in runCatching { nm.activeNotifications.toList() }.getOrDefault(emptyList())) {
            if (active.notification.channelId != CHANNEL) continue
            val id = active.notification.extras.getLong(EXTRA_CONV, 0)
            val category = NotificationCategoryPolicy.of(active.notification) ?: entryCategories[id]
            if (!categories.allows(category)) {
                nm.cancel(active.tag, active.id)
                showing.remove(id)
            }
        }
        val promotion = Build.VERSION.SDK_INT >= LIVE_PROMOTION_SDK && nm.canPostPromotedNotifications()
        val specs = liveUpdates(live, clock, showing, categories).filter { s ->
            s.conversationId !in dismissed && (s.ongoing || s.conversationId !in finals)
        }
        val up = HashSet<Long>()
        for (s in specs) {
            if (!NotificationCategoryPolicy.allows(NoticeCategory.tracking(s.kind))) continue
            try {
                nm.notify(notificationId(s.conversationId), build(context, s, now))
            } catch (e: SecurityException) {
                continue
            }
            if (s.ongoing) up += s.conversationId else finals += s.conversationId
        }
        // Whatever no longer has a Live Update goes at once; an end state stays until its timeout.
        for (id in showing) if (id !in up && specs.none { it.conversationId == id }) nm.cancel(notificationId(id))
        showing.clear()
        showing += up
        finals.retainAll(live.entries.map { it.conversationId }.toSet())
        val line = liveLogLine(live, specs) +
            (if (Build.VERSION.SDK_INT >= LIVE_PROMOTION_SDK) ", promotion " + (if (promotion) "allowed" else "blocked") else "") +
            ", ${specs.count { it.avatar.isNotBlank() }} with a picture"
        if (line != lastLog) {
            lastLog = line
            Log.i("most", line)
        }
    }

    private fun trackerIcon(t: LiveTracker) = when (t) {
        LiveTracker.Truck -> R.drawable.ic_live_truck
        LiveTracker.Plane -> R.drawable.ic_live_plane
        LiveTracker.Car -> R.drawable.ic_live_car
    }

    /**
     * The tracker icon: a filled circle in the bar's [color] with the white glyph inside, at the
     * tracker slot's 20 dp height (tracking.md "What it shows", the bar's look). Android draws the
     * tracker untinted, so a bare white glyph would vanish on a light background.
     */
    private fun trackerBadge(context: Context, t: LiveTracker, color: Int): Icon? = runCatching {
        val px = (TRACKER_DP * context.resources.displayMetrics.density).toInt().coerceAtLeast(1)
        val bitmap = Bitmap.createBitmap(px, px, Bitmap.Config.ARGB_8888)
        val canvas = Canvas(bitmap)
        canvas.drawCircle(px / 2f, px / 2f, px / 2f, Paint(Paint.ANTI_ALIAS_FLAG).apply { this.color = color })
        val glyph = ContextCompat.getDrawable(context, trackerIcon(t))!!.mutate()
        val inset = (px * GLYPH_INSET).toInt()
        glyph.setTint(Color.WHITE)
        glyph.setBounds(inset, inset, px - inset, px - inset)
        glyph.draw(canvas)
        Icon.createWithBitmap(bitmap)
    }.getOrNull()

    /** The tracker slot's height (notification_progress_tracker_height) and the glyph's inset in the circle. */
    private const val TRACKER_DP = 20f
    private const val GLYPH_INSET = 0.12f

    private fun build(context: Context, s: LiveSpec, now: Long): Notification {
        val id = notificationId(s.conversationId)
        val flags = PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        // Tapping opens the tracking chat (tracking.md "What it shows").
        val open = PendingIntent.getActivity(context, id * 4,
            Notifications.conversationIntent(context, s.conversationId, s.title), flags)
        val dismiss = PendingIntent.getBroadcast(context, id * 4 + 1, Intent(context, LiveDismissReceiver::class.java)
            .setAction(ACTION_DISMISSED).setData(Uri.parse("most://live/${s.conversationId}"))
            .putExtra(Notifications.EXTRA_CONVERSATION, s.conversationId).putExtra(EXTRA_ENDS, s.endsAt), flags)
        val copy = if (s.copyValue.isNotBlank()) PendingIntent.getActivity(context, id * 4 + 2,
            Intent(context, CopyCodeActivity::class.java)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_NO_HISTORY or Intent.FLAG_ACTIVITY_EXCLUDE_FROM_RECENTS)
                .setData(Uri.parse("most://live-copy/${s.conversationId}"))
                .putExtra(CodeNotifications.EXTRA_CODE, s.copyValue)
                .putExtra(CodeNotifications.EXTRA_LABEL, s.copyLabel.ifBlank { "Code" }), flags) else null
        val track = if (s.trackUrl.isNotBlank()) PendingIntent.getActivity(context, id * 4 + 3,
            Intent(Intent.ACTION_VIEW, Uri.parse(s.trackUrl)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK), flags) else null
        // Mark delivered runs in the background: the core marks it, and the refresh turns this update
        // into the 10-minute Delivered notice (tracking.md "Delivery", Mark delivered).
        val mark = if (s.markDelivered) PendingIntent.getBroadcast(context, id * 4 + 2, Intent(context, LiveMarkDeliveredReceiver::class.java)
            .setData(Uri.parse("most://live-mark-delivered/${s.conversationId}"))
            .putExtra(Notifications.EXTRA_CONVERSATION, s.conversationId), flags) else null
        val copyTitle = if (s.copyLabel.isNotBlank()) "Copy ${s.copyLabel.lowercase()}" else "Copy"
        val icon = trackerIcon(s.tracker)
        val public = NotificationCompat.Builder(context, CHANNEL).setSmallIcon(icon).setContentTitle(s.publicTitle.ifBlank { "mux" }).build()
        val timeout = if (s.endsAt > now) s.endsAt - now else 0L
        // The chat's picture, as its hub row shows it (the product pictures or the store's logo), cropped
        // round, is the large icon, promoted or not: the bar's 20 dp start icon is too small for a photo.
        // One UI's Now Bar and the status-bar chip read neither; they show the app icon and the small icon.
        val large = if (s.avatar.isBlank()) null else Notifications.avatarIcon(context, s.avatar)?.toIcon(context)
        // One colour per bar, set on every segment and as the notification's colour (never colorized,
        // which would block promotion); the part ahead of the tracker is the same colour, faded.
        val color = liveColor(s.tone)

        if (Build.VERSION.SDK_INT >= LIVE_PROMOTION_SDK) {
            val style = Notification.ProgressStyle()
                .setProgressSegments(s.segments.map { Notification.ProgressStyle.Segment(it).setColor(color) })
                .setProgress(s.progress)
                .setProgressTrackerIcon(trackerBadge(context, s.tracker, color) ?: Icon.createWithResource(context, icon))
                .setStyledByProgress(true)
            val b = Notification.Builder(context, CHANNEL)
                .setSmallIcon(icon)
                .setColor(color)
                .setContentTitle(s.title)
                .setContentText(s.text)
                .setStyle(style)
                .setContentIntent(open)
                .setDeleteIntent(dismiss)
                .setOngoing(s.ongoing)
                .setAutoCancel(!s.ongoing)
                .setOnlyAlertOnce(true)
                .setCategory(Notification.CATEGORY_PROGRESS)
                .setVisibility(Notification.VISIBILITY_PRIVATE)
                .setPublicVersion(public)
                .setShortCriticalText(s.chip)
            if (large != null) b.setLargeIcon(large)
            when {
                s.countdownTo > now -> b.setWhen(s.countdownTo).setShowWhen(true).setUsesChronometer(true).setChronometerCountDown(true)
                s.whenTs > now -> b.setWhen(s.whenTs).setShowWhen(true)
                else -> b.setShowWhen(false)
            }
            // Promotion is asked for only while the update is ongoing; an end state is an ordinary one.
            b.addExtras(NotificationCategoryPolicy.tag(NoticeCategory.tracking(s.kind)).apply { putLong(EXTRA_CONV, s.conversationId) })
            if (s.ongoing) b.addExtras(Bundle().apply { putBoolean(EXTRA_REQUEST_PROMOTED_ONGOING, true) })
            if (timeout > 0) b.setTimeoutAfter(timeout)
            if (copy != null) b.addAction(Notification.Action.Builder(null as Icon?, copyTitle, copy).build())
            if (track != null) b.addAction(Notification.Action.Builder(null as Icon?, "Track", track).build())
            if (mark != null) b.addAction(Notification.Action.Builder(null as Icon?, MARK_DELIVERED, mark).build())
            return b.build()
        }

        // Android 10 to 15: an ordinary ongoing notification with a plain progress bar.
        val b = NotificationCompat.Builder(context, CHANNEL)
            .setSmallIcon(icon)
            .setColor(color)
            .setContentTitle(s.title)
            .setContentText(s.text)
            .setProgress(io.most.shared.LIVE_MAX, s.progress, false)
            .setContentIntent(open)
            .setDeleteIntent(dismiss)
            .setOngoing(s.ongoing)
            .setAutoCancel(!s.ongoing)
            .setOnlyAlertOnce(true)
            .setSilent(true)
            .setCategory(NotificationCompat.CATEGORY_PROGRESS)
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setPublicVersion(public)
            .addExtras(NotificationCategoryPolicy.tag(NoticeCategory.tracking(s.kind)).apply { putLong(EXTRA_CONV, s.conversationId) })
        if (large != null) b.setLargeIcon(large)
        when {
            s.countdownTo > now -> b.setWhen(s.countdownTo).setShowWhen(true).setUsesChronometer(true).setChronometerCountDown(true)
            s.whenTs > now -> b.setWhen(s.whenTs).setShowWhen(true)
            else -> b.setShowWhen(false)
        }
        if (timeout > 0) b.setTimeoutAfter(timeout)
        if (copy != null) b.addAction(0, copyTitle, copy)
        if (track != null) b.addAction(0, "Track", track)
        if (mark != null) b.addAction(0, MARK_DELIVERED, mark)
        return b.build()
    }

    // ---- dismissed by the user: not posted again until its window ends ----

    private fun prefs(context: Context) = context.getSharedPreferences("live_updates", Context.MODE_PRIVATE)

    private fun dismissedUntil(context: Context, now: Long): Set<Long> {
        val p = prefs(context)
        val out = HashSet<Long>()
        val stale = ArrayList<String>()
        for ((k, v) in p.all) {
            val until = (v as? Long) ?: 0L
            if (until in 1 until now) stale += k else k.toLongOrNull()?.let { out += it }
        }
        if (stale.isNotEmpty()) p.edit().apply { stale.forEach { remove(it) } }.apply()
        return out
    }

    fun onDismissed(context: Context, conversationId: Long, endsAt: Long) {
        synchronized(lock) {
            showing.remove(conversationId)
            // Without an end, it stays dismissed for a day.
            val until = if (endsAt > 0) endsAt else System.currentTimeMillis() + 24 * 3_600_000L
            prefs(context).edit().putLong(conversationId.toString(), until).apply()
        }
    }
}

/** A Live Update the user swiped away (tracking.md "How it updates"). */
class LiveDismissReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val id = intent.getLongExtra(Notifications.EXTRA_CONVERSATION, 0)
        if (id != 0L) LiveUpdates.onDismissed(context, id, intent.getLongExtra("io.most.app.LIVE_ENDS", 0))
    }
}

/**
 * Mark delivered on a delivery's Live Update (tracking.md "Delivery", Mark delivered): the core marks
 * it, then the refresh shows the 10-minute Delivered notice in its place.
 */
class LiveMarkDeliveredReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val id = intent.getLongExtra(Notifications.EXTRA_CONVERSATION, 0)
        if (id == 0L) return
        val pending = goAsync()
        CoroutineScope(Dispatchers.IO).launch {
            try {
                AndroidCore.ensureStarted(context)
                AndroidCore.call("tracking.mark_delivered", buildJsonObject { put("conversation_id", id) })
                LiveUpdates.refresh(context)
            } catch (e: Exception) {
                Log.w("most", "Mark delivered failed", e)
            } finally {
                pending.finish()
            }
        }
    }
}
