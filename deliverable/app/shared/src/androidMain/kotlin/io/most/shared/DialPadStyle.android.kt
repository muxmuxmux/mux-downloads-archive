package io.most.shared

import android.content.Context
import android.view.accessibility.AccessibilityManager
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext

private const val DIAL_PREFS = "phone_dial"
private const val KEY_STYLE = "style"
private const val KEY_LIFT_HINT_SEEN = "lift_hint_seen"

/** Reads the dial pad style once per process; the hub and the dial screen both call it. */
internal fun loadDialPadStyle(context: Context) = synchronized(DialPadStyleHook) {
    if (DialPadStyleHook.store != null) return@synchronized
    val prefs = context.applicationContext.getSharedPreferences(DIAL_PREFS, Context.MODE_PRIVATE)
    DialPadStyleHook.style.value = DialPadStyle.fromKey(prefs.getString(KEY_STYLE, null))
    DialPadStyleHook.liftHintSeen.value = prefs.getBoolean(KEY_LIFT_HINT_SEEN, false)
    DialPadStyleHook.store = object : DialPadStyleStore {
        override fun saveStyle(style: DialPadStyle) { prefs.edit().putString(KEY_STYLE, style.key).apply() }
        override fun saveLiftHintSeen() { prefs.edit().putBoolean(KEY_LIFT_HINT_SEEN, true).apply() }
    }
}

@Composable
internal actual fun LoadDialPadStyle() {
    val context = LocalContext.current
    remember(context) { loadDialPadStyle(context) }
}

@Composable
actual fun rememberTouchExplorationOn(): Boolean {
    val context = LocalContext.current
    val manager = remember(context) { context.getSystemService(Context.ACCESSIBILITY_SERVICE) as? AccessibilityManager }
    var on by remember(manager) { mutableStateOf(manager?.isTouchExplorationEnabled == true) }
    DisposableEffect(manager) {
        val listener = AccessibilityManager.TouchExplorationStateChangeListener { on = it }
        manager?.addTouchExplorationStateChangeListener(listener)
        onDispose { manager?.removeTouchExplorationStateChangeListener(listener) }
    }
    return on
}
