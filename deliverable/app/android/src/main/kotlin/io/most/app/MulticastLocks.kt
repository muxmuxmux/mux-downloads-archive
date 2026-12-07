package io.most.app

import android.content.Context
import android.net.wifi.WifiManager
import android.util.Log

/**
 * The one Wi-Fi multicast lock every local-network source shares (KDE Connect, LocalSend, and any
 * later one). Each source holds it under its own name; the lock is held while any name holds it
 * and released when the last one lets go, so one source turning off never takes it from another.
 */
object MulticastLocks {
    private const val TAG = "most"
    private val holders = mutableSetOf<String>()
    private var lock: WifiManager.MulticastLock? = null

    /** Holds the lock for [owner] while [on], or lets go of [owner]'s hold. */
    @Synchronized
    fun hold(context: Context, owner: String, on: Boolean) {
        if (on) holders.add(owner) else holders.remove(owner)
        if (holders.isNotEmpty() && lock?.isHeld != true) {
            if (lock != null) Log.w(TAG, "Multicast lock was lost; acquiring it again for $owner")
            try {
                val wifi = context.applicationContext.getSystemService(Context.WIFI_SERVICE) as? WifiManager ?: return
                lock = wifi.createMulticastLock("most-local").apply { setReferenceCounted(false); acquire() }
            } catch (e: Exception) {
                Log.w(TAG, "No multicast lock for $owner", e)
            }
        } else if (holders.isEmpty()) {
            lock?.let { runCatching { if (it.isHeld) it.release() } }
            lock = null
        }
    }

    /** Whether [owner] holds the lock now. */
    @Synchronized
    fun holds(owner: String): Boolean = owner in holders && lock?.isHeld == true
}
