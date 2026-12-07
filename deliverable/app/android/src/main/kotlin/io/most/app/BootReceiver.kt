package io.most.app

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.util.Log

/**
 * Restarts the service after a reboot or an app update, so chats keep arriving; the service then
 * sets the alarm for the core's next due time (apps.md "Reminders and alarms"). If Android refuses
 * the service, the core still fires what came due while the phone was off and the alarm is set
 * from here.
 */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        when (intent.action) {
            Intent.ACTION_BOOT_COMPLETED, Intent.ACTION_MY_PACKAGE_REPLACED -> {
                try {
                    MostService.start(context)
                } catch (e: Exception) {
                    Log.w("most", "Could not start the service after a boot or update", e)
                    TimerTickJob.enqueue(context)
                }
            }
        }
    }
}
