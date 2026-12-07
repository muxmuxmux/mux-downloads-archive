package io.most.desktop

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyShortcut
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.*
import io.most.shared.App
import io.most.shared.DesktopBackActions
import io.most.shared.LocalMacEmailWindow
import io.most.shared.MostTheme
import io.most.shared.Screen
import io.most.shared.ArchiveTransferHook
import io.most.shared.rethrowCancellation
import io.most.shared.type
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.Dispatchers
import java.nio.file.Files
import java.nio.file.Path
import java.util.prefs.Preferences
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

fun main(args: Array<String>) {
    // The app's recent console output, in memory, for Logs → App and feedback reports.
    io.most.shared.AppConsoleLog.install()
    // Compose popups and dialogs must paint above embedded AppKit email views.
    System.setProperty("compose.layers.type", "WINDOW")
    val synthetic = args.firstOrNull()?.takeIf { it.startsWith("/private/tmp/mux-test.") && it.endsWith("/core.sock") }
    require(args.isEmpty() || (synthetic != null && args.size in 1..3))
    val fixtureTarget = args.getOrNull(1)?.takeIf { synthetic != null }
    val fixtureArchive = fixtureTarget?.takeIf { it.startsWith("archive:") }?.substringAfter(':')?.toLong()
    val testWidth = fixtureTarget?.takeIf { fixtureArchive == null }?.toInt()
    val testHeight = args.getOrNull(2)?.toInt()
    val testScreen = when {
        fixtureArchive != null -> Screen.ImportedArchive(fixtureArchive, "Imported conversation")
        testWidth != null -> Screen.Channel(1L, "Alice")
        else -> null
    }
    val uid = ProcessBuilder("/usr/bin/id", "-u").start().inputReader().use { it.readText().trim() }
    val client = HostClient(Path.of(synthetic ?: "/private/tmp/io.most.desktop-$uid/core.sock"), synthetic != null)
    val prefs = if (synthetic == null) Preferences.userNodeForPackage(HostClient::class.java) else null
    // MCP Background access on the Mac: the host reports the background mode while this app runs and
    // the Mac is awake, and this app shows the menu bar item with Stop (mcp-server.md).
    io.most.shared.McpPlatform.hooks = object : io.most.shared.McpPlatformHooks {
        override val backgroundSupported = true
        override fun setBackground(on: Boolean) {}
        override fun wifiAddress(): Pair<String, String>? = null
    }
    val launcher = System.getProperty("jpackage.app-path")?.let(Path::of)
    val executable = System.getenv("MUX_HOST_EXECUTABLE")?.let(Path::of) ?: launcher?.resolveSibling("mux-host")

    MacLifecycle.install(client, synthetic != null)
    // Hide mux from screen sharing (safety.md "Screen sharing"), before the first window opens.
    if (prefs != null) MacWindowSharing.install(prefs)

    application {
        if (synthetic == null) McpMenuBarItem(client)
        val state = rememberWindowState(
            width = (testWidth ?: prefs?.getInt("width", 1160) ?: 1160).coerceIn(350, 2400).dp,
            height = (testHeight ?: prefs?.getInt("height", 760) ?: 760).coerceIn(320, 1800).dp,
        )
        // Closing the window hides it; mux keeps running, with its Dock icon, until it quits. The
        // Dock icon or opening mux again shows the window (apps.md "macOS app").
        var shown by remember { mutableStateOf(true) }
        if (synthetic == null) {
            DisposableEffect(Unit) {
                val reopen = java.awt.desktop.AppReopenedListener { shown = true }
                if (java.awt.Desktop.isDesktopSupported()) java.awt.Desktop.getDesktop().addAppEventListener(reopen)
                onDispose { if (java.awt.Desktop.isDesktopSupported()) java.awt.Desktop.getDesktop().removeAppEventListener(reopen) }
            }
            // Core's "While Mux is open" follows the window, not the process.
            suspend fun tellVisible(visible: Boolean) {
                runCatching { client.call("app.visible", kotlinx.serialization.json.buildJsonObject {
                    put("visible", kotlinx.serialization.json.JsonPrimitive(visible)) }) }
            }
            LaunchedEffect(shown) { tellVisible(shown) }
            // A host that starts again marks the app visible when the window subscribes; correct it.
            val current by rememberUpdatedState(shown)
            LaunchedEffect(Unit) {
                client.events.collect { if (it.type() == "desktop.connected" && !current) tellVisible(false) }
            }
        }
        Window(
            onCloseRequest = { if (synthetic == null) shown = false else MacLifecycle.quit(client, true, ::exitApplication) },
            visible = shown, title = "mux", state = state,
        ) {
            window.minimumSize = if (synthetic == null) java.awt.Dimension(660, 480) else java.awt.Dimension(350, 320)
            LaunchedEffect(state.size) {
                delay(250)
                if (state.placement == WindowPlacement.Floating) {
                    prefs?.putInt("width", state.size.width.value.toInt())
                    prefs?.putInt("height", state.size.height.value.toInt())
                }
            }
            CompositionLocalProvider(LocalMacEmailWindow provides window) {
                CoreWindow(client, executable.takeIf { synthetic == null }, prefs, testScreen)
            }
        }
    }
}

