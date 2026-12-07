package io.most.app

import android.app.Notification
import android.service.notification.NotificationListenerService
import android.service.notification.StatusBarNotification

/**
 * Names the sending device of Quick Share arrivals (nearby-share.md "Device names"). Android binds it
 * only after the user turns on notification access for most. It reads only notifications that the
 * Quick Share packages post, and from them only a "received" title or text and the time; every other
 * notification is dropped unread. It never logs, dismisses or acts on any notification.
 */
class QuickShareListener : NotificationListenerService() {
    override fun onListenerConnected() = Arrivals.namesChanged(this)

    override fun onListenerDisconnected() = Arrivals.namesChanged(this)

    override fun onNotificationPosted(sbn: StatusBarNotification) {
        if (sbn.packageName !in Arrivals.PACKAGES) return
        val extras = sbn.notification?.extras ?: return
        val title = extras.getCharSequence(Notification.EXTRA_TITLE)?.toString().orEmpty()
        val text = (extras.getCharSequence(Notification.EXTRA_BIG_TEXT) ?: extras.getCharSequence(Notification.EXTRA_TEXT))?.toString().orEmpty()
        // Only finished transfers name a device; Play services posts many unrelated notifications.
        if (!title.contains("received", ignoreCase = true) && !text.contains("received", ignoreCase = true)) return
        Arrivals.onNotification(this, sbn.postTime, sbn.packageName, title, text)
    }
}
