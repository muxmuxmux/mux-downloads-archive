package io.most.shared

import android.app.Activity
import android.app.KeyguardManager
import android.content.BroadcastReceiver
import android.content.Intent
import android.content.IntentFilter
import android.os.PowerManager
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.core.content.ContextCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import android.content.Context
import android.content.ContextWrapper
import android.graphics.Bitmap
import android.hardware.Sensor
import android.hardware.SensorEvent
import android.hardware.SensorEventListener
import android.hardware.SensorManager
import android.os.Handler
import android.os.Looper
import android.view.PixelCopy
import android.view.View
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.isImeVisible
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import java.io.ByteArrayOutputStream

// Shake to send feedback (login-and-health.md "Feedback").

@OptIn(ExperimentalLayoutApi::class)
@Composable
actual fun ShakeToFeedback(enabled: Boolean) {
    val context = LocalContext.current
    val view = LocalView.current
    val imeVisible by rememberUpdatedState(WindowInsets.isImeVisible)
    // Only while mux's screen is resumed in front and the phone is on and unlocked
    // (login-and-health.md "Feedback"): the accelerometer is off otherwise.
    val resumed by LocalLifecycleOwner.current.lifecycle.currentStateFlow.collectAsState()
    var interactive by remember { mutableStateOf(screenUsable(context)) }
    DisposableEffect(context) {
        val receiver = object : BroadcastReceiver() {
            override fun onReceive(c: Context, intent: Intent) {
                interactive = screenUsable(c)
            }
        }
        val filter = IntentFilter().apply {
            addAction(Intent.ACTION_SCREEN_OFF)
            addAction(Intent.ACTION_SCREEN_ON)
            addAction(Intent.ACTION_USER_PRESENT)
        }
        ContextCompat.registerReceiver(context, receiver, filter, ContextCompat.RECEIVER_NOT_EXPORTED)
        onDispose { runCatching { context.unregisterReceiver(receiver) } }
    }
    val isResumed = resumed.isAtLeast(Lifecycle.State.RESUMED)
    // The lock state is read again on resume, when the screen becomes usable.
    val listening = shakeShouldListen(enabled, isResumed, interactive, locked = !screenUsable(context))
    DisposableEffect(context, listening) {
        if (!listening) return@DisposableEffect onDispose {}
        val sensors = context.getSystemService(Context.SENSOR_SERVICE) as? SensorManager
        val accelerometer = sensors?.getDefaultSensor(Sensor.TYPE_ACCELEROMETER)
        if (sensors == null || accelerometer == null) return@DisposableEffect onDispose {}
        val detector = ShakeDetector(FeedbackSettings.sensitivity)
        val listener = object : SensorEventListener {
            override fun onSensorChanged(event: SensorEvent) {
                detector.sensitivity = FeedbackSettings.sensitivity
                if (!detector.sample(event.values[0], event.values[1], event.values[2], event.timestamp / 1_000_000)) return
                // Re-checked at the moment of the shake: never from the background or over the lock screen.
                val stillUsable = screenUsable(context) && view.isAttachedToWindow && view.hasWindowFocus()
                if (!stillUsable || !shakeMayOpen(true, imeVisible, VideoPlayback.active, FeedbackHost.isOpen)) return
                captureScreen(view) { png -> FeedbackHost.open(png) }
            }
            override fun onAccuracyChanged(sensor: Sensor?, accuracy: Int) {}
        }
        // About 50 samples a second, enough to see each change of direction; only while mux is in front.
        sensors.registerListener(listener, accelerometer, SensorManager.SENSOR_DELAY_GAME)
        onDispose { sensors.unregisterListener(listener) }
    }
}

/** The screen is on and not behind the keyguard. */
private fun screenUsable(context: Context): Boolean {
    val power = context.getSystemService(Context.POWER_SERVICE) as? PowerManager
    val keyguard = context.getSystemService(Context.KEYGUARD_SERVICE) as? KeyguardManager
    return (power?.isInteractive ?: false) && !(keyguard?.isKeyguardLocked ?: true)
}

/** The screen as it is now, as PNG bytes, or null when it cannot be read. Calls back on the main thread. */
private fun captureScreen(view: View, done: (ByteArray?) -> Unit) {
    val root = view.rootView
    val width = root.width
    val height = root.height
    if (width <= 0 || height <= 0) return done(null)
    val bitmap = Bitmap.createBitmap(width, height, Bitmap.Config.ARGB_8888)
    val main = Handler(Looper.getMainLooper())
    fun finish(ok: Boolean) {
        val png = if (ok) runCatching {
            ByteArrayOutputStream().also { bitmap.compress(Bitmap.CompressFormat.PNG, 100, it) }.toByteArray()
        }.getOrNull() else null
        bitmap.recycle()
        done(png)
    }
    val window = view.context.findActivity()?.window
    if (window != null) {
        try {
            PixelCopy.request(window, bitmap, { result -> finish(result == PixelCopy.SUCCESS) }, main)
            return
        } catch (e: IllegalArgumentException) {
            // The window has no surface yet; draw the views instead.
        }
    }
    finish(runCatching { root.draw(android.graphics.Canvas(bitmap)) }.isSuccess)
}

private fun Context.findActivity(): Activity? {
    var c: Context? = this
    while (c is ContextWrapper) {
        if (c is Activity) return c
        c = c.baseContext
    }
    return null
}
