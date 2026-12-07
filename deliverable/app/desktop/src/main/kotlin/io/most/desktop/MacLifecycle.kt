package io.most.desktop

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.graphics.vector.rememberVectorPainter
import androidx.compose.ui.window.ApplicationScope
import androidx.compose.ui.window.Tray
import io.most.shared.Api
import io.most.shared.McpGlyphs
import io.most.shared.McpStatus
import io.most.shared.mcpConfigure
import io.most.shared.mcpStatus
import io.most.shared.type
import kotlinx.coroutines.launch
import java.awt.Desktop
import java.awt.desktop.QuitStrategy

/**
 * How mux and its host quit together (apps.md "macOS app"). The host never becomes an app of its
 * own, so every quit request for mux reaches this process: Cmd-Q, the Dock's Quit, a quit sent
 * to the bundle ID, logout, restart, shutdown and SIGTERM. Each one stops the host first, unless
 * the user turned on Launch at Login, which keeps it syncing on its own. A quit is never cancelled.
 * Closing the window only hides it.
 */
internal object MacLifecycle {
    /** Whether the host is registered to launch at login; read from the Sync menu's state. */
    @Volatile var launchAtLogin = false

    /** How long a quit waits for the host to acknowledge its stop. */
    const val STOP_WAIT_MS = 2_000L

    /** How often the window starts the host again while it cannot reach it. */
    const val RELAUNCH_INTERVAL_MS = 10_000L

    /** Whether quitting the window also stops the host. */
    fun stopsHostOnQuit(launchAtLogin: Boolean, synthetic: Boolean): Boolean = !synthetic && !launchAtLogin

    /** Set once mux starts quitting: from then on it never starts the host again. */
    @Volatile var quitting = false

    /** Whether the window should start the host now, after it last tried at [lastLaunchMs]. */
    fun relaunchDue(lastLaunchMs: Long, nowMs: Long, paused: Boolean, quitting: Boolean = this.quitting): Boolean =
        !paused && !quitting && (lastLaunchMs == 0L || nowMs - lastLaunchMs >= RELAUNCH_INTERVAL_MS)

    @Volatile private var stopped = false

    /** Asks the host to stop, waiting at most [STOP_WAIT_MS]; any failure is ignored. */
    fun stopHost(client: HostClient) {
        // A host that stops makes the window's connection fail; it must not start a new one.
        quitting = true
        stopped = true
        val worker = Thread { runCatching { kotlinx.coroutines.runBlocking { client.call("desktop.stop") } } }
        worker.isDaemon = true
        worker.start()
        worker.join(STOP_WAIT_MS)
    }

    /**
     * Routes every system quit request through [quit]. The handler always calls performQuit, so
     * logout, restart and shutdown go on; it never calls cancelQuit.
     */
    fun install(client: HostClient, synthetic: Boolean) {
        // SIGTERM to the window (the release scripts stop it by PID) runs shutdown hooks, not the
        // quit handler: the host stops then too.
        Runtime.getRuntime().addShutdownHook(Thread {
            quitting = true
            if (stopsHostOnQuit(launchAtLogin, synthetic) && !stopped) stopHost(client)
        })
        if (!Desktop.isDesktopSupported()) return
        val desktop = Desktop.getDesktop()
        if (desktop.isSupported(Desktop.Action.APP_QUIT_STRATEGY)) desktop.setQuitStrategy(QuitStrategy.NORMAL_EXIT)
        if (!desktop.isSupported(Desktop.Action.APP_QUIT_HANDLER)) return
        desktop.setQuitHandler { _, response ->
            quitting = true
            if (stopsHostOnQuit(launchAtLogin, synthetic)) stopHost(client)
            response.performQuit()
        }
    }

    /** Quits mux, and the host with it unless Launch at Login is on (the synthetic window's close). */
    fun quit(client: HostClient, synthetic: Boolean, exit: () -> Unit) {
        quitting = true
        if (stopsHostOnQuit(launchAtLogin, synthetic)) stopHost(client)
        exit()
    }
}

/**
 * The MCP server's menu bar item while it runs with Background access (mcp-server.md
 * "Availability"): its state, and Stop MCP server, which turns the server off.
 */
@Composable
internal fun ApplicationScope.McpMenuBarItem(client: HostClient) {
    val api = remember(client) { Api(client) }
    var status by remember { mutableStateOf<McpStatus?>(null) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api) {
        status = runCatching { api.mcpStatus() }.getOrNull()
        client.events.collect { e ->
            if (e.type() == "mcp.status" || e.type() == "desktop.connected") status = runCatching { api.mcpStatus() }.getOrNull() ?: status
        }
    }
    val st = status ?: return
    if (!st.enabled || st.availability != "background") return
    val listening = st.listening.isNotEmpty()
    Tray(
        icon = rememberVectorPainter(McpGlyphs.Server),
        tooltip = if (listening) "Mux MCP server is available" else "Mux MCP server is waiting",
        menu = {
            Item(if (listening) "MCP server is available" else "MCP server is waiting", enabled = false) {}
            Item("Stop MCP server") {
                scope.launch { runCatching { api.mcpConfigure(st.config.copy(enabled = false)) }.onSuccess { status = it } }
            }
        },
    )
}