@Composable
private fun FrameWindowScope.CoreWindow(
    client: HostClient, executable: Path?, prefs: Preferences?, startScreen: Screen?,
) {
    val scope = rememberCoroutineScope()
    val exchange = remember(client, prefs, executable) {
        if (prefs != null && executable != null) MacSettingsExchange(client, executable, prefs, window, scope) else null
    }
    val systemSources = remember(client, prefs) {
        if (prefs != null) MacSystemSources(client, prefs, scope) else null
    }
    val archiveTransfer = remember(client, window) { MacArchiveTransfer(client, window) }
    val archiveSchedules = remember(client, prefs, window, scope) {
        prefs?.let { MacArchiveSchedules(client, it, window, scope) }
    }
    DisposableEffect(exchange, systemSources, archiveTransfer, archiveSchedules) {
        systemSources?.bind()
        exchange?.bind()
        archiveSchedules?.bind()
        ArchiveTransferHook.host = archiveTransfer
        onDispose {
            exchange?.unbind()
            archiveSchedules?.unbind()
            systemSources?.unbind()
            if (ArchiveTransferHook.host === archiveTransfer) ArchiveTransferHook.host = null
        }
    }
    var started by remember { mutableStateOf(false) }
    var connected by remember { mutableStateOf(false) }
    var paused by remember { mutableStateOf(false) }
    var retry by remember { mutableIntStateOf(0) }
    var message by remember { mutableStateOf("Connecting to the local Core…") }
    var background by remember { mutableStateOf(false) }
    // The helper waits for the user's decision about a missing Keychain item (data-model.md, "Secrets").
    var keychainMissing by remember { mutableStateOf(false) }
    var keyRecoveryBusy by remember { mutableStateOf(false) }
    var keyRecoveryNotice by remember { mutableStateOf<String?>(null) }

    LaunchedEffect(exchange, connected) {
        if (connected && exchange != null) while (true) {
            exchange.sync()
            delay(60_000)
        }
    }

    LaunchedEffect(archiveSchedules, connected) {
        if (connected && archiveSchedules != null) while (true) {
            try {
                archiveSchedules.poll()
            } catch (e: Exception) {
                e.rethrowCancellation()
            }
            delay(60_000)
        }
    }

    // Phone tools for the on-device agent (phone-tools.md "Mac"), while the Core is reachable.
    var phoneHost by remember { mutableStateOf<io.most.shared.PhoneToolsHost?>(null) }
    LaunchedEffect(connected) {
        if (!connected || executable == null) return@LaunchedEffect
        val platform = MacPhonePlatform(client, window, this, MacPhonePlatform.hostTools(client))
        val host = io.most.shared.PhoneToolsHost(client, platform, this)
        fun follow() = host.setResumed(window.isFocused && window.extendedState and java.awt.Frame.ICONIFIED == 0)
        val listener = object : java.awt.event.WindowAdapter() {
            override fun windowGainedFocus(e: java.awt.event.WindowEvent) = follow()
            override fun windowLostFocus(e: java.awt.event.WindowEvent) = follow()
            override fun windowIconified(e: java.awt.event.WindowEvent) = follow()
            override fun windowDeiconified(e: java.awt.event.WindowEvent) = follow()
        }
        window.addWindowFocusListener(listener)
        window.addWindowListener(listener)
        host.setUnlocked(true)
        follow()
        host.start()
        phoneHost = host
        launch {
            client.events.collect { e ->
                if (e.type() == "desktop.screen") host.setUnlocked(e["locked"] != kotlinx.serialization.json.JsonPrimitive(true))
            }
        }
        try {
            kotlinx.coroutines.awaitCancellation()
        } finally {
            window.removeWindowFocusListener(listener)
            window.removeWindowListener(listener)
            phoneHost = null
        }
    }

    LaunchedEffect(systemSources, connected) {
        if (connected && systemSources != null) while (true) {
            systemSources.refresh()
            delay(if (systemSources.refreshing()) 2_000 else 60_000)
        }
    }

    fun keyRecovery(method: String, confirmed: Boolean = false) {
        if (keyRecoveryBusy) return
        keyRecoveryBusy = true
        keyRecoveryNotice = null
        scope.launch {
            try {
                client.call(method, buildJsonObject { if (confirmed) put("confirmed", true) })
                keychainMissing = false
                message = "Connecting to the local Core…"
            } catch (error: KeychainMissingError) {
                keyRecoveryNotice = "The Keychain item is still missing."
            } catch (error: Exception) {
                if (error is CancellationException) throw error
                keyRecoveryNotice = error.message
            } finally {
                keyRecoveryBusy = false
            }
        }
    }

    fun action(method: String, onSuccess: suspend () -> Unit = {}) {
        scope.launch {
            try {
                client.call(method)
                onSuccess()
            } catch (error: Exception) {
                if (error is CancellationException) throw error
                message = error.message.orEmpty()
                javax.swing.JOptionPane.showMessageDialog(window, message, "mux", javax.swing.JOptionPane.ERROR_MESSAGE)
            }
        }
    }

    LaunchedEffect(retry, paused) {
        if (paused) return@LaunchedEffect
        var lastLaunch = 0L
        while (true) {
            try {
                client.collectEvents {
                    keychainMissing = false
                    connected = true
                    started = true
                    scope.launch {
                        background = runCatching { client.call("desktop.background.status").toString() == "true" }
                            .getOrDefault(false)
                        MacLifecycle.launchAtLogin = background
                    }
                }
            } catch (error: Exception) {
                if (error is CancellationException) throw error
                connected = false
                if (error is KeychainMissingError) {
                    keychainMissing = true
                    message = error.message.orEmpty()
                    delay(1_000)
                    continue
                }
                keychainMissing = false
                // The window never runs without the host: start it again while it stays unreachable.
                val now = System.currentTimeMillis()
                if (executable != null && Files.isExecutable(executable) && MacLifecycle.relaunchDue(lastLaunch, now, paused)) {
                    lastLaunch = now
                    withContext(Dispatchers.IO) { runCatching { ProcessBuilder(executable.toString()).start() } }
                }
                message = "Waiting for the local Core. Check Login Items and unlock the login Keychain if needed."
                delay(1_000)
            }
        }
    }

    MenuBar {
        Menu("File") {
            Item("Close Window", shortcut = KeyShortcut(Key.W, meta = true)) {
                window.dispatchEvent(java.awt.event.WindowEvent(window, java.awt.event.WindowEvent.WINDOW_CLOSING))
            }
        }
        Menu("View") {
            Item("Back", shortcut = KeyShortcut(Key.DirectionLeft, meta = true)) { DesktopBackActions.back() }
            Item("Refresh", shortcut = KeyShortcut(Key.R, meta = true)) { io.most.shared.HubRefreshRequests.request() }
        }
        Menu("Sync") {
            Item("Allow Notifications", enabled = connected) { action("desktop.notifications") }
            Item(if (background) "Disable Launch at Login" else "Enable Launch at Login", enabled = connected) {
                action(if (background) "desktop.background.disable" else "desktop.background.enable") {
                    background = client.call("desktop.background.status").toString() == "true"
                    MacLifecycle.launchAtLogin = background
                }
            }
            Item(if (paused) "Resume Sync" else "Pause Sync", enabled = paused || connected) {
                if (paused) paused = false else action("desktop.stop") { paused = true; connected = false }
            }
            Item("Retry Connection", enabled = !connected && !paused) { retry++ }
        }
        Menu("Help") {
            Item("Send Feedback…", enabled = started) { io.most.shared.FeedbackHost.open() }
            Item("Show mux in Screenshots for 1 Minute", enabled = MacWindowSharing.canReveal) { MacWindowSharing.revealForAMinute() }
        }
    }

    if (keychainMissing) MostTheme {
        KeychainMissingScreen(
            message, keyRecoveryNotice, keyRecoveryBusy,
            onRetry = { keyRecovery("desktop.secrets.retry") },
            onStartFresh = { keyRecovery("desktop.secrets.start_fresh", confirmed = true) },
        )
    }
    else if (started) App(client, startScreen = startScreen)
    else MostTheme {
        Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { Text(message) }
    }
    phoneHost?.let { MostTheme { io.most.shared.PhoneToolsOverlay(it) } }
}

