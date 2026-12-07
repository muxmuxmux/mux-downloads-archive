package io.most.app

import android.app.Activity
import android.app.Application
import android.content.Context
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.Choreographer
import android.view.View
import android.view.WindowManager
import android.view.inspector.WindowInspector
import androidx.compose.runtime.snapshots.Snapshot
import io.most.shared.AndroidScreenProtection
import io.most.shared.ScreenSharePlatform
import io.most.shared.ScreenSharePrivacy
import io.most.shared.ScreenShareSettings
import io.most.shared.androidScreenProtection
import io.most.shared.screenShareKind
import java.util.WeakHashMap
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Hide mux from screen sharing on Android (safety.md "Screen sharing"). [androidScreenProtection]
 * decides the mechanisms; this applies them to every activity and to every other window mux shows
 * (Compose dialogs, sheets and menus open their own windows), and again whenever the setting changes.
 */
object ScreenShareGuard : Application.ActivityLifecycleCallbacks {
    private const val PREFS = "screen_share"

    private val activities = WeakHashMap<Activity, Boolean>()
    @Volatile private var protection = AndroidScreenProtection(contentSensitive = false, flagSecure = false, hideRecents = false)
    private val main = Handler.createAsync(Looper.getMainLooper())
    private val sweepScheduled = AtomicBoolean(false)

    fun install(app: Application) {
        app.registerActivityLifecycleCallbacks(this)
        val prefs = app.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        ScreenSharePrivacy.install(object : ScreenSharePlatform {
            override val kind = screenShareKind(Build.VERSION.SDK_INT)
            override fun read(key: String, default: Boolean) = prefs.getBoolean(key, default)
            override fun write(key: String, value: Boolean) { prefs.edit().putBoolean(key, value).apply() }
            override fun apply(settings: ScreenShareSettings) = applyAll(settings)
        })
        // A dialog, sheet or menu opens its window after the state change that shows it. Mark the new
        // windows once that frame is done; async, so a new window's first traversal does not delay it.
        Snapshot.registerApplyObserver { _, _ ->
            if (protection.contentSensitive && sweepScheduled.compareAndSet(false, true)) {
                main.post {
                    Choreographer.getInstance().postFrameCallback {
                        main.post { sweepScheduled.set(false); markWindows() }
                    }
                }
            }
        }
    }

    /**
     * A screen that must never be captured (the first launch's recovery code) keeps FLAG_SECURE
     * whatever the setting says.
     */
    fun requireSecure(activity: Activity, on: Boolean) {
        activities[activity] = on
        applyTo(activity)
    }

    private fun applyAll(settings: ScreenShareSettings) {
        protection = androidScreenProtection(Build.VERSION.SDK_INT, settings)
        activities.keys.toList().forEach(::applyTo)
        markWindows()
    }

    private fun applyTo(activity: Activity) {
        val window = activity.window ?: return
        if (protection.flagSecure || activities[activity] == true) window.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
        else window.clearFlags(WindowManager.LayoutParams.FLAG_SECURE)
        if (Build.VERSION.SDK_INT >= 33) activity.setRecentsScreenshotEnabled(!protection.hideRecents)
        window.peekDecorView()?.let(::mark)
    }

    /** Every window of this process: activities, dialogs and popups. */
    private fun markWindows() {
        if (Build.VERSION.SDK_INT < 35) return
        runCatching { WindowInspector.getGlobalWindowViews() }.getOrNull()?.forEach(::mark)
    }

    private fun mark(root: View) {
        if (Build.VERSION.SDK_INT < 35) return
        val want = if (protection.contentSensitive) View.CONTENT_SENSITIVITY_SENSITIVE else View.CONTENT_SENSITIVITY_AUTO
        if (root.contentSensitivity != want) root.contentSensitivity = want
    }

    override fun onActivityCreated(activity: Activity, savedInstanceState: Bundle?) {
        activities.putIfAbsent(activity, false)
        applyTo(activity)
    }

    override fun onActivityPostCreated(activity: Activity, savedInstanceState: Bundle?) = applyTo(activity)
    override fun onActivityResumed(activity: Activity) {
        applyTo(activity)
        markWindows()
    }
    override fun onActivityDestroyed(activity: Activity) { activities.remove(activity) }
    override fun onActivityStarted(activity: Activity) {}
    override fun onActivityPaused(activity: Activity) {}
    override fun onActivityStopped(activity: Activity) {}
    override fun onActivitySaveInstanceState(activity: Activity, outState: Bundle) {}
}
