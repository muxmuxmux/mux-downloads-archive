package io.most.app

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.os.Handler
import android.os.HandlerThread
import android.util.Log
import io.most.shared.LanStatus
import io.most.shared.LocalSendStatus
import io.most.shared.MostJson
import io.most.shared.lanWanted
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray
import kotlinx.serialization.json.add
import java.net.Inet4Address
import java.net.NetworkInterface

/**
 * The local-network hook for Bonjour chat (xmpp.md "Bonjour chat"). Android drops multicast
 * packets unless an app holds a WifiManager.MulticastLock, and Go can't list interfaces on Android
 * 11 and later. So while a network wants it (lan.status), the phone is on Wi-Fi, and the app is on
 * screen (or the network runs Always), this holds the shared multicast lock under the name "bonjour"
 * ([MulticastLocks], with KDE Connect and LocalSend) and hands the core the Wi-Fi interface and its
 * IPv4 addresses (lan.link); otherwise it takes the link away and lets go of Bonjour's hold only.
 */
object LocalNetwork {
    private const val TAG = "most"
    private val thread = HandlerThread("lan").apply { start() }
    private val h = Handler(thread.looper)
    private lateinit var app: Context

    @Volatile private var status = LanStatus()
    @Volatile private var appVisible = false
    private var wifi: Network? = null
    private var wifiProps: LinkProperties? = null
    /** The link last handed to the core, or null when it has none. */
    private var sent: String? = null
    private var localSendRunning = false
    private var localSendLink: String? = null

    /** Starts watching Wi-Fi; called when the service starts. */
    @Synchronized
    fun init(context: Context) {
        if (::app.isInitialized) return
        app = context.applicationContext
        val cm = app.getSystemService(ConnectivityManager::class.java)
        val request = NetworkRequest.Builder().addTransportType(NetworkCapabilities.TRANSPORT_WIFI).build()
        try {
            cm.registerNetworkCallback(request, object : ConnectivityManager.NetworkCallback() {
                override fun onAvailable(network: Network) {
                    h.post {
                        wifi = network
                        wifiProps = null
                        update()
                    }
                }

                override fun onLinkPropertiesChanged(network: Network, lp: LinkProperties) {
                    h.post {
                        if (wifi == network) {
                            wifiProps = lp
                            update()
                        }
                    }
                }

                override fun onLost(network: Network) {
                    h.post {
                        if (wifi == network) {
                            wifi = null
                            wifiProps = null
                            update()
                        }
                    }
                }
            })
        } catch (e: Exception) {
            Log.w(TAG, "Local network: can't watch Wi-Fi", e)
        }
        refresh()
    }

    /**
     * Holds LocalSend's multicast share and supplies the link after the peer starts. Every state is
     * applied, repeated ones too (localsend.md "Self-healing"): a lost lock is acquired again, and
     * the link is sent again when the core says its peer has none, for example after it restarted
     * while an event was dropped.
     */
    fun setLocalSendRunning(context: Context, running: Boolean, coreHasLink: Boolean = true) {
        init(context)
        h.post {
            if (localSendRunning != running) Log.i(TAG, "LocalSend running=$running")
            localSendRunning = running
            MulticastLocks.hold(app, "localsend", running)
            if (!running || !coreHasLink) localSendLink = null
            updateLocalSend()
        }
    }

    /**
     * On screen again: reads LocalSend's state from the core rather than trusting the last event,
     * holds the lock, resends the link (the core ignores an unchanged one) and announces.
     */
    fun resumeLocalSend(context: Context) {
        init(context)
        h.post {
            runCatching {
                MostJson.decodeFromJsonElement<LocalSendStatus>(AndroidCore.callBlocking("localsend.status", JsonObject(emptyMap())))
            }.getOrNull()?.let { st ->
                if (localSendRunning != st.running) Log.i(TAG, "LocalSend running=${st.running} (resynced)")
                localSendRunning = st.running
                if (!st.running) {
                    MulticastLocks.hold(app, "localsend", false)
                    localSendLink = null
                }
            }
            if (!localSendRunning) return@post
            MulticastLocks.hold(app, "localsend", true)
            localSendLink = null
            updateLocalSend()
            runCatching { AndroidCore.callBlocking("localsend.resume", JsonObject(emptyMap())) }
        }
    }

    private fun updateLocalSend() {
        if (!localSendRunning) return
        val network = wifi
        val props = wifiProps
        val name = props?.interfaceName
        val address = props?.linkAddresses?.firstOrNull { it.address is Inet4Address }
        val index = if (name == null) 0 else runCatching { NetworkInterface.getByName(name)?.index ?: 0 }.getOrDefault(0)
        val prefix = address?.let { "${it.address.hostAddress}/${it.prefixLength}" }
        val key = if (network != null && name != null && prefix != null) "${network.networkHandle}/$name/$index/$prefix" else null
        if (key == localSendLink) return
        val params = buildJsonObject {
            if (key != null && network != null && name != null && prefix != null) {
                put("interface", name)
                put("index", index)
                put("network", network.networkHandle)
                put("ipv4", prefix)
            }
        }
        try {
            AndroidCore.callBlocking("localsend.link", params)
            localSendLink = key
        } catch (_: Exception) {
            Log.w(TAG, "LocalSend could not update its Wi-Fi link")
        }
    }

    /** Asks the core again which networks want the link: at start and when accounts change. */
    fun refresh() {
        if (!::app.isInitialized) return
        h.post {
            try {
                status = MostJson.decodeFromJsonElement(AndroidCore.callBlocking("lan.status", JsonObject(emptyMap())))
            } catch (e: Exception) {
                Log.w(TAG, "Local network: could not read lan.status", e)
            }
            update()
        }
    }

    /**
     * Whether the app is on screen, or within the nearby grace after leaving it (the core's
     * nearby.visible); Bonjour runs only then unless its mode is Always.
     */
    fun setAppVisible(context: Context, visible: Boolean) {
        init(context)
        appVisible = visible
        h.post { update() }
    }

    /** The Wi-Fi interface, its index and IPv4 addresses, or null off Wi-Fi. */
    private fun link(): Triple<String, Int, List<String>>? {
        val lp = wifiProps ?: return null
        val name = lp.interfaceName ?: return null
        val v4 = lp.linkAddresses.mapNotNull { (it.address as? Inet4Address)?.hostAddress }
        if (v4.isEmpty()) return null
        val index = try { NetworkInterface.getByName(name)?.index ?: 0 } catch (_: Exception) { 0 }
        return Triple(name, index, v4)
    }

    private fun update() {
        if (!::app.isInitialized) return
        updateLocalSend()
        val link = link()
        if (link != null && lanWanted(status, appVisible, onWifi = true)) {
            acquire()
            val key = "${link.first}/${link.second}/${link.third.joinToString(",")}"
            if (key != sent) {
                call(buildJsonObject {
                    put("active", true)
                    put("interface", link.first)
                    put("index", link.second)
                    putJsonArray("ipv4") { link.third.forEach { add(it) } }
                })
                sent = key
            }
        } else {
            if (sent != null) {
                call(buildJsonObject { put("active", false) })
                sent = null
            }
            release()
        }
    }

    private fun call(params: JsonObject) {
        try {
            AndroidCore.callBlocking("lan.link", params)
        } catch (e: Exception) {
            Log.w(TAG, "Local network: lan.link failed", e)
        }
    }

    private fun acquire() = MulticastLocks.hold(app, "bonjour", true)

    private fun release() = MulticastLocks.hold(app, "bonjour", false)
}
