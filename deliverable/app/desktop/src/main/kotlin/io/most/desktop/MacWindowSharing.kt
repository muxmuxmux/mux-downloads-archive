package io.most.desktop

import io.most.shared.ScreenShareKind
import io.most.shared.ScreenSharePlatform
import io.most.shared.ScreenSharePrivacy
import io.most.shared.ScreenShareSettings
import io.most.shared.macWindowsHidden
import java.awt.AWTEvent
import java.awt.Toolkit
import java.awt.event.WindowEvent
import java.nio.file.Path
import java.util.prefs.Preferences

/**
 * Hide mux from screen sharing on the Mac (safety.md "Screen sharing"). The switch is kept in this
 * Mac's user preferences, outside the core, and applied through MacWindowSharing.m in
 * libmux-email-webkit.dylib: every NSWindow of the app gets sharing type none while it is on.
 */
object MacWindowSharing {
    private val available by lazy {
        val launcher = System.getProperty("jpackage.app-path")
        launcher != null && runCatching {
            System.load(Path.of(launcher).resolveSibling("libmux-email-webkit.dylib").toString())
        }.isSuccess
    }

    @JvmStatic private external fun setHidden(hidden: Boolean)

    @Volatile private var hidden = false
    @Volatile private var wanted = false
    @Volatile private var required = false
    @Volatile private var revealUntil = 0L
    private val timer by lazy { java.util.Timer("mux-window-sharing", true) }

    /** Whether the menu item can lift the hiding now. */
    val canReveal: Boolean get() = available && wanted && !required

    /**
     * Help → Show mux in Screenshots for 1 Minute (safety.md "Screen sharing"): windows show in
     * captures for one minute, then hide again if the setting is still on.
     */
    fun revealForAMinute() {
        if (!canReveal) return
        val until = System.currentTimeMillis() + 60_000
        revealUntil = until
        hidden = false
        setHidden(false)
        timer.schedule(object : java.util.TimerTask() {
            override fun run() {
                if (revealUntil != until) return
                revealUntil = 0
                hidden = wanted || required
                setHidden(hidden)
            }
        }, 60_000)
    }

    fun requireSecure(on: Boolean) {
        required = on
        if (!available) return
        hidden = required || wanted && System.currentTimeMillis() >= revealUntil
        setHidden(hidden)
    }

    /** Reads the switch from [prefs] and applies it now and to every window AWT opens later. */
    fun install(prefs: Preferences) {
        if (!available) return
        ScreenSharePrivacy.install(object : ScreenSharePlatform {
            override val kind = ScreenShareKind.Mac
            override fun read(key: String, default: Boolean) = prefs.getBoolean(key, default)
            override fun write(key: String, value: Boolean) { prefs.putBoolean(key, value) }
            override fun apply(settings: ScreenShareSettings) {
                wanted = macWindowsHidden(settings)
                // A running one-minute reveal keeps windows visible until it ends.
                hidden = required || wanted && System.currentTimeMillis() >= revealUntil
                setHidden(hidden)
            }
        })
        // Compose dialogs and popups are their own windows here (compose.layers.type WINDOW).
        Toolkit.getDefaultToolkit().addAWTEventListener({ event ->
            if (event.id == WindowEvent.WINDOW_OPENED || event.id == WindowEvent.WINDOW_ACTIVATED) setHidden(hidden)
        }, AWTEvent.WINDOW_EVENT_MASK)
    }
}