/** Blocks the app until the user retries the Keychain lookup or confirms a fresh secret store. */
@Composable
private fun KeychainMissingScreen(
    message: String, notice: String?, busy: Boolean, onRetry: () -> Unit, onStartFresh: () -> Unit,
) {
    var confirm by remember { mutableStateOf(false) }
    Box(Modifier.fillMaxSize().padding(32.dp), contentAlignment = Alignment.Center) {
        Column(Modifier.widthIn(max = 520.dp), verticalArrangement = Arrangement.spacedBy(16.dp)) {
            Text(message, style = MaterialTheme.typography.titleLarge)
            Text(
                "The login Keychain no longer has the key that protects mux's saved logins. " +
                    "If you restored or unlocked the Keychain, or switched back to the previous mux build, choose Retry.",
            )
            notice?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                Button(onClick = onRetry, enabled = !busy) { Text("Retry") }
                OutlinedButton(onClick = { confirm = true }, enabled = !busy) { Text("Start fresh") }
            }
        }
    }
    if (confirm) AlertDialog(
        onDismissRequest = { confirm = false },
        title = { Text("Start fresh?") },
        text = {
            Text(
                "mux keeps the old saved logins file aside and never deletes it, then creates a new key. " +
                    "Your accounts and messages stay, but you need to sign in to them again.",
            )
        },
        confirmButton = {
            TextButton(onClick = { confirm = false; onStartFresh() }) { Text("Start fresh") }
        },
        dismissButton = { TextButton(onClick = { confirm = false }) { Text("Cancel") } },
    )
}
