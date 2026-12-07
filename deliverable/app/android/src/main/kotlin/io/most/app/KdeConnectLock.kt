package io.most.app

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.util.Log
import io.most.shared.kdeconnectStateOf
import kotlinx.serialization.json.JsonObject

/**
 * KDE Connect's Android side (kdeconnect.md "Android"). The core holds the sockets; this holds a
 * Wi-Fi multicast lock while the core says KDE Connect runs, so broadcasts reach it with the screen
 * off, and asks the core to announce again when Wi-Fi comes up.
 */
object KdeConnectLock {
    private const val TAG = "most"
    private var callback: ConnectivityManager.NetworkCallback? = null
    /** The Wi-Fi network and its addresses last announced on, to announce again only on a change. */
    @Volatile private var announcedLink: String? = null

    /** A kdeconnect.state event: hold the lock while running, release it otherwise. */
    @Synchronized
    fun onState(context: Context, evt: JsonObject) {
        val st = kdeconnectStateOf(evt) ?: return
        if (st.running) acquire(context.applicationContext) else release(context.applicationContext)
    }

    /** At the service's start: follow the state the core already has, in case its event came first. */
    fun init(context: Context) {
        val app = context.applicationContext
        Thread {
            runCatching {
                val st = AndroidCore.callBlocking("kdeconnect.status", JsonObject(emptyMap()))
                onState(app, JsonObject(mapOf("type" to kotlinx.serialization.json.JsonPrimitive("kdeconnect.state"), "state" to st)))
            }
        }.start()
    }

    private fun acquire(app: Context) {
        // The lock is shared with the other local-network sources (MulticastLocks).
        MulticastLocks.hold(app, "kdeconnect", true)
        if (callback == null) {
            val cm = app.getSystemService(ConnectivityManager::class.java) ?: return
            val cb = object : ConnectivityManager.NetworkCallback() {
                override fun onAvailable(network: Network) {
                    announcedLink = null
                    refresh()
                }

                // Same Wi-Fi with new addresses (DHCP renewal, roaming): computers need the new route.
                override fun onLinkPropertiesChanged(network: Network, lp: LinkProperties) {
                    val key = "${network.networkHandle}/${lp.interfaceName}/" +
                        lp.linkAddresses.map { it.toString() }.sorted().joinToString(",")
                    if (key == announcedLink) return
                    val first = announcedLink == null
                    announcedLink = key
                    if (!first) refresh()
                }
            }
            try {
                cm.registerNetworkCallback(NetworkRequest.Builder().addTransportType(NetworkCapabilities.TRANSPORT_WIFI).build(), cb)
                callback = cb
            } catch (e: Exception) {
                Log.w(TAG, "KDE Connect: no network callback", e)
            }
        }
    }

    private fun refresh() {
        Thread { runCatching { AndroidCore.callBlocking("kdeconnect.refresh", JsonObject(emptyMap())) } }.start()
    }

    private fun release(app: Context) {
        MulticastLocks.hold(app, "kdeconnect", false)
        callback?.let { cb -> runCatching { app.getSystemService(ConnectivityManager::class.java)?.unregisterNetworkCallback(cb) } }
        callback = null
        announcedLink = null
    }
}
