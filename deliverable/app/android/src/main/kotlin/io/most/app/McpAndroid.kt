package io.most.app

import android.content.Context
import android.content.Intent
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.util.Log
import io.most.shared.McpPlatform
import io.most.shared.McpPlatformHooks
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import java.net.Inet4Address

/**
 * The Android side of the MCP server (mcp-server.md "Availability"). Background access rides on
 * [MostService], the existing user-visible foreground service: while it is on, the ongoing
 * notification says the server is available and offers Stop, and the core is told the background
 * mode runs. Go cannot list interfaces on Android 11 and later, so the Wi-Fi address comes from
 * ConnectivityManager.
 */
object McpAndroid {
    private const val PREFS = "mcp"
    private const val KEY_BACKGROUND = "background"
    private const val KEY_STOPPED = "stopped_by_system"

    /**
     * Background access was turned on in this process. A restarted process (after the OS killed it,
     * or at boot) never resumes serving by itself: it records that the server stopped instead.
     */
    @Volatile private var session = false
    const val ACTION_REFRESH = "io.most.app.MCP_REFRESH"
    const val ACTION_STOP = "io.most.app.MCP_STOP"

    fun install(context: Context) {
        val app = context.applicationContext
        McpPlatform.hooks = object : McpPlatformHooks {
            override val backgroundSupported = true

            override fun setBackground(on: Boolean) {
                setBackgroundWanted(app, on)
                app.startService(Intent(app, MostService::class.java).setAction(ACTION_REFRESH))
            }

            override fun wifiAddress(): Pair<String, String>? = wifi(app)

            override fun consumeStoppedNotice(): Boolean {
                val p = app.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
                val stopped = p.getBoolean(KEY_STOPPED, false)
                if (stopped) p.edit().putBoolean(KEY_STOPPED, false).apply()
                return stopped
            }
        }
    }

    fun backgroundWanted(context: Context): Boolean =
        context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getBoolean(KEY_BACKGROUND, false)

    private fun setBackgroundWanted(context: Context, on: Boolean) {
        session = on
        context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putBoolean(KEY_BACKGROUND, on).apply()
    }

    /**
     * Called when the service starts without an action. Returns whether Background access continues:
     * only within the process where the user turned it on. Otherwise it ends and the panel says so.
     */
    fun resumeOnServiceStart(context: Context): Boolean {
        if (!backgroundWanted(context)) return false
        if (session) return true
        context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit()
            .putBoolean(KEY_BACKGROUND, false).putBoolean(KEY_STOPPED, true).apply()
        return false
    }

    /** Tells the core whether the background mode runs; called by the service on its thread. */
    fun reportBackground(running: Boolean) {
        runCatching {
            AndroidCore.callBlocking("mcp.background", buildJsonObject { put("running", JsonPrimitive(running)) })
        }.onFailure { Log.w("most", "MCP background state not delivered") }
    }

    /** The notification's Stop: turns the server off and ends Background access. */
    fun stop(context: Context) {
        setBackgroundWanted(context, false)
        runCatching {
            val status = AndroidCore.callBlocking("mcp.status", JsonObject(emptyMap())).jsonObject
            val cfg = buildJsonObject {
                for ((k, v) in status) if (k in setOf("lan", "interface", "lan_address", "port")) put(k, v)
                put("enabled", JsonPrimitive(false))
                put("availability", JsonPrimitive("foreground"))
            }
            AndroidCore.callBlocking("mcp.configure", cfg)
        }.onFailure { Log.w("most", "MCP server did not stop") }
        reportBackground(false)
    }

    /** The Wi-Fi interface and its private IPv4 address, ignoring VPN, cellular and hotspot. */
    @Suppress("DEPRECATION")
    fun wifi(context: Context): Pair<String, String>? {
        val cm = context.getSystemService(ConnectivityManager::class.java) ?: return null
        for (n in cm.allNetworks) {
            val caps = cm.getNetworkCapabilities(n) ?: continue
            if (!caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) || caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) continue
            val lp = cm.getLinkProperties(n) ?: continue
            val name = lp.interfaceName ?: continue
            val addr = lp.linkAddresses.map { it.address }.firstOrNull { it is Inet4Address && it.isSiteLocalAddress } ?: continue
            return name to (addr.hostAddress ?: continue)
        }
        return null
    }
}
